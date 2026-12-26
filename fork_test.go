package distage

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

func TestForkPerAcquisition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type mark struct{}
		started := make(chan string, 2)
		worker := Fork(func(ctx context.Context) error {
			started <- ctx.Value(mark{}).(string)
			<-ctx.Done()
			return ctx.Err()
		})
		m := ModuleOf(Make[Fiber]().FromResource(worker), Make[int]().FromValue(1))
		inj := NewInjector()
		key := KeyOf[Fiber]()
		if r := inj.Verify(m, Roots(key)); !r.OK() {
			t.Fatal(r)
		}
		p := mustPlan(t, m, Activation{}, key)
		if err := inj.Run(bg, m, Activation{}, func(int) {}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(started) != 0 {
			t.Fatal("started before acquisition")
		}

		parent, cancel := context.WithCancel(bg)
		defer cancel()
		start := func(name string) Fiber {
			loc, err := inj.Produce(context.WithValue(parent, mark{}, name), p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := loc.Close(bg); err != nil {
					t.Error(err)
				}
			})
			if got := <-started; got != name {
				t.Fatalf("worker received %q, want %q", got, name)
			}
			return mustGet[Fiber](t, loc)
		}
		a, b := start("first"), start("second")
		a.Cancel()
		a.Cancel()
		<-a.Done()
		if err := a.Wait(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-b.Done():
			t.Fatal("cancelling one acquisition stopped the other")
		default:
		}
		cancel()
		if err := b.Wait(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestForkJoinsBeforeReleasingDependencies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopping, finish, released := make(chan struct{}), make(chan struct{}), make(chan struct{})
		m := ModuleOf(
			Make[int]().FromResource(func() (int, func()) { return 1, func() { close(released) } }),
			Make[Fiber]().FromResource(func(int) Lifecycle[Fiber] {
				return Fork(func(ctx context.Context) error {
					<-ctx.Done()
					close(stopping)
					<-finish
					return ctx.Err()
				})
			}),
		)
		loc := mustProduce(t, NewInjector(), m, Activation{}, KeyOf[Fiber]())
		cleanup, cancel := context.WithCancel(bg)
		cancel()
		closed := make(chan error, 1)
		go func() { closed <- loc.Close(cleanup) }()
		<-stopping
		synctest.Wait()
		select {
		case <-released:
			t.Error("released a dependency while the worker was still using it")
		default:
		}
		close(finish)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		<-released
	})
}

func TestForkRollbackJoinsErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failed, stopping := errors.New("constructor"), errors.New("worker shutdown")
		m := ModuleOf(
			Make[Fiber]().FromResource(Fork(func(ctx context.Context) error {
				<-ctx.Done()
				return errors.Join(ctx.Err(), stopping)
			})),
			Make[int]().From(func(Fiber) (int, error) { return 0, failed }),
		)
		plan := mustPlan(t, m, Activation{}, KeyOf[int]())
		loc, err := NewInjector().Produce(bg, plan)
		var pe *ProvisioningError
		var re *ReleaseError
		if loc != nil || !errors.As(err, &pe) || !errors.Is(pe.Err, failed) || !errors.As(pe.Cleanup, &re) ||
			re.Key != KeyOf[Fiber]() || !errors.Is(re, stopping) {
			t.Fatalf("locator %v, error %v", loc, err)
		}
	})
}

func TestForkWorkerResult(t *testing.T) {
	failure := errors.New("worker failed")
	for _, tc := range []struct {
		name string
		run  func(context.Context) error
		want error
	}{
		{"success", func(context.Context) error { return nil }, nil},
		{"failure", func(context.Context) error { return failure }, failure},
		{"unrelated cancellation", func(context.Context) error { return context.Canceled }, context.Canceled},
		{"deadline", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, context.DeadlineExceeded},
		{"Goexit", func(context.Context) error { runtime.Goexit(); return nil }, ErrFiberGoexit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(bg, time.Minute)
				defer cancel()
				m := ModuleOf(Make[Fiber]().FromResource(Fork(tc.run)))
				err := NewInjector().Run(ctx, m, Activation{}, func(f Fiber) {
					results := make(chan error, 2)
					go func() { results <- f.Wait() }()
					go func() { results <- f.Wait() }()
					<-f.Done()
					for range 2 {
						if got := <-results; !errors.Is(got, tc.want) {
							t.Errorf("Wait = %v, want %v", got, tc.want)
						}
					}
				})
				if !errors.Is(err, tc.want) {
					t.Fatalf("Run = %v, want %v", err, tc.want)
				}
			})
		})
	}
}

func TestForkPanic(t *testing.T) {
	cause := errors.New("worker panicked")
	m := ModuleOf(Make[Fiber]().FromResource(Fork(func(context.Context) error { panic(cause) })))
	loc := mustProduce(t, NewInjector(), m, Activation{}, KeyOf[Fiber]())
	var p *PanicError
	if err := loc.Close(bg); !errors.As(err, &p) || p.Value != cause || len(p.Stack) == 0 {
		t.Fatalf("unobserved worker panic lost at release: %v", err)
	}
}

func TestForkCleanupInComposedProviders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		compose func(Functoid[Fiber]) Functoid[int]
	}{
		{"second constructor panics", func(f Functoid[Fiber]) Functoid[int] {
			return Map2(f, Fn0(func() int { panic("second") }), func(Fiber, int) int { return 1 })
		}},
		{"mapping calls Goexit", func(f Functoid[Fiber]) Functoid[int] {
			return Map(f, func(Fiber) int { runtime.Goexit(); return 1 })
		}},
		{"later release panics", func(f Functoid[Fiber]) Functoid[int] {
			second := Resource[int](func() (int, func()) { return 1, func() { panic("release") } })
			return Map2(f, second, func(Fiber, int) int { return 1 })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(bg)
				defer cancel()
				stopped := make(chan struct{})
				worker := Resource[Fiber](Fork(func(ctx context.Context) error {
					defer close(stopped)
					<-ctx.Done()
					return ctx.Err()
				}))
				m := ModuleOf(Make[int]().FromResource(tc.compose(worker)))
				done := make(chan struct{})
				go func() {
					defer close(done)
					err := NewInjector().Run(ctx, m, Activation{}, func(int) {})
					var p *PanicError
					if !errors.As(err, &p) {
						t.Errorf("lost panic: %v", err)
					}
				}()
				<-done
				select {
				case <-stopped:
				default:
					t.Error("the composed provider left the worker running")
				}
			})
		})
	}
}

func TestForkCompositeReportsBothFailures(t *testing.T) {
	workerErr := errors.New("worker shutdown")
	worker := Resource[Fiber](Fork(func(ctx context.Context) error {
		<-ctx.Done()
		return workerErr
	}))
	mapping := errors.New("mapper")
	m := ModuleOf(Make[int]().FromResource(Map(worker, func(Fiber) int { panic(mapping) })))
	err := NewInjector().Run(t.Context(), m, Activation{}, func(int) {})
	var p *PanicError
	if !errors.As(err, &p) || p.Value != mapping || !errors.Is(err, workerErr) {
		t.Fatalf("lost the mapping panic or the worker failure: %v", err)
	}
}

func TestForkRejectsInvalidAcquisition(t *testing.T) {
	if f, err := Fork(nil).Acquire(bg); err == nil || f != nil {
		t.Fatalf("nil worker: %v, %v", f, err)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if f, err := Fork(func(context.Context) error { return nil }).Acquire(ctx); !errors.Is(err, context.Canceled) || f != nil {
		t.Fatalf("cancelled acquisition: %v, %v", f, err)
	}
}
