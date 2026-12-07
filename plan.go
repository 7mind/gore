package distage

import (
	"fmt"
	"strings"
)

// StepKind tells what a step of a plan does.
type StepKind uint8

const (
	// MakeStep runs the provider of the selected binding and then the modifications.
	MakeStep StepKind = iota
	// SetStep runs the providers of the elements and collects their results into a slice.
	SetStep
	// ImportStep takes the component from outside the plan: from the parent locator, or, in the
	// plan of a subcontext, from the locator that holds the subcontext.
	ImportStep
	// LocalStep stands for a local dependency of a subcontext: the caller of Run supplies it.
	LocalStep
)

func (k StepKind) String() string {
	switch k {
	case MakeStep:
		return "make"
	case SetStep:
		return "set"
	case ImportStep:
		return "import"
	case LocalStep:
		return "local"
	}
	return fmt.Sprintf("StepKind(%d)", uint8(k))
}

type step struct {
	key           Key
	kind          StepKind
	binding       *Binding   // MakeStep
	modifications []*Binding // MakeStep, in the order they are applied
	elements      []*Binding // SetStep, in the order of the slice
	deps          []Key
	// sub is the plan of a run of the subcontext that the step makes
	sub *Plan
}

// Step is one operation of a [Plan]: it makes the component of one key.
type Step struct {
	Key  Key
	Kind StepKind
	// Binding is the binding that makes the component; MakeStep only.
	Binding Binding
	// Modifications are applied to the component in this order; MakeStep only.
	Modifications []Binding
	// Elements make the elements of the set, in the order of the slice; SetStep only.
	Elements []Binding
	// Dependencies are the keys the step needs. Their steps come earlier in the plan. For the step
	// of a subcontext they are what its runs take from this plan.
	Dependencies []Key
	// Subplan is the plan of one run of the subcontext that the step makes; nil for other steps.
	// Its roots are what a run needs in the end; its ImportStep steps are taken from this plan and
	// its LocalStep steps from the caller of Run.
	Subplan *Plan
}

func viewsOf(bs []*Binding) []Binding {
	if len(bs) == 0 {
		return nil
	}
	out := make([]Binding, len(bs))
	for i, b := range bs {
		out[i] = b.view()
	}
	return out
}

func (s *step) view() Step {
	v := Step{Key: s.key, Kind: s.kind, Modifications: viewsOf(s.modifications), Elements: viewsOf(s.elements), Dependencies: append([]Key(nil), s.deps...), Subplan: s.sub}
	if s.binding != nil {
		v.Binding = s.binding.view()
	}
	return v
}

// Plan is the decision how to construct the roots of a module under an activation: which binding
// makes every component that is needed, and in which order.
//
// A plan is immutable and independent of the injector that made it. It can be inspected, rendered
// and executed any number of times; every execution creates its own instances.
type Plan struct {
	activation Activation
	roots      []Key
	steps      []*step
	index      map[Key]int
}

// Activation returns the activation the plan was made under.
func (p *Plan) Activation() Activation { return p.activation }

// Roots returns the keys the plan was made for.
func (p *Plan) Roots() []Key { return append([]Key(nil), p.roots...) }

// Steps returns the operations of the plan in the order of their execution: every step comes
// after the steps it depends on, and among the steps that could come next, the one whose binding
// the module defines first is taken.
func (p *Plan) Steps() []Step {
	out := make([]Step, len(p.steps))
	for i, s := range p.steps {
		out[i] = s.view()
	}
	return out
}

// Step returns the operation that makes the component of a key, if the plan has one.
func (p *Plan) Step(key Key) (Step, bool) {
	i, ok := p.index[key]
	if !ok {
		return Step{}, false
	}
	return p.steps[i].view(), true
}

// Imports returns the keys the plan takes from outside.
func (p *Plan) Imports() []Key {
	var out []Key
	for _, s := range p.steps {
		if s.kind == ImportStep {
			out = append(out, s.key)
		}
	}
	return out
}

// String renders the plan, one step per line, with modifications, elements and the plans of
// subcontexts indented.
func (p *Plan) String() string {
	var s strings.Builder
	fmt.Fprintf(&s, "plan for %s under the activation %s", keysString(p.roots, ", "), p.activation)
	p.render(&s, "\n  ")
	return s.String()
}

func (p *Plan) render(s *strings.Builder, nl string) {
	for _, st := range p.steps {
		switch st.kind {
		case ImportStep, LocalStep:
			fmt.Fprintf(s, "%s%s %s", nl, st.kind, st.key)
		case SetStep:
			fmt.Fprintf(s, "%sset %s", nl, st.key)
			for _, e := range st.elements {
				fmt.Fprintf(s, "%s  + %s", nl, bindingBody(e))
			}
		default:
			fmt.Fprintf(s, "%smake %s := %s", nl, st.key, bindingBody(st.binding))
			if st.sub != nil {
				fmt.Fprintf(s, "%s  each run, for %s:", nl, keysString(st.sub.roots, ", "))
				st.sub.render(s, nl+"    ")
			}
			for _, m := range st.modifications {
				fmt.Fprintf(s, "%s  modify by %s", nl, bindingBody(m))
			}
		}
	}
}

// bindingBody renders what a binding does, its condition and where it is defined.
func bindingBody(b *Binding) string {
	out := b.Provider.String()
	if len(b.Tags) > 0 {
		out += " {" + choicesString(b.Tags) + "}"
	}
	return out + " (" + b.Origin.String() + ")"
}

// DOT renders the dependency graph of the plan in the Graphviz language: a node per step and an
// edge from every step to each step it depends on.
func (p *Plan) DOT() string {
	var s strings.Builder
	s.WriteString("digraph plan {\n  rankdir=LR;\n  node [shape=box, fontname=\"monospace\"];\n")
	root := map[Key]bool{}
	for _, r := range p.roots {
		root[r] = true
	}
	for i, st := range p.steps {
		label := st.key.String()
		switch st.kind {
		case ImportStep:
			label += "\\n(imported)"
		case LocalStep:
			label += "\\n(local)"
		case SetStep:
			label += fmt.Sprintf("\\n(%d elements)", len(st.elements))
		default:
			label += "\\n" + st.binding.Provider.Name()
			if len(st.binding.Tags) > 0 {
				label += "\\n{" + choicesString(st.binding.Tags) + "}"
			}
		}
		attrs := ""
		switch {
		case root[st.key]:
			attrs = ", style=bold"
		case st.kind == ImportStep:
			attrs = ", style=dashed"
		}
		fmt.Fprintf(&s, "  n%d [label=\"%s\"%s];\n", i, strings.ReplaceAll(label, `"`, `\"`), attrs)
	}
	for i, st := range p.steps {
		for _, d := range st.deps {
			fmt.Fprintf(&s, "  n%d -> n%d;\n", i, p.index[d])
		}
	}
	s.WriteString("}\n")
	return s.String()
}
