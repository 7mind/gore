package distage

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"time"
)

// cleanupContext is the context for releasing on behalf of the caller: it outlives the
// cancellation of ctx and has a deadline only when one is configured.
func cleanupContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx = context.WithoutCancel(ctx)
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	return ctx, func() {}
}

// Produce executes a plan: it runs the provider of every step in order and returns a locator with
// the components. Every call makes its own components; the plan can be produced again.
//
// The steps run one after another on the calling goroutine. A constructor that takes a
// [context.Context] receives ctx. When ctx is done between two steps, or a provider fails or
// panics, Produce stops, releases everything it acquired, in the reverse order of acquisition, and
// returns a [ProvisioningError]; a panic becomes a [PanicError] inside it.
//
// The keys the plan imports must be in the parent locator of the injector.
func (inj *Injector) Produce(ctx context.Context, plan *Plan) (*Locator, error) {
	if plan == nil {
		return nil, errors.New("distage: Produce: the plan is nil")
	}
	var parent *Locator
	var timeout time.Duration
	if inj != nil {
		parent, timeout = inj.parent, inj.cleanupTimeout
	}
	return execute(ctx, plan, parent, nil, timeout)
}

// execute runs the steps of a plan into a new locator. preset are components that exist before
// the first step.
func execute(ctx context.Context, plan *Plan, parent *Locator, preset map[Key]any, timeout time.Duration) (_ *Locator, err error) {
	if parent != nil && parent.closed.Load() {
		return nil, fmt.Errorf("distage: Produce: the parent locator: %w", ErrClosed)
	}
	loc := &Locator{parent: parent, plan: plan, timeout: timeout, instances: make(map[Key]any, len(plan.steps)+len(preset))}
	for k, v := range preset {
		loc.instances[k] = v
	}
	// before anything is acquired
	for _, s := range plan.steps {
		if s.kind == ImportStep && !loc.has(s.key) {
			return nil, fmt.Errorf("distage: Produce: the plan imports %s, which the parent locator does not have", s.key)
		}
	}

	finished := false
	defer func() {
		if finished {
			return
		}
		// A step failed, or a constructor ended the goroutine (runtime.Goexit, as t.FailNow does):
		// what was acquired must not leak.
		cctx, cancel := cleanupContext(ctx, timeout)
		defer cancel()
		cleanup := loc.Close(cctx)
		var pe *ProvisioningError
		if errors.As(err, &pe) {
			pe.Cleanup = cleanup
		}
	}()
	for _, s := range plan.steps {
		if cerr := ctx.Err(); cerr != nil {
			return nil, &ProvisioningError{Key: s.key, Err: cerr}
		}
		if err := loc.run(ctx, s); err != nil {
			return nil, err
		}
	}
	finished = true
	return loc, nil
}

// run executes one step.
func (l *Locator) run(ctx context.Context, s *step) error {
	switch s.kind {
	case ImportStep, LocalStep:
		return nil
	case SetStep:
		elem := s.key.Type.Elem()
		slice := reflect.MakeSlice(s.key.Type, 0, len(s.elements))
		for _, e := range s.elements {
			v, err := l.call(ctx, s.key, e, l.find)
			if err != nil {
				return err
			}
			if v == nil { // a nil interface value
				slice = reflect.Append(slice, reflect.Zero(elem))
			} else {
				slice = reflect.Append(slice, reflect.ValueOf(v))
			}
		}
		l.instances[s.key] = slice.Interface()
	default:
		var v any
		if s.sub != nil {
			// a subcontext of this locator: its runs are children of it
			v = s.binding.sub.newValue(&subcontextCore{def: s.binding.sub, key: s.key, plan: s.sub, parent: l, timeout: l.timeout})
		} else {
			var err error
			if v, err = l.call(ctx, s.key, s.binding, l.find); err != nil {
				return err
			}
		}
		var err error
		for _, m := range s.modifications {
			soFar := v
			// a modification receives the component as it is so far under the key of the step
			v, err = l.call(ctx, s.key, m, func(k Key) (any, bool) {
				if k == s.key {
					return soFar, true
				}
				return l.find(k)
			})
			if err != nil {
				return err
			}
		}
		l.instances[s.key] = v
	}
	l.keys = append(l.keys, s.key)
	return nil
}

// call runs the provider of a binding. What it acquired is recorded at once, so that a failure of
// anything that follows releases it.
func (l *Locator) call(ctx context.Context, key Key, b *Binding, lookup func(Key) (any, bool)) (v any, err error) {
	defer func() {
		if r := recover(); r != nil {
			v, err = nil, &ProvisioningError{Key: key, Binding: b.view(), Err: &PanicError{Value: r, Stack: debug.Stack()}}
		}
	}()
	v, release, cerr := b.Provider.invoke(ctx, lookup)
	if cerr != nil {
		return nil, &ProvisioningError{Key: key, Binding: b.view(), Err: cerr}
	}
	if release != nil {
		l.releases = append(l.releases, acquired{key: key, release: release})
	}
	return v, nil
}

// runProvider turns the function of Run into a provider without a value.
func runProvider(fn any) (*Provider, error) {
	s, err := inspect(fn, false, true)
	if err != nil {
		return nil, err
	}
	if s.shape != shapeNoValue {
		return nil, fmt.Errorf("the function must return nothing or an error: %s", s.typ)
	}
	in := make([]reflect.Type, s.typ.NumIn())
	for i := range in {
		in[i] = s.typ.In(i)
	}
	params, shapes, err := expandParams(in)
	if err != nil {
		return nil, err
	}
	p := &Provider{params: params, shapes: shapes, out: reflect.TypeFor[struct{}]()}
	p.name, p.file, p.line = describe(s.fn)
	p.call = func(_ context.Context, args []any) (any, Release, error) {
		res := s.fn.Call(reflectArgs(s.typ, args))
		if s.fallible && !res[0].IsNil() {
			return nil, nil, res[0].Interface().(error)
		}
		return nil, nil, nil
	}
	return p, nil
}

// Run makes a plan whose roots are the parameters of fn, produces it, calls fn with the components
// and closes the locator:
//
//	err := injector.Run(ctx, App, activation, func(server *HTTPServer) error {
//		return server.Serve(ctx)
//	})
//
// fn returns nothing or an error. Its parameters mean what the parameters of a constructor mean
// (see [Of]): a [context.Context] receives ctx, and a struct with `di` tags names its dependencies.
//
// The components are released when fn returns, also when it panics, with a context that is not
// cancelled when ctx is (see [CleanupTimeout]). The error of fn and the errors of releasing are
// returned joined.
func (inj *Injector) Run(ctx context.Context, m Module, activation Activation, fn any) (err error) {
	p, err := runProvider(fn)
	if err != nil {
		return fmt.Errorf("distage: Run: %w", err)
	}
	plan, err := inj.Plan(m, activation, p.Dependencies()...)
	if err != nil {
		return err
	}
	loc, err := inj.Produce(ctx, plan)
	if err != nil {
		return err
	}
	defer func() {
		var timeout time.Duration
		if inj != nil {
			timeout = inj.cleanupTimeout
		}
		cctx, cancel := cleanupContext(ctx, timeout)
		defer cancel()
		err = errors.Join(err, loc.Close(cctx))
	}()
	_, _, err = p.invoke(ctx, loc.find)
	return err
}
