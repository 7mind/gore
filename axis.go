package distage

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// axisDef is the definition of an axis; choices refer to it.
type axisDef struct {
	name    string
	choices []string
	origin  Origin
	err     error
}

// Axis is a dimension of configuration with a finite list of choices, such as the kind of
// repository (production or dummy) or the outside world (real or mocked).
//
// Bindings are tagged with choices and an [Activation] selects one choice on some or all axes. The
// list of choices is closed: the verifier relies on it to enumerate what can be configured.
//
// C is the type of the choices. Plain strings work,
//
//	var Repo = distage.DefineAxis("repo", "prod", "dummy")
//
// and so does a string type of your own, which keeps the choices of different axes apart:
//
//	type RepoKind string
//	const ( Prod RepoKind = "prod"; Dummy RepoKind = "dummy" )
//	var Repo = distage.DefineAxis("repo", Prod, Dummy)
type Axis[C ~string] struct{ def *axisDef }

// DefineAxis declares an axis. A mistake in the declaration (an empty name, no choices, a repeated
// or empty choice) does not panic: it is reported when a module that uses the axis is validated.
func DefineAxis[C ~string](name string, choices ...C) Axis[C] {
	def := &axisDef{name: name, origin: callerOrigin()}
	var errs []error
	if name == "" {
		errs = append(errs, errors.New("an axis needs a name"))
	}
	if strings.ContainsAny(name, ":, ") {
		errs = append(errs, fmt.Errorf("the axis name %q must not contain ':', ',' or a space", name))
	}
	if len(choices) == 0 {
		errs = append(errs, fmt.Errorf("the axis %q has no choices", name))
	}
	seen := map[string]bool{}
	for _, c := range choices {
		v := string(c)
		switch {
		case v == "":
			errs = append(errs, fmt.Errorf("the axis %q has an empty choice", name))
		case seen[v]:
			errs = append(errs, fmt.Errorf("the axis %q lists the choice %q twice", name, v))
		}
		seen[v] = true
		def.choices = append(def.choices, v)
	}
	def.err = errors.Join(errs...)
	return Axis[C]{def: def}
}

// Name returns the name of the axis.
func (a Axis[C]) Name() string {
	if a.def == nil {
		return ""
	}
	return a.def.name
}

// Choices returns the choices of the axis in the order of their declaration.
func (a Axis[C]) Choices() []C {
	if a.def == nil {
		return nil
	}
	out := make([]C, len(a.def.choices))
	for i, c := range a.def.choices {
		out[i] = C(c)
	}
	return out
}

// Is returns the given choice of the axis, to tag a binding with or to put into an activation. A
// value that is not a choice of the axis is reported when the module or the activation is used.
func (a Axis[C]) Is(choice C) Choice { return Choice{axis: a.def, value: string(choice)} }

// Choice is one choice on one axis. Its zero value is not a choice.
type Choice struct {
	axis  *axisDef
	value string
}

// Axis returns the name of the axis the choice belongs to.
func (c Choice) Axis() string {
	if c.axis == nil {
		return ""
	}
	return c.axis.name
}

// Value returns the chosen value.
func (c Choice) Value() string { return c.value }

// String renders the choice as "axis:value".
func (c Choice) String() string { return c.Axis() + ":" + c.value }

// check reports why the choice cannot be used. A mistake in the declaration of its axis is not
// repeated here: it is reported once for the axis, see axisSpace.
func (c Choice) check() error {
	if c.axis == nil {
		return errors.New("the zero Choice is not a choice of any axis")
	}
	if c.axis.err != nil {
		return nil
	}
	for _, v := range c.axis.choices {
		if v == c.value {
			return nil
		}
	}
	return fmt.Errorf("%q is not a choice of the axis %q (choices: %s)", c.value, c.axis.name, strings.Join(c.axis.choices, ", "))
}

// checkChoices validates a conjunction of choices: each must be valid and no axis may have two
// different ones.
func checkChoices(choices []Choice) error {
	var errs []error
	byAxis := map[string]string{}
	for _, c := range choices {
		if err := c.check(); err != nil {
			errs = append(errs, err)
			continue
		}
		if prev, ok := byAxis[c.axis.name]; ok && prev != c.value {
			errs = append(errs, fmt.Errorf("two choices of the axis %q: %q and %q", c.axis.name, prev, c.value))
		}
		byAxis[c.axis.name] = c.value
	}
	return errors.Join(errs...)
}

// uniqueChoices copies choices without exact repetitions, keeping the order.
func uniqueChoices(choices []Choice) []Choice {
	if len(choices) == 0 {
		return nil
	}
	type point struct{ axis, value string }
	seen := make(map[point]bool, len(choices))
	out := make([]Choice, 0, len(choices))
	for _, c := range choices {
		pt := point{c.Axis(), c.value}
		if c.axis != nil && seen[pt] {
			continue
		}
		seen[pt] = true
		out = append(out, c)
	}
	return out
}

// axisSpace collects the axes that a module, an activation and exclusions mention. An axis is
// identified by its name; two declarations with one name must list the same choices.
type axisSpace struct {
	names []string // in order of first occurrence
	defs  map[string]*axisDef
	errs  []error // one *DefinitionError per faulty or inconsistent declaration
	seen  map[*axisDef]bool
}

func newAxisSpace() *axisSpace {
	return &axisSpace{defs: map[string]*axisDef{}, seen: map[*axisDef]bool{}}
}

func sameChoices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	in := make(map[string]bool, len(a))
	for _, v := range a {
		in[v] = true
	}
	for _, v := range b {
		if !in[v] {
			return false
		}
	}
	return true
}

// add registers the axes of the given choices.
func (s *axisSpace) add(choices []Choice) {
	for _, c := range choices {
		def := c.axis
		if def == nil || s.seen[def] {
			continue
		}
		s.seen[def] = true
		if def.err != nil {
			s.errs = append(s.errs, &DefinitionError{Origin: def.origin, Err: def.err})
			continue
		}
		first, ok := s.defs[def.name]
		switch {
		case !ok:
			s.defs[def.name] = def
			s.names = append(s.names, def.name)
		case !sameChoices(first.choices, def.choices):
			s.errs = append(s.errs, &DefinitionError{Origin: def.origin, Err: fmt.Errorf(
				"the axis %q is declared with the choices [%s] here and with [%s] at %s",
				def.name, strings.Join(def.choices, ", "), strings.Join(first.choices, ", "), first.origin)})
		}
	}
}

func choicesString(choices []Choice) string {
	parts := make([]string, len(choices))
	for i, c := range choices {
		parts[i] = c.String()
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// Activation selects choices on some or all axes. An axis without a choice stays open: planning
// under such a partial activation succeeds as long as no decision depends on the open axis, see
// docs/activation-semantics.md.
type Activation struct{ choices []Choice }

// Activate builds an activation. Two different choices of one axis are a contradiction, which is
// reported when the activation is used.
func Activate(choices ...Choice) Activation {
	return Activation{choices: append([]Choice(nil), choices...)}
}

// With returns the activation with further choices; a choice of an axis that already has one
// replaces it.
func (a Activation) With(choices ...Choice) Activation {
	out := make([]Choice, 0, len(a.choices)+len(choices))
	replaced := map[string]bool{}
	for _, c := range choices {
		replaced[c.Axis()] = true
	}
	for _, c := range a.choices {
		if !replaced[c.Axis()] {
			out = append(out, c)
		}
	}
	return Activation{choices: append(out, choices...)}
}

// Choices returns the choices of the activation.
func (a Activation) Choices() []Choice { return append([]Choice(nil), a.choices...) }

// String renders the activation as "axis:value, axis:value", or "(empty)".
func (a Activation) String() string {
	if len(a.choices) == 0 {
		return "(empty)"
	}
	return choicesString(a.choices)
}
