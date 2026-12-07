package distage

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
)

var (
	errorType   = reflect.TypeFor[error]()
	contextType = reflect.TypeFor[context.Context]()

	errNilAcquire = errors.New("Lifecycle.Acquire is nil")
)

type paramKind uint8

const (
	paramDependency paramKind = iota
	// paramUnused is a dependency that orders construction but is not passed to the function.
	paramUnused
	// paramContext receives the context of the provisioning call; it is not a dependency.
	paramContext
)

// Param is one parameter of a [Provider].
type Param struct {
	// Key is the component the parameter receives.
	Key  Key
	kind paramKind
}

// Unused reports whether the parameter was added by AddDependency: it is constructed before the
// provider runs but is not passed to it.
func (p Param) Unused() bool { return p.kind == paramUnused }

// Context reports whether the parameter receives the context of the provisioning call instead of
// a component.
func (p Param) Context() bool { return p.kind == paramContext }

// argShape says how a run of parameters becomes one argument of the underlying function.
type argShape struct {
	n int // how many parameters it consumes
	// skip: the parameters are not passed at all (unused dependencies)
	skip bool
	// build folds the values of the parameters into the argument; nil passes the single value through
	build func(vals []any) any
}

// Provider is a function together with what it needs: the type-erased form of a [Functoid] that the
// planner works with. A provider is immutable; every operation returns a new one.
//
// Parameters are positional and the same key may occur at several positions. Dependencies are the
// set of their keys: sharing an instance between two positions is the business of whoever invokes
// the provider, and two providers that need the same component are still two computations.
type Provider struct {
	params []Param
	shapes []argShape
	out    reflect.Type
	// call receives one argument per shape that is not skipped
	call func(ctx context.Context, args []any) (any, Release, error)
	name string
	file string
	line int
	// resource: the provider may return a Release
	resource bool
}

// Params returns the parameters in order.
func (p *Provider) Params() []Param { return append([]Param(nil), p.params...) }

// Out returns the type of the value the provider produces.
func (p *Provider) Out() reflect.Type { return p.out }

// Resource reports whether the provider acquires something that must be released.
func (p *Provider) Resource() bool { return p.resource }

// Dependencies returns the keys the provider needs, each once, in order of first occurrence.
func (p *Provider) Dependencies() []Key {
	seen := make(map[Key]bool, len(p.params))
	var out []Key
	for _, prm := range p.params {
		if prm.kind == paramContext || seen[prm.Key] {
			continue
		}
		seen[prm.Key] = true
		out = append(out, prm.Key)
	}
	return out
}

// Name describes the underlying function, for plans and error messages.
func (p *Provider) Name() string { return p.name }

// String renders the provider as "name(parameters) result".
func (p *Provider) String() string {
	var b strings.Builder
	b.WriteString(p.name)
	b.WriteByte('(')
	for i, prm := range p.params {
		if i > 0 {
			b.WriteString(", ")
		}
		switch prm.kind {
		case paramContext:
			b.WriteString("ctx")
		case paramUnused:
			b.WriteString("+" + prm.Key.String())
		default:
			b.WriteString(prm.Key.String())
		}
	}
	b.WriteString(") ")
	b.WriteString(typeName(p.out))
	return b.String()
}

func (p *Provider) arity() int {
	n := 0
	for _, s := range p.shapes {
		if !s.skip {
			n++
		}
	}
	return n
}

// invoke fetches every dependency through lookup and calls the function.
func (p *Provider) invoke(ctx context.Context, lookup func(Key) (any, bool)) (any, Release, error) {
	fetch := func(prm Param) (any, error) {
		if prm.kind == paramContext {
			return ctx, nil
		}
		v, ok := lookup(prm.Key)
		if !ok {
			return nil, fmt.Errorf("no instance of %s for %s", prm.Key, p.name)
		}
		return v, nil
	}
	args := make([]any, 0, len(p.shapes))
	i := 0
	for _, s := range p.shapes {
		group := p.params[i : i+s.n]
		i += s.n
		switch {
		case s.skip:
		case s.build == nil:
			v, err := fetch(group[0])
			if err != nil {
				return nil, nil, err
			}
			args = append(args, v)
		default:
			vals := make([]any, len(group))
			for j, prm := range group {
				v, err := fetch(prm)
				if err != nil {
					return nil, nil, err
				}
				vals[j] = v
			}
			args = append(args, s.build(vals))
		}
	}
	return p.call(ctx, args)
}

// withParams returns a copy with other parameters of the same shape.
func (p *Provider) withParams(params []Param) *Provider {
	q := *p
	q.params = params
	return &q
}

// ---- parameters ----

// paramObject reports whether a parameter type is a struct whose fields are injected one by one:
// a struct type with at least one field tagged `di:"..."`. The tag is plain text, so declaring
// such a struct needs no import of this package.
func paramObject(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	for i := 0; i < t.NumField(); i++ {
		if _, ok := t.Field(i).Tag.Lookup("di"); ok {
			return true
		}
	}
	return false
}

// structParams lists the injected fields of a struct type: its exported fields, minus those tagged
// `di:"-"`. A tag `di:"name"` names the dependency of the field.
func structParams(st reflect.Type) (params []Param, fields []int, err error) {
	for i := 0; i < st.NumField(); i++ {
		f := st.Field(i)
		tag, tagged := f.Tag.Lookup("di")
		if tag == "-" {
			continue
		}
		if !f.IsExported() {
			if tagged {
				return nil, nil, fmt.Errorf("field %s.%s has a di tag but is not exported", st, f.Name)
			}
			continue
		}
		if f.Type == contextType {
			return nil, nil, fmt.Errorf("field %s.%s is a context.Context: take the context as a parameter of the constructor", st, f.Name)
		}
		params = append(params, Param{Key: Key{Type: f.Type, Name: tag}})
		fields = append(fields, i)
	}
	return params, fields, nil
}

func buildStruct(st reflect.Type, fields []int, pointer bool) func(vals []any) any {
	return func(vals []any) any {
		pv := reflect.New(st)
		for j, idx := range fields {
			if vals[j] != nil { // a nil interface value: the zero field is already that
				pv.Elem().Field(idx).Set(reflect.ValueOf(vals[j]))
			}
		}
		if pointer {
			return pv.Interface()
		}
		return pv.Elem().Interface()
	}
}

// expandParams turns the parameter types of a function into provider parameters.
func expandParams(in []reflect.Type) ([]Param, []argShape, error) {
	var params []Param
	var shapes []argShape
	for _, t := range in {
		switch {
		case t == contextType:
			params = append(params, Param{Key: Key{Type: t}, kind: paramContext})
			shapes = append(shapes, argShape{n: 1})
		case paramObject(t):
			ps, fields, err := structParams(t)
			if err != nil {
				return nil, nil, err
			}
			params = append(params, ps...)
			shapes = append(shapes, argShape{n: len(ps), build: buildStruct(t, fields, false)})
		default:
			params = append(params, Param{Key: Key{Type: t}})
			shapes = append(shapes, argShape{n: 1})
		}
	}
	return params, shapes, nil
}

// describe names a function value for diagnostics.
func describe(fn reflect.Value) (name, file string, line int) {
	if fn.Kind() != reflect.Func || fn.IsNil() {
		return "<nil>", "", 0
	}
	f := runtime.FuncForPC(fn.Pointer())
	if f == nil {
		return fn.Type().String(), "", 0
	}
	file, line = f.FileLine(fn.Pointer())
	name = f.Name()
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	return name, file, line
}

// ---- reflective extraction ----

type resultShape uint8

const (
	shapeValue     resultShape = iota // (T) or (T, error)
	shapeCleanup                      // (T, cleanup) or (T, cleanup, error)
	shapeLifecycle                    // (Lifecycle[T]) or (Lifecycle[T], error)
	shapeNoValue                      // () or (error): only for functions run against a locator
)

type signature struct {
	fn       reflect.Value
	typ      reflect.Type
	shape    resultShape
	out      reflect.Type // the produced type; nil for shapeNoValue
	fallible bool
	cleanup  int // index of the cleanup result, shapeCleanup only
}

var cleanupTypes = []reflect.Type{
	reflect.TypeFor[func()](),
	reflect.TypeFor[func() error](),
	reflect.TypeFor[func(context.Context) error](),
}

func isCleanup(t reflect.Type) bool {
	if t.Kind() != reflect.Func {
		return false
	}
	for _, c := range cleanupTypes {
		if t.ConvertibleTo(c) {
			return true
		}
	}
	return false
}

// inspect validates a constructor and classifies its results. Nothing is called.
func inspect(fn any, allowResource, allowNoValue bool) (*signature, error) {
	if fn == nil {
		return nil, errors.New("the constructor is nil")
	}
	v := reflect.ValueOf(fn)
	t := v.Type()
	if t.Kind() != reflect.Func {
		return nil, fmt.Errorf("the constructor must be a function, got a value of type %s (FromValue binds a value)", t)
	}
	if v.IsNil() {
		return nil, fmt.Errorf("the constructor is a nil %s", t)
	}
	if t.IsVariadic() {
		return nil, fmt.Errorf("variadic constructors are not supported: %s", t)
	}
	s := &signature{fn: v, typ: t}
	n := t.NumOut()
	if n > 0 && t.Out(n-1) == errorType {
		s.fallible = true
		n--
	}
	switch {
	case n == 0 && allowNoValue:
		s.shape = shapeNoValue
		return s, nil
	case n == 0:
		return nil, fmt.Errorf("the constructor returns no value: %s", t)
	case n == 1 && t.Out(0).Implements(erasedLifecycleType):
		s.shape = shapeLifecycle
		s.out = reflect.Zero(t.Out(0)).Interface().(erasedLifecycle).valueType()
	case n == 1:
		s.shape, s.out = shapeValue, t.Out(0)
	case n == 2 && isCleanup(t.Out(1)):
		s.shape, s.out, s.cleanup = shapeCleanup, t.Out(0), 1
	default:
		return nil, fmt.Errorf("unsupported results, expected (T), (T, error), (T, cleanup) or (T, cleanup, error): %s", t)
	}
	if s.out == errorType {
		return nil, fmt.Errorf("the constructor produces only an error: %s", t)
	}
	if s.shape != shapeValue && !allowResource {
		return nil, fmt.Errorf("the constructor returns a resource (%s): bind it with FromResource", t)
	}
	return s, nil
}

func toRelease(cleanup reflect.Value) Release {
	if cleanup.IsNil() {
		return nil
	}
	switch f := cleanup.Interface().(type) {
	case func():
		return func(context.Context) error { f(); return nil }
	case func() error:
		return func(context.Context) error { return f() }
	case func(context.Context) error:
		return f
	}
	// a defined function type: convert to the matching plain one
	for _, c := range cleanupTypes {
		if cleanup.Type().ConvertibleTo(c) {
			return toRelease(cleanup.Convert(c))
		}
	}
	return nil
}

// reflectArgs converts erased arguments for reflect.Value.Call. A nil `any` is a nil interface
// value whose static type was lost; it becomes the zero value of the parameter's type.
func reflectArgs(t reflect.Type, args []any) []reflect.Value {
	out := make([]reflect.Value, len(args))
	for i, a := range args {
		if a == nil {
			out[i] = reflect.Zero(t.In(i))
		} else {
			out[i] = reflect.ValueOf(a)
		}
	}
	return out
}

// extract builds a provider from a constructor by reflection.
func extract(fn any, allowResource bool) (*Provider, error) {
	s, err := inspect(fn, allowResource, false)
	if err != nil {
		return nil, err
	}
	in := make([]reflect.Type, s.typ.NumIn())
	for i := range in {
		in[i] = s.typ.In(i)
	}
	params, shapes, err := expandParams(in)
	if err != nil {
		return nil, err
	}
	p := &Provider{params: params, shapes: shapes, out: s.out, resource: s.shape != shapeValue}
	p.name, p.file, p.line = describe(s.fn)
	last := s.typ.NumOut() - 1
	p.call = func(ctx context.Context, args []any) (any, Release, error) {
		res := s.fn.Call(reflectArgs(s.typ, args))
		if s.fallible && !res[last].IsNil() {
			return nil, nil, res[last].Interface().(error)
		}
		switch s.shape {
		case shapeCleanup:
			return res[0].Interface(), toRelease(res[s.cleanup]), nil
		case shapeLifecycle:
			return res[0].Interface().(erasedLifecycle).acquire(ctx)
		}
		return res[0].Interface(), nil, nil
	}
	return p, nil
}

// arg converts one erased argument back to its type. A nil `any` is the zero value: a nil
// interface cannot be type-asserted to an interface type.
func arg[A any](v any) A {
	if v == nil {
		var zero A
		return zero
	}
	return v.(A)
}

// typedProvider builds the provider of a statically typed adapter.
func typedProvider(f any, in []reflect.Type, out reflect.Type, call func(ctx context.Context, args []any) (any, Release, error)) (*Provider, error) {
	fv := reflect.ValueOf(f)
	if fv.IsNil() {
		return nil, fmt.Errorf("the constructor is a nil %s", fv.Type())
	}
	if out == errorType {
		return nil, fmt.Errorf("the constructor produces only an error: %s", fv.Type())
	}
	params, shapes, err := expandParams(in)
	if err != nil {
		return nil, err
	}
	p := &Provider{params: params, shapes: shapes, out: out, call: call}
	p.name, p.file, p.line = describe(fv)
	return p, nil
}
