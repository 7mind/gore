package distage

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
)

//go:generate go run ./internal/gen/cmd -out functoid_arity_gen.go

// Functoid is a computation of a T together with the list of components it needs. It is what a
// binding is made of.
//
// The planner reads the dependencies of a functoid and never runs it, so every dependency must be
// declared: a functoid cannot ask for a component while it runs. That is why functoids compose as
// an applicative ([Map], [Map2], [Zip], [Ap], [FlatAp]) and there is no flat-map.
//
// A functoid is obtained from an ordinary constructor: by reflection with [Of], or with the
// generated adapters [Fn1], [Fn2], ... and [FnE1], [FnE2], ..., which check arity and types at
// compile time and do not use reflection when called. A malformed constructor does not panic: the
// error stays in the functoid and is reported when the module that uses it is validated.
type Functoid[T any] struct {
	p   *Provider
	err error
}

// Provider returns the type-erased form of the functoid, or the error of its construction.
func (f Functoid[T]) Provider() (*Provider, error) {
	if f.err == nil && f.p == nil {
		return nil, errors.New("the zero Functoid has no computation")
	}
	return f.p, f.err
}

// erased lets non-generic code accept a functoid of any type.
func (f Functoid[T]) erased() (*Provider, error) { return f.Provider() }

type anyFunctoid interface {
	erased() (*Provider, error)
}

func failed[T any](err error) Functoid[T] { return Functoid[T]{err: err} }

// checkAssignable verifies that a provider's result can be used as a value of type want.
func checkAssignable(p *Provider, want reflect.Type) error {
	if !p.out.AssignableTo(want) {
		return fmt.Errorf("%s produces %s, which is not assignable to %s", p.name, p.out, want)
	}
	return nil
}

// plainProvider turns what From accepts into a provider: a functoid, or a constructor that is
// inspected by reflection.
func plainProvider(constructor any) (*Provider, error) {
	switch c := constructor.(type) {
	case anyFunctoid:
		return c.erased()
	case erasedLifecycle:
		return nil, errors.New("a Lifecycle is a resource: bind it with FromResource")
	}
	return extract(constructor, false)
}

// resourceProvider turns what FromResource accepts into a provider: a functoid that releases
// something, a Lifecycle value, or a constructor with a cleanup among its results.
func resourceProvider(constructor any) (*Provider, error) {
	var p *Provider
	var err error
	switch c := constructor.(type) {
	case anyFunctoid:
		p, err = c.erased()
	case erasedLifecycle:
		p = &Provider{out: c.valueType(), resource: true, name: "Lifecycle[" + c.valueType().String() + "]"}
		p.call = func(ctx context.Context, _ []any) (any, Release, error) { return c.acquire(ctx) }
	default:
		p, err = extract(constructor, true)
	}
	if err != nil {
		return nil, err
	}
	if !p.resource {
		return nil, fmt.Errorf("%s returns no cleanup: bind it with From", p.name)
	}
	return p, nil
}

// refProvider is the provider that passes on the component of another key as a value of type want.
func refProvider(key Key, want reflect.Type) (*Provider, error) {
	if key.Type == nil {
		return nil, errors.New("the key has no type")
	}
	if !key.Type.AssignableTo(want) {
		return nil, fmt.Errorf("%s is not assignable to %s", key, want)
	}
	return &Provider{
		params: []Param{{Key: key}},
		shapes: []argShape{{n: 1}},
		out:    key.Type,
		name:   "ref",
		call:   func(_ context.Context, a []any) (any, Release, error) { return a[0], nil, nil },
	}, nil
}

// valueProvider is the provider that needs nothing and produces v, a value of static type t.
func valueProvider(v any, t reflect.Type) *Provider {
	return &Provider{
		out:  t,
		name: "value",
		call: func(context.Context, []any) (any, Release, error) { return v, nil, nil },
	}
}

func build[T any](p *Provider, err error) Functoid[T] {
	if err == nil {
		err = checkAssignable(p, reflect.TypeFor[T]())
	}
	if err != nil {
		return failed[T](err)
	}
	return Functoid[T]{p: p}
}

// Of extracts a functoid from a constructor of any arity by reflection.
//
// The constructor must be a function returning (R) or (R, error), with R assignable to T; it must
// not be variadic. Every parameter is a dependency on the unnamed key of its type, with two
// exceptions: a [context.Context] receives the context of the provisioning call, and a struct with
// `di:"..."` field tags is filled field by field (see [StructOf]).
func Of[T any](constructor any) Functoid[T] { return build[T](extract(constructor, false)) }

// Resource extracts a functoid from a constructor that acquires something to be released.
//
// Accepted results, each optionally followed by an error:
//
//	(R, func())
//	(R, func() error)
//	(R, func(context.Context) error)
//	(Lifecycle[R])
//
// A [Lifecycle] value itself is accepted too. The cleanup runs when the locator that holds the
// value is closed, after everything that was created later has been released.
func Resource[T any](constructor any) Functoid[T] { return build[T](resourceProvider(constructor)) }

// Pure is the functoid that needs nothing and produces v.
func Pure[T any](v T) Functoid[T] {
	return Functoid[T]{p: valueProvider(v, reflect.TypeFor[T]())}
}

// Identity summons the component at the unnamed key of T.
func Identity[T any]() Functoid[T] { return IdentityKey[T](KeyOf[T]()) }

// IdentityKey summons the component at key as a T. The type of the key must be assignable to T;
// this is how one key is bound to another.
func IdentityKey[T any](key Key) Functoid[T] {
	p, err := refProvider(key, reflect.TypeFor[T]())
	if err != nil {
		return failed[T](err)
	}
	return Functoid[T]{p: p}
}

// Until the composed provider returns a release, each acquisition is still ours. The defer
// runs on an error, a panic or Goexit, even if the next provider never returns.
func releaseOnAbort(ctx context.Context, acquired Release, returned *Release, err *error) {
	if acquired == nil || *returned != nil {
		return
	}
	if cleanup := callRelease(context.WithoutCancel(ctx), acquired); cleanup != nil {
		// A panic normally propagates to the locator. If cleanup failed too, report both.
		if r := recover(); r != nil {
			*err = &PanicError{Value: r, Stack: debug.Stack()}
		}
		*err = errors.Join(*err, cleanup)
	}
}

// Map transforms the value a functoid produces. The dependencies stay the same.
func Map[A, B any](f Functoid[A], g func(A) B) Functoid[B] {
	p, err := f.Provider()
	if err != nil {
		return failed[B](err)
	}
	if g == nil {
		return failed[B](errors.New("Map: the function is nil"))
	}
	q := *p
	q.out = reflect.TypeFor[B]()
	q.call = func(ctx context.Context, a []any) (value any, release Release, err error) {
		v, rel, err := p.call(ctx, a)
		if err != nil {
			return nil, nil, err
		}
		defer releaseOnAbort(ctx, rel, &release, &err)
		return g(arg[A](v)), rel, nil
	}
	return Functoid[B]{p: &q}
}

func joinRelease(first, second Release) Release {
	switch {
	case first == nil:
		return second
	case second == nil:
		return first
	}
	// what was acquired last is released first
	return func(ctx context.Context) error { return errors.Join(callRelease(ctx, second), callRelease(ctx, first)) }
}

// Map2 combines the values of two functoids. The result depends on everything either of them
// depends on; both computations run, even when they are the same functoid.
func Map2[A, B, C any](fa Functoid[A], fb Functoid[B], g func(A, B) C) Functoid[C] {
	pa, errA := fa.Provider()
	pb, errB := fb.Provider()
	if err := errors.Join(errA, errB); err != nil {
		return failed[C](err)
	}
	if g == nil {
		return failed[C](errors.New("Map2: the function is nil"))
	}
	split := pa.arity()
	q := &Provider{
		params:   append(append([]Param(nil), pa.params...), pb.params...),
		shapes:   append(append([]argShape(nil), pa.shapes...), pb.shapes...),
		out:      reflect.TypeFor[C](),
		name:     pa.name + " & " + pb.name,
		file:     pa.file,
		line:     pa.line,
		resource: pa.resource || pb.resource,
	}
	q.call = func(ctx context.Context, a []any) (value any, release Release, err error) {
		va, relA, err := pa.call(ctx, a[:split])
		if err != nil {
			return nil, nil, err
		}
		defer releaseOnAbort(ctx, relA, &release, &err)
		vb, relB, err := pb.call(ctx, a[split:])
		if err != nil {
			return nil, nil, err
		}
		defer releaseOnAbort(ctx, relB, &release, &err)
		return g(arg[A](va), arg[B](vb)), joinRelease(relA, relB), nil
	}
	return Functoid[C]{p: q}
}

// Pair is the result of [Zip].
type Pair[A, B any] struct {
	First  A
	Second B
}

// Zip pairs the values of two functoids.
func Zip[A, B any](fa Functoid[A], fb Functoid[B]) Functoid[Pair[A, B]] {
	return Map2(fa, fb, func(a A, b B) Pair[A, B] { return Pair[A, B]{a, b} })
}

// Ap applies a function produced by one functoid to the value produced by another.
func Ap[A, B any](ff Functoid[func(A) B], fa Functoid[A]) Functoid[B] {
	return Map2(ff, fa, func(f func(A) B, a A) B { return f(a) })
}

// FlatAp applies to the value of fa a function produced by ff; it is [Ap] with the operands the
// other way round, and distage's flatAp. Use it to post-process a value with the help of further
// components: ff declares them as its own dependencies.
func FlatAp[A, B any](fa Functoid[A], ff Functoid[func(A) B]) Functoid[B] {
	return Map2(fa, ff, func(a A, f func(A) B) B { return f(a) })
}

func addDependencies(p *Provider, keys []Key) (*Provider, error) {
	q := *p
	q.params = append([]Param(nil), p.params...)
	q.shapes = append([]argShape(nil), p.shapes...)
	for _, k := range keys {
		if k.Type == nil {
			return nil, errors.New("AddDependency: a key has no type")
		}
		if k.Type == contextType {
			return nil, errors.New("AddDependency: context.Context is not a component")
		}
		q.params = append(q.params, Param{Key: k, kind: paramUnused})
		q.shapes = append(q.shapes, argShape{n: 1, skip: true})
	}
	return &q, nil
}

// AddDependency declares further dependencies. They are constructed before the functoid runs and
// are not passed to it.
func AddDependency[T any](f Functoid[T], keys ...Key) Functoid[T] {
	p, err := f.Provider()
	if err != nil {
		return f
	}
	q, err := addDependencies(p, keys)
	if err != nil {
		return failed[T](err)
	}
	return Functoid[T]{p: q}
}

// AddDependency is the method form of the function [AddDependency].
func (f Functoid[T]) AddDependency(keys ...Key) Functoid[T] { return AddDependency(f, keys...) }

func annotate(p *Provider, index int, name string) (*Provider, error) {
	if index < 0 || index >= len(p.params) {
		return nil, fmt.Errorf("%s has no parameter %d (it has %d)", p.name, index, len(p.params))
	}
	if name == "" {
		return nil, errors.New("a dependency name must not be empty")
	}
	switch p.params[index].kind {
	case paramContext:
		return nil, fmt.Errorf("parameter %d of %s is the context, not a component", index, p.name)
	case paramUnused:
		return nil, fmt.Errorf("parameter %d of %s is an added dependency: name its key instead", index, p.name)
	}
	params := append([]Param(nil), p.params...)
	params[index].Key = params[index].Key.Named(name)
	return p.withParams(params), nil
}

// AnnotateArg makes the parameter at a position depend on a named component. Positions are those
// of [Provider.Params]; for an ordinary constructor they are the positions of its parameters.
func AnnotateArg[T any](f Functoid[T], index int, name string) Functoid[T] {
	p, err := f.Provider()
	if err != nil {
		return f
	}
	q, err := annotate(p, index, name)
	if err != nil {
		return failed[T](err)
	}
	return Functoid[T]{p: q}
}

// AnnotateArg is the method form of the function [AnnotateArg].
func (f Functoid[T]) AnnotateArg(index int, name string) Functoid[T] {
	return AnnotateArg(f, index, name)
}

func annotateType(p *Provider, want reflect.Type, name string) (*Provider, error) {
	var hits []int
	for i, prm := range p.params {
		if prm.kind == paramDependency && prm.Key.Type == want && prm.Key.Name == "" {
			hits = append(hits, i)
		}
	}
	if len(hits) != 1 {
		return nil, fmt.Errorf("%s has %d unnamed parameters of type %s, expected exactly one: annotate by position", p.name, len(hits), want)
	}
	return annotate(p, hits[0], name)
}

// AnnotateType makes the single unnamed parameter of type P depend on a named component. It is an
// error if no parameter or more than one has that type: use [AnnotateArg] then.
func AnnotateType[P, T any](f Functoid[T], name string) Functoid[T] {
	p, err := f.Provider()
	if err != nil {
		return f
	}
	q, err := annotateType(p, reflect.TypeFor[P](), name)
	if err != nil {
		return failed[T](err)
	}
	return Functoid[T]{p: q}
}

// StructOf produces a T, a struct or a pointer to a struct, by filling its exported fields with
// components. A field tag `di:"name"` makes the field depend on a named component and `di:"-"`
// leaves the field alone.
//
// A struct that carries such tags is also filled field by field when it is a parameter of a
// constructor, which gives a constructor named dependencies without importing this package.
func StructOf[T any]() Functoid[T] {
	t := reflect.TypeFor[T]()
	st, pointer := t, false
	if t.Kind() == reflect.Pointer {
		st, pointer = t.Elem(), true
	}
	if st.Kind() != reflect.Struct {
		return failed[T](fmt.Errorf("StructOf: %s is neither a struct nor a pointer to a struct", t))
	}
	params, fields, err := structParams(st)
	if err != nil {
		return failed[T](err)
	}
	return Functoid[T]{p: &Provider{
		params: params,
		shapes: []argShape{{n: len(params), build: buildStruct(st, fields, pointer)}},
		out:    t,
		name:   "struct " + typeName(st),
		call:   func(_ context.Context, a []any) (any, Release, error) { return a[0], nil, nil },
	}}
}
