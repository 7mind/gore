package distage

import (
	"errors"
	"reflect"
)

// MakeDSL is a binding of the key of T that has no implementation yet; see [Make].
type MakeDSL[T any] struct {
	d draft
	b *Binding
}

// BoundDSL is a binding of the key of T with its implementation; see [Make].
type BoundDSL[T any] struct {
	d       draft
	aliases []aliasDraft
	// built holds the binding and one reference binding per alias
	built []*Binding
}

type aliasDraft struct {
	key    Key
	origin Origin
}

// Make starts the binding of the component of type T:
//
//	distage.Make[Repository]().Tagged(Repo.Is("prod")).From(NewPostgresRepository)
//	distage.Make[string]().Named("dsn").FromValue("postgres://...")
//	distage.Make[*Pool]().FromResource(NewPool)
//
// T is the type other components ask for. When it is an interface, the implementation is named
// explicitly, and that it implements T is checked when the binding is built.
//
// A binding is a value: every method returns a new binding and leaves its receiver unchanged.
func Make[T any]() MakeDSL[T] {
	return sealMake[T](draft{key: KeyOf[T](), kind: MakeBinding, origin: callerOrigin(), implErr: errNoImplementation})
}

func sealMake[T any](d draft) MakeDSL[T] { return MakeDSL[T]{d: d, b: d.seal()} }

// draft returns the draft of the receiver; the zero MakeDSL is a binding defined nowhere.
func (m MakeDSL[T]) draft() draft {
	if m.b == nil {
		return draft{key: KeyOf[T](), kind: MakeBinding, implErr: errNoImplementation}
	}
	return m.d
}

func (m MakeDSL[T]) defs() []*Binding {
	if m.b == nil {
		return []*Binding{m.draft().seal()}
	}
	return []*Binding{m.b}
}

// Named gives the key a name, which tells it apart from other components of the same type.
func (m MakeDSL[T]) Named(name string) MakeDSL[T] {
	d := m.draft()
	d.key = d.key.Named(name)
	return sealMake[T](d)
}

// Tagged makes the binding conditional: it applies only when the activation has all the given
// choices. Repeated calls add to the condition.
func (m MakeDSL[T]) Tagged(choices ...Choice) MakeDSL[T] {
	return sealMake[T](m.draft().withTags(choices))
}

// Annotated attaches values to the definition. Planning ignores them: they are read back from
// [Binding.Annotations] by tools that inspect modules. Repeated calls add values. Aliases of the
// binding do not carry them.
func (m MakeDSL[T]) Annotated(values ...any) MakeDSL[T] {
	return sealMake[T](m.draft().withAnnotations(values))
}

func (m MakeDSL[T]) bound(p *Provider, err error) BoundDSL[T] {
	if err == nil {
		err = checkAssignable(p, reflect.TypeFor[T]())
	}
	return sealBound[T](m.draft().withProvider(p, err), nil)
}

// From binds the key to a constructor: a function returning (R) or (R, error), with R assignable
// to T, whose parameters are the dependencies (see [Of]). A [Functoid] is accepted in place of the
// function, which is how typed adapters, factories and composed computations are bound:
//
//	distage.Make[*Service]().From(distage.Fn2(NewService))
//	distage.Make[WidgetFactory]().From(distage.Factory[WidgetFactory](NewWidget))
func (m MakeDSL[T]) From(constructor any) BoundDSL[T] { return m.bound(plainProvider(constructor)) }

// FromValue binds the key to a value that exists already.
func (m MakeDSL[T]) FromValue(v T) BoundDSL[T] {
	return m.bound(valueProvider(v, reflect.TypeFor[T]()), nil)
}

// FromResource binds the key to a constructor that acquires something to be released: one of the
// shapes listed at [Resource], a [Lifecycle] value, or a functoid of a resource.
func (m MakeDSL[T]) FromResource(constructor any) BoundDSL[T] {
	return m.bound(resourceProvider(constructor))
}

// Using binds the key to the component of another key, whose type must be assignable to T. It
// says which of the existing components serves as the T:
//
//	distage.Make[Repository]().Using(distage.KeyOf[*PostgresRepository]())
func (m MakeDSL[T]) Using(key Key) BoundDSL[T] {
	return m.bound(refProvider(key, reflect.TypeFor[T]()))
}

func sealBound[T any](d draft, aliases []aliasDraft) BoundDSL[T] {
	main := d.seal()
	built := []*Binding{main}
	for _, a := range aliases {
		ref := draft{key: a.key, kind: MakeBinding, tags: d.tags, origin: a.origin}
		switch {
		case a.key.Type == nil: // sealing reports the key
		case a.key == d.key:
			ref.implErr = errors.New("an alias must differ from the key it is an alias of")
		default:
			ref = ref.withProvider(refProvider(d.key, a.key.Type))
		}
		built = append(built, ref.seal())
	}
	return BoundDSL[T]{d: d, aliases: aliases, built: built}
}

func (b BoundDSL[T]) defs() []*Binding {
	if b.built == nil {
		var zero MakeDSL[T]
		return zero.defs()
	}
	return b.built
}

func (b BoundDSL[T]) draft() draft {
	if b.built == nil {
		var zero MakeDSL[T]
		return zero.draft()
	}
	return b.d
}

// Named gives the key a name, which tells it apart from other components of the same type.
func (b BoundDSL[T]) Named(name string) BoundDSL[T] {
	d := b.draft()
	d.key = d.key.Named(name)
	return sealBound[T](d, b.aliases)
}

// Tagged makes the binding, and its aliases, conditional: it applies only when the activation has
// all the given choices. Repeated calls add to the condition.
func (b BoundDSL[T]) Tagged(choices ...Choice) BoundDSL[T] {
	return sealBound[T](b.draft().withTags(choices), b.aliases)
}

// Annotated attaches values to the definition; see [MakeDSL.Annotated].
func (b BoundDSL[T]) Annotated(values ...any) BoundDSL[T] {
	return sealBound[T](b.draft().withAnnotations(values), b.aliases)
}

// change applies a transformation to the provider of the binding.
func (b BoundDSL[T]) change(f func(*Provider) (*Provider, error)) BoundDSL[T] {
	d := b.draft()
	if d.provider == nil {
		return b // the binding is faulty already; its first error is the one to report
	}
	return sealBound[T](d.withProvider(f(d.provider)), b.aliases)
}

// AnnotateArg makes the parameter at a position depend on a named component; see the function
// [AnnotateArg].
func (b BoundDSL[T]) AnnotateArg(index int, name string) BoundDSL[T] {
	return b.change(func(p *Provider) (*Provider, error) { return annotate(p, index, name) })
}

// AddDependency declares further dependencies, which are constructed before this component and
// are not passed to its constructor.
func (b BoundDSL[T]) AddDependency(keys ...Key) BoundDSL[T] {
	return b.change(func(p *Provider) (*Provider, error) { return addDependencies(p, keys) })
}

// Aliased makes the same component available under another key as well, under the same condition.
// The type of T must be assignable to the type of that key.
func (b BoundDSL[T]) Aliased(as Key) BoundDSL[T] {
	aliases := append(append([]aliasDraft(nil), b.aliases...), aliasDraft{key: as, origin: callerOrigin()})
	return sealBound[T](b.draft(), aliases)
}
