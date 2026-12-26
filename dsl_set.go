package distage

import (
	"errors"
	"reflect"
)

// SetDSL is the binding of a set of T, the component of type []T; see [Many].
type SetDSL[T any] struct {
	decl  draft
	elems []draft
	// built holds the declaration and then one binding per element
	built []*Binding
}

// Many declares a set: the component of type []T, assembled from elements that are bound one by
// one, possibly in different modules.
//
//	distage.Many[Plugin]().
//		Add(NewAuditPlugin).Tagged(Repo.Is("prod")).
//		Add(NewMetricsPlugin)
//
// Each element has its own condition; the set holds the elements whose condition the activation
// satisfies, in the order of their definition. A [SetDSL.Weak] element also needs a strong path
// to its target. A declared set without members is an empty slice.
//
// A set is a value: every method returns a new one and leaves its receiver unchanged.
func Many[T any]() SetDSL[T] {
	return sealSet[T](draft{key: KeyOf[[]T](), kind: SetBinding, origin: callerOrigin()}, nil, nil)
}

// sealSet builds the bindings of a set. kept are the bindings that did not change and keep their
// identity: the declaration, then leading elements; nil rebuilds everything.
func sealSet[T any](decl draft, elems []draft, kept []*Binding) SetDSL[T] {
	built := make([]*Binding, 0, len(elems)+1)
	if len(kept) == 0 {
		built = append(built, decl.seal())
	} else {
		built = append(built, kept...)
	}
	for _, e := range elems[len(built)-1:] {
		built = append(built, e.seal())
	}
	return SetDSL[T]{decl: decl, elems: elems, built: built}
}

// base returns the declaration draft; the zero SetDSL is a set declared nowhere.
func (s SetDSL[T]) base() draft {
	if s.built == nil {
		return draft{key: KeyOf[[]T](), kind: SetBinding}
	}
	return s.decl
}

func (s SetDSL[T]) defs() []*Binding {
	if s.built == nil {
		return []*Binding{s.base().seal()}
	}
	return s.built
}

// Named gives the key of the set a name.
func (s SetDSL[T]) Named(name string) SetDSL[T] {
	decl := s.base()
	decl.key = decl.key.Named(name)
	elems := make([]draft, len(s.elems))
	for i, e := range s.elems {
		e.key = decl.key
		elems[i] = e
	}
	return sealSet[T](decl, elems, nil)
}

func (s SetDSL[T]) add(kind BindingKind, p *Provider, err error, origin Origin) SetDSL[T] {
	if err == nil {
		err = checkAssignable(p, reflect.TypeFor[T]())
	}
	decl := s.base()
	e := draft{key: decl.key, kind: kind, origin: origin}.withProvider(p, err)
	elems := append(append(make([]draft, 0, len(s.elems)+1), s.elems...), e)
	return sealSet[T](decl, elems, s.built)
}

// Add adds an element made by a constructor or a functoid, as [MakeDSL.From] does for a single
// component. Its result must be assignable to T.
func (s SetDSL[T]) Add(constructor any) SetDSL[T] {
	p, err := plainProvider(constructor)
	return s.add(ElementBinding, p, err, callerOrigin())
}

// AddValue adds an element that exists already.
func (s SetDSL[T]) AddValue(v T) SetDSL[T] {
	return s.add(ElementBinding, valueProvider(v, reflect.TypeFor[T]()), nil, callerOrigin())
}

// Ref adds the component of another key as an element. Its type must be assignable to T.
func (s SetDSL[T]) Ref(key Key) SetDSL[T] {
	p, err := refProvider(key, reflect.TypeFor[T]())
	return s.add(ElementBinding, p, err, callerOrigin())
}

// Weak is like [SetDSL.Ref], but does not make the target necessary. The element is included
// only when the plan already needs the key through a root or a strong dependency and selects a
// binding for it in this scope. Imports and caller-supplied locals do not count.
func (s SetDSL[T]) Weak(key Key) SetDSL[T] {
	if err := keyError(key); err != nil {
		return s.add(WeakElementBinding, nil, err, callerOrigin())
	}
	p, err := refProvider(key, reflect.TypeFor[T]())
	if err == nil {
		p.name = "weak"
	}
	return s.add(WeakElementBinding, p, err, callerOrigin())
}

// Tagged makes the element added last conditional: it is in the set only when the activation has
// all the given choices. A set itself has no condition.
func (s SetDSL[T]) Tagged(choices ...Choice) SetDSL[T] {
	decl := s.base()
	if len(s.elems) == 0 {
		decl.implErr = errors.Join(decl.implErr, errors.New("Tagged before Add: a set has no condition, its elements have"))
		return sealSet[T](decl, nil, nil)
	}
	last := len(s.elems) - 1
	elems := append([]draft(nil), s.elems...)
	elems[last] = elems[last].withTags(choices)
	// the declaration and the elements before the last stay what they are
	return sealSet[T](decl, elems, s.built[:last+1])
}
