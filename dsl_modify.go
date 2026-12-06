package distage

import (
	"errors"
	"fmt"
	"reflect"
)

// ModifyDSL is a modification of the component of type T; see [Modify].
type ModifyDSL[T any] struct {
	d draft
	// raw is the function as given; the binding has its first parameter tied to the key
	raw *Provider
	b   *Binding
}

var errNoModification = errors.New("no function: use By")

// Modify transforms a component that some other binding makes:
//
//	distage.Modify[*slog.Logger]().By(func(l *slog.Logger, name ServiceName) *slog.Logger {
//		return l.With("service", string(name))
//	})
//
// The modifications of a key whose condition the activation satisfies are applied in the order of
// their definition, after the component was made and before anything receives it. Modifying a key
// that nothing makes is a planning error.
//
// A modification is a value: every method returns a new one and leaves its receiver unchanged.
func Modify[T any]() ModifyDSL[T] {
	return sealModify[T](draft{key: KeyOf[T](), kind: ModifyBinding, origin: callerOrigin(), implErr: errNoModification}, nil)
}

func sealModify[T any](d draft, raw *Provider) ModifyDSL[T] {
	if raw != nil {
		// the first parameter is the component itself, under whatever name the key has now
		params := append([]Param(nil), raw.params...)
		params[0].Key = d.key
		d.provider = raw.withParams(params)
	}
	return ModifyDSL[T]{d: d, raw: raw, b: d.seal()}
}

func (m ModifyDSL[T]) draft() draft {
	if m.b == nil {
		return draft{key: KeyOf[T](), kind: ModifyBinding, implErr: errNoModification}
	}
	return m.d
}

func (m ModifyDSL[T]) defs() []*Binding {
	if m.b == nil {
		return []*Binding{m.draft().seal()}
	}
	return []*Binding{m.b}
}

// Named selects the named component of type T.
func (m ModifyDSL[T]) Named(name string) ModifyDSL[T] {
	d := m.draft()
	d.key = d.key.Named(name)
	return sealModify[T](d, m.raw)
}

// Tagged makes the modification conditional: it is applied only when the activation has all the
// given choices. Repeated calls add to the condition.
func (m ModifyDSL[T]) Tagged(choices ...Choice) ModifyDSL[T] {
	return sealModify[T](m.draft().withTags(choices), m.raw)
}

// By gives the function that modifies the component. Its first parameter receives the component as
// it is so far and its result, which must be assignable to T, replaces it; further parameters are
// dependencies, as for a constructor. The function may also return an error, and a functoid is
// accepted in its place.
func (m ModifyDSL[T]) By(mutator any) ModifyDSL[T] {
	d := m.draft()
	t := reflect.TypeFor[T]()
	p, err := plainProvider(mutator)
	if err == nil {
		err = checkAssignable(p, t)
	}
	if err == nil {
		switch {
		case len(p.params) == 0:
			err = fmt.Errorf("%s has no parameter to receive the %s it modifies", p.name, t)
		case p.shapes[0].skip || p.shapes[0].build != nil || p.params[0].kind != paramDependency:
			err = fmt.Errorf("the first parameter of %s must receive the %s it modifies", p.name, t)
		case !t.AssignableTo(p.params[0].Key.Type):
			err = fmt.Errorf("the first parameter of %s has type %s, which cannot receive the %s it modifies", p.name, p.params[0].Key.Type, t)
		}
	}
	if err != nil {
		d.provider, d.implErr = nil, err
		return sealModify[T](d, nil)
	}
	d.implErr = nil
	return sealModify[T](d, p)
}
