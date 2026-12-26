package distage

import (
	"context"
	"reflect"
)

// Release frees what a provider acquired. It is called once, with a context that is not the
// (possibly cancelled) context of the provisioning call.
type Release func(ctx context.Context) error

// Lifecycle describes how to acquire a value and how to release it. Bind it with FromResource,
// directly or as the result of a constructor whose parameters are injected.
//
// A constructor does not have to mention this type to be a resource: FromResource also accepts
// functions that return a cleanup function next to the value, see [Resource]. Use [Fork] to
// manage a background goroutine as a resource.
type Lifecycle[T any] struct {
	Acquire func(ctx context.Context) (T, error)
	// Release may be nil when there is nothing to release.
	Release func(ctx context.Context, value T) error
}

// erasedLifecycle lets reflective code use a Lifecycle[T] without knowing T.
type erasedLifecycle interface {
	valueType() reflect.Type
	acquire(ctx context.Context) (any, Release, error)
}

func (l Lifecycle[T]) valueType() reflect.Type { return reflect.TypeFor[T]() }

func (l Lifecycle[T]) acquire(ctx context.Context) (any, Release, error) {
	if l.Acquire == nil {
		return nil, nil, errNilAcquire
	}
	v, err := l.Acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	if l.Release == nil {
		return v, nil, nil
	}
	return v, func(ctx context.Context) error { return l.Release(ctx, v) }, nil
}

var erasedLifecycleType = reflect.TypeFor[erasedLifecycle]()
