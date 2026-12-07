package distage

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"
)

// Subcontext makes a T on demand, any number of times, each time with components of its own.
//
// It is for what lives shorter than the application: the handling of one request, one job, one
// session. A subcontext is bound with [MakeSubcontext] and a module of its own. It is a component
// like any other, of type Subcontext[T]; whoever receives it calls Run:
//
//	func NewServer(handle distage.Subcontext[*Handler]) *Server { ... }
//
//	err := handle.Run(ctx, func(h *Handler) error { return h.Serve(w) }, distage.Local(request))
//
// Every Run constructs what the T needs from the module of the subcontext, with the values the
// caller passes as local dependencies, calls the function, and releases what it constructed. What
// the module of the subcontext does not bind comes from the surrounding module: it is constructed
// once, with the application, and is shared by all runs.
//
// The module of a subcontext is planned and verified together with the module around it, under
// the same activation. A Subcontext may be used from several goroutines at once.
type Subcontext[T any] struct {
	core *subcontextCore
}

// LocalValue is a component that the caller of [Subcontext.Run] supplies; see [Local].
type LocalValue struct {
	key   Key
	value any
}

// Local supplies the local dependency of type T.
func Local[T any](v T) LocalValue { return LocalValue{key: KeyOf[T](), value: v} }

// LocalNamed supplies the named local dependency of type T.
func LocalNamed[T any](name string, v T) LocalValue {
	return LocalValue{key: NamedKey[T](name), value: v}
}

// subcontextDef is what a subcontext binding adds to an ordinary binding.
type subcontextDef struct {
	module Module
	locals []Key
	// result is the key of what a run produces; extract, if set, computes it instead
	result  Key
	extract *Binding
	// newValue wraps the core into the Subcontext[T] of the binding
	newValue func(*subcontextCore) any
}

// roots are the keys that a run needs in the end.
func (d *subcontextDef) roots() []Key {
	if d.extract != nil {
		return d.extract.Provider.Dependencies()
	}
	return []Key{d.result}
}

// subcontextCore is a subcontext of one locator.
type subcontextCore struct {
	def     *subcontextDef
	key     Key
	plan    *Plan
	parent  *Locator
	timeout time.Duration
}

// produce runs the plan of the subcontext into a child locator and returns the result with it.
func (c *subcontextCore) produce(ctx context.Context, locals []LocalValue) (any, *Locator, error) {
	declared := make(map[Key]bool, len(c.def.locals))
	for _, k := range c.def.locals {
		declared[k] = true
	}
	preset := make(map[Key]any, len(locals))
	for _, l := range locals {
		switch _, twice := preset[l.key]; {
		case l.key.Type == nil:
			return nil, nil, fmt.Errorf("distage: %s: the zero LocalValue is not a local dependency", c.key)
		case !declared[l.key]:
			return nil, nil, fmt.Errorf("distage: %s: %s is not declared as a local dependency", c.key, l.key)
		case twice:
			return nil, nil, fmt.Errorf("distage: %s: the local dependency %s is given twice", c.key, l.key)
		}
		preset[l.key] = l.value
	}
	for _, s := range c.plan.steps {
		if _, given := preset[s.key]; s.kind == LocalStep && !given {
			return nil, nil, fmt.Errorf("distage: %s: the local dependency %s is not given", c.key, s.key)
		}
	}
	child, err := execute(ctx, c.plan, c.parent, preset, c.timeout)
	if err != nil {
		return nil, nil, err
	}
	if c.def.extract == nil {
		v, _ := child.find(c.def.result)
		return v, child, nil
	}
	v, err := child.call(ctx, c.def.result, c.def.extract, child.find)
	if err != nil {
		cctx, cancel := cleanupContext(ctx, c.timeout)
		defer cancel()
		cleanup := child.Close(cctx)
		var pe *ProvisioningError
		if errors.As(err, &pe) {
			pe.Cleanup = cleanup
		}
		return nil, nil, err
	}
	return v, child, nil
}

// Run constructs a T, passes it to use and releases what was constructed for it.
//
// locals are the local dependencies, see [Local]. Every local dependency that the T needs must be
// given; one that is declared and not needed may be left out, and one that is not declared is
// refused. Constructors that take a [context.Context] receive ctx.
//
// The error of use and the errors of releasing are returned joined. Releasing happens also when
// use panics, and with a context that is not cancelled when ctx is.
func (s Subcontext[T]) Run(ctx context.Context, use func(T) error, locals ...LocalValue) (err error) {
	switch {
	case s.core == nil:
		return errors.New("distage: the zero Subcontext cannot run")
	case use == nil:
		return fmt.Errorf("distage: %s: the function is nil", s.core.key)
	}
	v, child, err := s.core.produce(ctx, locals)
	if err != nil {
		return err
	}
	defer func() {
		cctx, cancel := cleanupContext(ctx, s.core.timeout)
		defer cancel()
		err = errors.Join(err, child.Close(cctx))
	}()
	var t T
	if v != nil { // a nil interface value is the zero T
		var ok bool
		if t, ok = v.(T); !ok {
			return fmt.Errorf("distage: internal error: %s produced a %T", s.core.key, v)
		}
	}
	return use(t)
}

// ---- the definition ----

// SubcontextDSL is the binding of a [Subcontext] of T; see [MakeSubcontext].
type SubcontextDSL[T any] struct {
	d       draft
	def     subcontextDef
	extract *Provider
	b       *Binding
}

// MakeSubcontext binds the component Subcontext[T]: something that makes a T on demand from the
// given module, see [Subcontext].
//
//	distage.MakeSubcontext[*Handler](RequestModule).
//		LocalDependency(distage.KeyOf[*http.Request]())
//
// A run produces the T that the module binds, or what the function given to ExtractWith computes
// from components of the module. A key that the module does not bind and that is not a local
// dependency is taken from where the subcontext is bound. Inside its own module the subcontext
// itself is available, so a component of a run can start further runs.
//
// The binding is a value: every method returns a new one and leaves its receiver unchanged.
func MakeSubcontext[T any](module Module) SubcontextDSL[T] {
	d := draft{key: KeyOf[Subcontext[T]](), kind: MakeBinding, origin: callerOrigin()}
	return sealSubcontext[T](d, subcontextDef{module: module}, nil)
}

func sealSubcontext[T any](d draft, def subcontextDef, extract *Provider) SubcontextDSL[T] {
	def.result = KeyOf[T]()
	def.newValue = func(c *subcontextCore) any { return Subcontext[T]{core: c} }
	// the provider only describes the binding: its component is made by the provisioner
	d.provider = &Provider{
		out:  reflect.TypeFor[Subcontext[T]](),
		name: "subcontext",
		call: func(context.Context, []any) (any, Release, error) {
			return nil, nil, errors.New("distage: a subcontext is not made by a provider")
		},
	}
	var errs []error
	for _, k := range def.locals {
		if err := keyError(k); err != nil {
			errs = append(errs, fmt.Errorf("local dependency: %w", err))
		}
	}
	implErr := d.implErr
	d.implErr = errors.Join(d.implErr, errors.Join(errs...), keyError(def.result))
	b := d.seal()
	d.implErr = implErr
	if b.Err == nil {
		sub := def
		sub.locals = append([]Key(nil), def.locals...)
		if extract != nil {
			sub.extract = &Binding{Key: def.result, Kind: MakeBinding, Provider: extract, Origin: d.origin}
		}
		b.sub = &sub
	}
	return SubcontextDSL[T]{d: d, def: def, extract: extract, b: b}
}

func (s SubcontextDSL[T]) base() (draft, subcontextDef) {
	if s.b == nil {
		return draft{key: KeyOf[Subcontext[T]](), kind: MakeBinding}, subcontextDef{}
	}
	return s.d, s.def
}

func (s SubcontextDSL[T]) defs() []*Binding {
	if s.b == nil {
		d, def := s.base()
		return sealSubcontext[T](d, def, nil).defs()
	}
	return []*Binding{s.b}
}

// Named gives the key of the subcontext a name.
func (s SubcontextDSL[T]) Named(name string) SubcontextDSL[T] {
	d, def := s.base()
	d.key = d.key.Named(name)
	return sealSubcontext[T](d, def, s.extract)
}

// Tagged makes the binding conditional: it applies only when the activation has all the given
// choices. The bindings inside the module of the subcontext have their own conditions.
func (s SubcontextDSL[T]) Tagged(choices ...Choice) SubcontextDSL[T] {
	d, def := s.base()
	return sealSubcontext[T](d.withTags(choices), def, s.extract)
}

// LocalDependency declares keys whose components the caller of Run supplies. They are known to
// planning and to verification as available inside the subcontext.
func (s SubcontextDSL[T]) LocalDependency(keys ...Key) SubcontextDSL[T] {
	d, def := s.base()
	def.locals = append(append([]Key(nil), def.locals...), keys...)
	return sealSubcontext[T](d, def, s.extract)
}

// ExtractWith gives the function that computes the T of a run from components of the subcontext.
// It is a constructor like any other (see [Of]); a functoid is accepted in its place. Without it
// a run produces the component of the unnamed key of T.
func (s SubcontextDSL[T]) ExtractWith(extractor any) SubcontextDSL[T] {
	d, def := s.base()
	p, err := plainProvider(extractor)
	if err == nil {
		err = checkAssignable(p, reflect.TypeFor[T]())
	}
	if err != nil {
		d.implErr = fmt.Errorf("ExtractWith: %w", err)
		return sealSubcontext[T](d, def, nil)
	}
	d.implErr = nil
	return sealSubcontext[T](d, def, p)
}
