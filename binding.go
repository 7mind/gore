package distage

import (
	"errors"
	"fmt"
	"strings"
)

// BindingKind tells what a binding does to its key.
type BindingKind uint8

const (
	// MakeBinding provides the component of a key.
	MakeBinding BindingKind = iota
	// SetBinding declares that a key is a set: a slice assembled from the element bindings that
	// are active. A set without active elements is an empty slice.
	SetBinding
	// ElementBinding adds one element to a set.
	ElementBinding
	// ModifyBinding transforms the component of a key after it was made.
	ModifyBinding
	// WeakElementBinding refers to an element only if another path retains it.
	WeakElementBinding
)

func (k BindingKind) String() string {
	switch k {
	case MakeBinding:
		return "make"
	case SetBinding:
		return "set"
	case ElementBinding:
		return "element"
	case ModifyBinding:
		return "modify"
	case WeakElementBinding:
		return "weak element"
	}
	return fmt.Sprintf("BindingKind(%d)", uint8(k))
}

// Binding is one definition of a module, as [Module.Bindings] reports it.
//
// A binding is identified by the definition it comes from, not by its content: Go functions cannot
// be compared, so two definitions that look the same are still two bindings. Including one
// definition in a module several times, directly or through other modules, gives one binding.
type Binding struct {
	// Key is the key the binding is for. For an element it is the key of the set.
	Key  Key
	Kind BindingKind
	// Tags is the condition of the binding: a conjunction of axis choices. A binding without tags
	// applies under every activation.
	Tags []Choice
	// Provider computes the component, the element or the modified component. It is nil for a set
	// declaration and for a binding whose definition is faulty.
	Provider *Provider
	// Origin is where the binding was defined.
	Origin Origin
	// Annotations are the values attached to the definition with Annotated. Planning ignores
	// them; they are for tools that read modules, such as the role launcher.
	Annotations []any
	// Err is what is wrong with the definition, or nil.
	Err error

	// sub is set for the binding of a subcontext
	sub *subcontextDef
}

// Subcontext returns the module and the local dependencies of the binding of a [Subcontext]; ok is
// false for every other binding.
func (b Binding) Subcontext() (module Module, locals []Key, ok bool) {
	if b.sub == nil {
		return Module{}, nil, false
	}
	return b.sub.module, append([]Key(nil), b.sub.locals...), true
}

// String renders the binding on one line.
func (b Binding) String() string {
	var s strings.Builder
	s.WriteString(b.Kind.String())
	s.WriteByte(' ')
	s.WriteString(b.Key.String())
	if len(b.Tags) > 0 {
		s.WriteString(" {" + choicesString(b.Tags) + "}")
	}
	switch {
	case b.Err != nil:
		s.WriteString(" !! " + strings.ReplaceAll(b.Err.Error(), "\n", "; "))
	case b.Provider != nil:
		s.WriteString(" := " + b.Provider.String())
	}
	s.WriteString(" (" + b.Origin.String() + ")")
	return s.String()
}

func (b *Binding) view() Binding {
	v := *b
	v.Tags = append([]Choice(nil), b.Tags...)
	v.Annotations = append([]any(nil), b.Annotations...)
	return v
}

// draft is a definition under construction. Every step of the fluent DSL copies the draft, changes
// the copy and seals it into a new Binding, so that a step never affects the value it started from
// and every value of the DSL is a definition of its own.
type draft struct {
	key         Key
	kind        BindingKind
	tags        []Choice
	annotations []any
	origin      Origin
	provider    *Provider
	// implErr is what is wrong with the implementation; tags and key are checked when sealing
	implErr error
}

func (d draft) withTags(tags []Choice) draft {
	d.tags = append(append([]Choice(nil), d.tags...), tags...)
	return d
}

func (d draft) withAnnotations(values []any) draft {
	d.annotations = append(append([]any(nil), d.annotations...), values...)
	return d
}

func (d draft) withProvider(p *Provider, err error) draft {
	if err != nil {
		p = nil
	}
	d.provider, d.implErr = p, err
	return d
}

func keyError(k Key) error {
	switch k.Type {
	case nil:
		return errors.New("the key has no type")
	case contextType:
		return errors.New("context.Context is not a component: a constructor parameter of that type receives the context of the provisioning call")
	}
	return nil
}

// seal builds the binding the draft describes.
func (d draft) seal() *Binding {
	b := &Binding{Key: d.key, Kind: d.kind, Tags: uniqueChoices(d.tags), Provider: d.provider, Origin: d.origin}
	b.Annotations = append([]any(nil), d.annotations...)
	b.Err = errors.Join(keyError(d.key), d.implErr, checkChoices(d.tags))
	if b.Err != nil {
		b.Provider = nil
	}
	return b
}
