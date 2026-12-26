package distage

import (
	"context"
	"errors"
	"runtime/debug"
)

// Fiber is the handle of one goroutine started by [Fork]. Its methods are safe to call
// concurrently, including while its owner is releasing it.
type Fiber interface {
	// Cancel asks the worker to stop. It does not wait and may be called repeatedly.
	Cancel()
	// Done is closed when the worker finishes, including its deferred calls.
	Done() <-chan struct{}
	// Wait blocks until Done is closed. Every caller receives the same result.
	Wait() error
}

// ErrFiberGoexit means a worker ended its goroutine with runtime.Goexit instead of returning.
var ErrFiberGoexit = errors.New("distage: worker called runtime.Goexit")

type fiber struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error // readable after done is closed
}

func (f *fiber) Cancel()               { f.cancel() }
func (f *fiber) Done() <-chan struct{} { return f.done }
func (f *fiber) Wait() error {
	<-f.done
	return f.err
}

// Fork starts run in a new goroutine on each acquisition, with a child of the acquisition
// context. Acquisition does not wait for readiness. To observe an early failure, use
// [Fiber.Done] and [Fiber.Wait]; a worker's exit does not stop the application.
//
// Release cancels the worker and waits for it before its dependencies can be released. The
// worker must cooperate with cancellation: even an expired cleanup context cannot cut the
// wait short. Wait and release both report the worker's error, a [PanicError] on panic or
// [ErrFiberGoexit]. Returning context.Canceled itself when cancelled is a clean shutdown.
func Fork(run func(context.Context) error) Lifecycle[Fiber] {
	return Lifecycle[Fiber]{
		Acquire: func(ctx context.Context) (Fiber, error) {
			if run == nil {
				return nil, errors.New("distage: Fork: nil worker")
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			child, cancel := context.WithCancel(ctx)
			f := &fiber{cancel: cancel, done: make(chan struct{})}
			go f.execute(child, run)
			return f, nil
		},
		Release: func(_ context.Context, f Fiber) error {
			f.Cancel()
			return f.Wait()
		},
	}
}

func (f *fiber) execute(ctx context.Context, run func(context.Context) error) {
	defer close(f.done)
	defer f.cancel()
	defer func() {
		if r := recover(); r != nil {
			f.err = &PanicError{Value: r, Stack: debug.Stack()}
		}
	}()
	// Goexit runs the defers but never completes the assignment from run.
	f.err = ErrFiberGoexit
	f.err = run(ctx)
	if f.err == context.Canceled && ctx.Err() == context.Canceled {
		f.err = nil
	}
}
