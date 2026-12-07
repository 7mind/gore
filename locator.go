package distage

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// ErrClosed is returned when a component is asked from a locator that was closed.
var ErrClosed = errors.New("distage: the locator is closed")

// ErrNoInstance is returned when a locator has no component for a key. A locator holds what its
// plan needed for its roots; a binding that no root reached made no component.
var ErrNoInstance = errors.New("distage: no component for the key")

// acquired is something to release when the locator is closed.
type acquired struct {
	key     Key
	release Release
}

// Locator holds the components that one execution of a plan made, and what must be released when
// they are no longer needed.
//
// A locator does not change after [Injector.Produce] returned it: its components may be read from
// several goroutines at once. Close it when the components are no longer used.
type Locator struct {
	parent    *Locator
	plan      *Plan
	instances map[Key]any
	// keys lists what was made here, in the order of construction
	keys []Key
	// releases is in the order of acquisition
	releases []acquired
	// timeout bounds the cleanup of what the subcontexts of the locator run
	timeout time.Duration
	closed  atomic.Bool
	closing sync.Mutex
}

// find looks a component up here and then in the parents, whether or not they are closed.
func (l *Locator) find(key Key) (any, bool) {
	for ; l != nil; l = l.parent {
		if v, ok := l.instances[key]; ok {
			return v, true
		}
	}
	return nil, false
}

func (l *Locator) has(key Key) bool {
	_, ok := l.find(key)
	return ok
}

// Lookup returns the component of a key: one that this locator made or one of its parents. The
// boolean is false when there is none or the locator is closed.
func (l *Locator) Lookup(key Key) (any, bool) {
	if l == nil || l.closed.Load() {
		return nil, false
	}
	return l.find(key)
}

func (l *Locator) get(key Key) (any, error) {
	switch {
	case l == nil:
		return nil, errors.New("distage: the locator is nil")
	case l.closed.Load():
		return nil, ErrClosed
	}
	v, ok := l.find(key)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoInstance, key)
	}
	return v, nil
}

func getAs[T any](l *Locator, key Key) (T, error) {
	var zero T
	v, err := l.get(key)
	if err != nil || v == nil { // a nil interface value is the zero T
		return zero, err
	}
	t, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("distage: internal error: the component of %s has type %T", key, v)
	}
	return t, nil
}

// Get returns the component of type T. It fails with [ErrNoInstance] when the plan of the locator
// made none, and with [ErrClosed] after the locator was closed.
func Get[T any](l *Locator) (T, error) { return getAs[T](l, KeyOf[T]()) }

// GetNamed returns the named component of type T; see [Get].
func GetNamed[T any](l *Locator, name string) (T, error) { return getAs[T](l, NamedKey[T](name)) }

// Keys returns the keys of the components this locator made, in the order of their construction.
// What it takes from its parent is not listed.
func (l *Locator) Keys() []Key {
	if l == nil {
		return nil
	}
	return append([]Key(nil), l.keys...)
}

// Plan returns the plan the locator was produced from.
func (l *Locator) Plan() *Plan {
	if l == nil {
		return nil
	}
	return l.plan
}

// Parent returns the locator this one inherits from, or nil.
func (l *Locator) Parent() *Locator {
	if l == nil {
		return nil
	}
	return l.parent
}

// Close releases everything the locator acquired, in the reverse order of acquisition. Every
// release function is called, whatever the others return; their errors come back joined, each as
// a [ReleaseError]. A release function that panics is treated as one that failed.
//
// The context is passed to the release functions as it is: give Close a context that is not
// cancelled, also when the application's context is. Closing again does nothing and returns nil.
// Locators produced with this one as their parent must be closed first.
func (l *Locator) Close(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.closing.Lock()
	defer l.closing.Unlock()
	if l.closed.Swap(true) {
		return nil
	}
	var errs []error
	for i := len(l.releases) - 1; i >= 0; i-- {
		a := l.releases[i]
		if err := callRelease(ctx, a.release); err != nil {
			errs = append(errs, &ReleaseError{Key: a.key, Err: err})
		}
	}
	l.releases = nil
	return errors.Join(errs...)
}

func callRelease(ctx context.Context, release Release) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Value: r, Stack: debug.Stack()}
		}
	}()
	return release(ctx)
}

// ReleaseError reports that releasing what the component of a key had acquired failed.
type ReleaseError struct {
	Key Key
	Err error
}

func (e *ReleaseError) Error() string { return fmt.Sprintf("release of %s: %v", e.Key, e.Err) }
func (e *ReleaseError) Unwrap() error { return e.Err }

// PanicError is the error that a panic of a constructor or of a release function is turned into.
type PanicError struct {
	// Value is what was passed to panic.
	Value any
	// Stack is the stack of the goroutine at the time of the panic.
	Stack []byte
}

func (e *PanicError) Error() string { return fmt.Sprintf("panic: %v", e.Value) }

// ProvisioningError reports that a plan could not be executed. Everything that had been acquired
// before the failure has been released by the time the error is returned.
type ProvisioningError struct {
	// Key is the key of the component that could not be made.
	Key Key
	// Binding is the binding whose provider failed: the definition, a modification or an element.
	// It is the zero Binding when provisioning stopped between two steps, because the context was
	// done.
	Binding Binding
	// Err is the error of the provider, a [PanicError] if it panicked, or the error of the context.
	Err error
	// Cleanup joins the errors of releasing what had been acquired; nil if all went well.
	Cleanup error
}

func (e *ProvisioningError) Error() string {
	msg := fmt.Sprintf("cannot make %s: %v", e.Key, e.Err)
	if e.Binding.Provider != nil {
		msg = fmt.Sprintf("cannot make %s with %s (%s): %v", e.Key, e.Binding.Provider.Name(), e.Binding.Origin, e.Err)
	}
	if e.Cleanup != nil {
		msg += fmt.Sprintf("; releasing what had been acquired also failed: %v", e.Cleanup)
	}
	return msg
}

// Unwrap returns the error of the provider and, if there are any, the errors of the cleanup.
func (e *ProvisioningError) Unwrap() []error {
	if e.Cleanup == nil {
		return []error{e.Err}
	}
	return []error{e.Err, e.Cleanup}
}
