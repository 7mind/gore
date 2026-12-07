package roles

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	distage "github.com/7mind/gore"
)

// RoleBinding is a role that a module declares.
type RoleBinding struct {
	Descriptor Descriptor
	Kind       Kind
	// Key is the key of the component that is the role.
	Key distage.Key
	// Origin is where the role was declared; with several conditional bindings, the first.
	Origin distage.Origin
	// Bundled tells the roles of this package from those of the application.
	Bundled bool
}

func (b RoleBinding) String() string {
	return fmt.Sprintf("%s, %s %s, defined at %s", b.Descriptor.ID, b.Kind, b.Key, b.Origin)
}

// Info tells which roles the application has and which of them this launch runs. The launcher
// makes it available as a component.
type Info struct {
	// Available are all roles of the application, sorted by name.
	Available []RoleBinding
	// Required are the roles of this launch, in the order in which they were asked for.
	Required []RoleBinding
}

// String lists the available roles, one per line, with "[+]" in front of those that run.
func (i Info) String() string {
	required := map[string]bool{}
	for _, r := range i.Required {
		required[r.Descriptor.ID] = true
	}
	lines := make([]string, len(i.Available))
	for n, r := range i.Available {
		mark := "[ ]"
		if required[r.Descriptor.ID] {
			mark = "[+]"
		}
		lines[n] = mark + " " + r.String()
	}
	return strings.Join(lines, "\n")
}

// find returns the available role of a name.
func (i Info) find(id string) (RoleBinding, bool) {
	for _, r := range i.Available {
		if r.Descriptor.ID == id {
			return r, true
		}
	}
	return RoleBinding{}, false
}

// ActivationInfo lists the axes of the application with their choices. The launcher makes it
// available as a component.
type ActivationInfo struct {
	Axes []distage.Axis[string]
}

// String renders the axes as "repo:(prod|dummy) world:(real|mock)".
func (a ActivationInfo) String() string { return formatAxes(a.Axes) }

func formatAxes(axes []distage.Axis[string]) string {
	parts := make([]string, len(axes))
	for i, axis := range axes {
		parts[i] = axis.Name() + ":(" + strings.Join(axis.Choices(), "|") + ")"
	}
	return strings.Join(parts, " ")
}

// AppInfo names the running application. The launcher makes it available as a component.
type AppInfo struct {
	Name, Version string
}

// Output is where the roles of an application print what they are asked for, such as the text of
// ":help". The launcher makes it available as a component; its own log goes elsewhere.
type Output struct {
	io.Writer
	// Colors tells that the writer is a terminal that shows colors.
	Colors bool
}

func checkDescriptor(d Descriptor) error {
	var errs []error
	switch {
	case d.ID == "":
		errs = append(errs, errors.New("a role needs a name: the ID of its descriptor is empty"))
	case strings.HasPrefix(d.ID, ":") || strings.ContainsAny(d.ID, " \t\n"):
		errs = append(errs, fmt.Errorf("the role name %q must not start with a colon or contain a space", d.ID))
	}
	if err := d.Options.Err(); err != nil {
		errs = append(errs, fmt.Errorf("the options of the role %q: %w", d.ID, err))
	}
	return errors.Join(errs...)
}

// variant is one binding of a role. A role has several when it is bound under several conditions.
type variant struct {
	role    string // the name of the role
	binding distage.Binding
}

// discover lists the roles that the bindings of a module declare, sorted by name, and every
// binding of a role in the order of the module.
func discover(m distage.Module) (available []RoleBinding, variants []variant, err error) {
	byID := map[string]*RoleBinding{}
	var errs []error
	for _, b := range m.Bindings() {
		tag, isRole := roleTag{}, false
		for _, a := range b.Annotations {
			if t, ok := a.(roleTag); ok {
				tag, isRole = t, true
			}
		}
		if !isRole {
			continue
		}
		id := tag.descriptor.ID
		if err := checkDescriptor(tag.descriptor); err != nil {
			errs = append(errs, fmt.Errorf("the role %s declared at %s: %w", b.Key, b.Origin, err))
			continue
		}
		first, seen := byID[id]
		switch {
		case !seen:
			byID[id] = &RoleBinding{
				Descriptor: tag.descriptor, Kind: tag.kind, Key: b.Key, Origin: b.Origin,
				Bundled: b.Key.Type != nil && b.Key.Type.Implements(bundledType),
			}
		case first.Key != b.Key:
			// Two components under one name would both be launched by it, or one of them silently
			// not at all.
			errs = append(errs, fmt.Errorf("role name clash: %q is declared by %s at %s and by %s at %s; every role needs a name of its own",
				id, first.Key, first.Origin, b.Key, b.Origin))
			continue
		}
		variants = append(variants, variant{role: id, binding: b})
	}
	for _, r := range byID {
		available = append(available, *r)
	}
	sort.Slice(available, func(i, j int) bool { return available[i].Descriptor.ID < available[j].Descriptor.ID })
	return available, variants, errors.Join(errs...)
}
