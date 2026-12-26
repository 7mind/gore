package distage

import (
	"errors"
	"fmt"
	"strings"
)

// Def is something a module is made of: a definition built with [Make], [Many] or [Modify], or
// another [Module].
type Def interface {
	defs() []*Binding
}

// Module is an ordered collection of bindings. It describes a family of object graphs: which of
// its bindings take part depends on the activation and on the roots a plan is made for.
//
// A module is immutable. Composing modules creates new ones and leaves the operands as they were;
// the zero Module is empty.
type Module struct {
	// bs is never modified after the module is built
	bs []*Binding
}

func (m Module) defs() []*Binding { return m.bs }

// ModuleOf builds a module from definitions and other modules, in the given order.
//
// A definition that occurs several times, for example because two included modules both include a
// third, is taken once, at its first position. Two different definitions of one key are both kept:
// which of them applies, or that they conflict, is decided when a plan is made.
func ModuleOf(defs ...Def) Module {
	var origin Origin
	seen := map[*Binding]bool{}
	var out []*Binding
	for i, d := range defs {
		if d == nil {
			if origin == (Origin{}) {
				origin = callerOrigin()
			}
			out = append(out, &Binding{Origin: origin, Err: fmt.Errorf("argument %d of ModuleOf is nil", i)})
			continue
		}
		for _, b := range d.defs() {
			if !seen[b] {
				seen[b] = true
				out = append(out, b)
			}
		}
	}
	return Module{bs: out}
}

// OverriddenBy returns the module in which the definitions of over replace those of the receiver.
//
// Replacement is by key: when over makes a key or declares it as a set, every MakeBinding and
// SetBinding of the receiver for that key is dropped, with all its tagged variants. Set elements
// and modifications are not replaced: those of over are added after those of the receiver.
func (m Module) OverriddenBy(over Module) Module {
	replaced := map[Key]bool{}
	overriding := make(map[*Binding]bool, len(over.bs))
	for _, b := range over.bs {
		overriding[b] = true
		if b.Kind == MakeBinding || b.Kind == SetBinding {
			replaced[b.Key] = true
		}
	}
	seen := map[*Binding]bool{}
	out := make([]*Binding, 0, len(m.bs)+len(over.bs))
	for _, b := range m.bs {
		// A faulty definition is never dropped: its error must be reported. A definition that over
		// has too stays where it is, so that overriding twice changes nothing.
		if b.Err == nil && !overriding[b] && (b.Kind == MakeBinding || b.Kind == SetBinding) && replaced[b.Key] {
			continue
		}
		seen[b] = true
		out = append(out, b)
	}
	for _, b := range over.bs {
		if !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	return Module{bs: out}
}

// Bindings returns the bindings of the module in order.
func (m Module) Bindings() []Binding {
	out := make([]Binding, len(m.bs))
	for i, b := range m.bs {
		out[i] = b.view()
	}
	return out
}

// Axes returns the axes that the bindings of the module, and of the modules of its subcontexts, are
// tagged with, in the order of their first occurrence. An axis whose declaration is faulty is left
// out; [Module.Validate] reports it.
func (m Module) Axes() []Axis[string] {
	space := newAxisSpace()
	m.definitionErrors(space)
	out := make([]Axis[string], len(space.names))
	for i, name := range space.names {
		out[i] = Axis[string]{def: space.defs[name]}
	}
	return out
}

// String renders the module, one binding per line.
func (m Module) String() string {
	lines := make([]string, len(m.bs))
	for i, b := range m.bs {
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n")
}

// Validate reports the definition errors of the module and of the modules of its subcontexts:
// faulty bindings, keys that are bound both as a set and as a single component, modifications of
// sets, and axes that are declared inconsistently. The result is nil or an error that joins one
// [DefinitionError] per mistake.
//
// Validate does not look at activations or roots. That a binding is missing, ambiguous or part of
// a cycle is found by planning and by verification.
func (m Module) Validate() error {
	space := newAxisSpace()
	errs := m.definitionErrors(space)
	return errors.Join(append(errs, space.errs...)...)
}

// definitionErrors lists the definition errors of the bindings and registers the axes of the
// module in space, which collects the errors of the axes itself.
func (m Module) definitionErrors(space *axisSpace) []error {
	var errs []error
	single := map[Key]*Binding{}   // first MakeBinding of the key
	set := map[Key]*Binding{}      // first set declaration or element of the key
	modified := map[Key]*Binding{} // first ModifyBinding of the key
	for _, b := range m.bs {
		space.add(b.Tags)
		for _, e := range flatten(b.Err) {
			errs = append(errs, &DefinitionError{Key: b.Key, Origin: b.Origin, Err: e})
		}
		if b.sub != nil {
			errs = append(errs, b.sub.module.definitionErrors(space)...)
		}
		if b.Key.Type == nil {
			continue
		}
		byKind := single
		switch b.Kind {
		case SetBinding, ElementBinding, WeakElementBinding:
			byKind = set
		case ModifyBinding:
			byKind = modified
		}
		if _, ok := byKind[b.Key]; !ok {
			byKind[b.Key] = b
		}
	}
	// in the order of the bindings, once per key
	seen := map[Key]bool{}
	for _, b := range m.bs {
		s, isSet := set[b.Key]
		if !isSet || seen[b.Key] {
			continue
		}
		seen[b.Key] = true
		if one, ok := single[b.Key]; ok {
			errs = append(errs, &DefinitionError{Key: b.Key, Origin: one.Origin, Err: fmt.Errorf("the key is bound as a single component here and as a set at %s", s.Origin)})
		}
		if mod, ok := modified[b.Key]; ok {
			errs = append(errs, &DefinitionError{Key: b.Key, Origin: mod.Origin, Err: fmt.Errorf("a set cannot be modified (the set is declared at %s): add an element instead", s.Origin)})
		}
	}
	return errs
}
