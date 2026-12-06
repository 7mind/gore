package distage

import (
	"context"
	"fmt"
	"reflect"
)

// Factory produces a function of type F that creates a new value on every call: assisted
// injection.
//
// The parameters of F are supplied by whoever calls the factory. Every other parameter of the
// constructor is a dependency of the factory itself: it is declared to the planner and resolved
// once, when the factory is created. The values a factory creates belong to its caller; the
// locator neither shares nor releases them.
//
// F must be a function type returning (R) or (R, error); the constructor must return a value
// assignable to R, and may return an error only if F does. By default a parameter of F feeds the
// constructor parameter of the same type, which requires every such type to occur once on both
// sides. Otherwise give assistedAt: assistedAt[i] is the position of the constructor parameter that
// receives parameter i of F.
//
// The same thing can be written by hand without this function: a constructor that takes the
// dependencies and returns a closure.
func Factory[F any](constructor any, assistedAt ...int) Functoid[F] {
	p, err := factoryProvider(reflect.TypeFor[F](), constructor, assistedAt)
	if err != nil {
		return failed[F](err)
	}
	return Functoid[F]{p: p}
}

func factoryProvider(ft reflect.Type, constructor any, assistedAt []int) (*Provider, error) {
	if ft.Kind() != reflect.Func {
		return nil, fmt.Errorf("Factory: %s is not a function type", ft)
	}
	if ft.IsVariadic() {
		return nil, fmt.Errorf("Factory: variadic factory types are not supported: %s", ft)
	}
	sig, err := inspect(constructor, false, false)
	if err != nil {
		return nil, fmt.Errorf("Factory: %w", err)
	}
	ct := sig.typ
	factoryFallible := false
	switch {
	case ft.NumOut() == 1 && ft.Out(0) != errorType:
	case ft.NumOut() == 2 && ft.Out(1) == errorType:
		factoryFallible = true
	default:
		return nil, fmt.Errorf("Factory: %s must return (R) or (R, error)", ft)
	}
	if sig.fallible && !factoryFallible {
		return nil, fmt.Errorf("Factory: the constructor %s can fail, the factory type %s cannot report it", ct, ft)
	}
	if !sig.out.AssignableTo(ft.Out(0)) {
		return nil, fmt.Errorf("Factory: the constructor produces %s, which is not assignable to the result %s of %s", sig.out, ft.Out(0), ft)
	}

	// source[i]: the factory parameter that feeds constructor parameter i, or -1
	source := make([]int, ct.NumIn())
	for i := range source {
		source[i] = -1
	}
	if len(assistedAt) > 0 {
		if len(assistedAt) != ft.NumIn() {
			return nil, fmt.Errorf("Factory: %d positions given for the %d parameters of %s", len(assistedAt), ft.NumIn(), ft)
		}
		for j, i := range assistedAt {
			switch {
			case i < 0 || i >= ct.NumIn():
				return nil, fmt.Errorf("Factory: the constructor %s has no parameter %d", ct, i)
			case source[i] != -1:
				return nil, fmt.Errorf("Factory: parameter %d of the constructor is fed twice", i)
			case !ft.In(j).AssignableTo(ct.In(i)):
				return nil, fmt.Errorf("Factory: parameter %d of %s (%s) is not assignable to parameter %d of the constructor (%s)", j, ft, ft.In(j), i, ct.In(i))
			}
			source[i] = j
		}
	} else {
		byType := map[reflect.Type]int{}
		for j := 0; j < ft.NumIn(); j++ {
			if _, dup := byType[ft.In(j)]; dup {
				return nil, fmt.Errorf("Factory: %s takes %s more than once: give the positions explicitly", ft, ft.In(j))
			}
			byType[ft.In(j)] = j
		}
		fed := map[int]bool{}
		for i := 0; i < ct.NumIn(); i++ {
			j, ok := byType[ct.In(i)]
			if !ok {
				continue
			}
			if fed[j] {
				return nil, fmt.Errorf("Factory: the constructor %s takes %s more than once: give the positions explicitly", ct, ct.In(i))
			}
			fed[j] = true
			source[i] = j
		}
		for j := 0; j < ft.NumIn(); j++ {
			if !fed[j] {
				return nil, fmt.Errorf("Factory: the constructor %s has no parameter of type %s for parameter %d of %s", ct, ft.In(j), j, ft)
			}
		}
	}

	// the remaining constructor parameters are dependencies of the factory
	var graphTypes []reflect.Type
	graphIndex := make([]int, ct.NumIn())
	for i := 0; i < ct.NumIn(); i++ {
		if source[i] != -1 {
			continue
		}
		if ct.In(i) == contextType {
			return nil, fmt.Errorf("Factory: the constructor %s takes a context.Context that %s does not supply; a factory runs after provisioning", ct, ft)
		}
		graphIndex[i] = len(graphTypes)
		graphTypes = append(graphTypes, ct.In(i))
	}
	params, shapes, err := expandParams(graphTypes)
	if err != nil {
		return nil, fmt.Errorf("Factory: %w", err)
	}

	p := &Provider{params: params, shapes: shapes, out: ft}
	name, file, line := describe(sig.fn)
	p.name, p.file, p.line = "factory of "+name, file, line
	p.call = func(_ context.Context, graph []any) (any, Release, error) {
		fn := reflect.MakeFunc(ft, func(in []reflect.Value) []reflect.Value {
			args := make([]reflect.Value, ct.NumIn())
			for i := range args {
				switch {
				case source[i] != -1:
					args[i] = in[source[i]]
				case graph[graphIndex[i]] == nil:
					args[i] = reflect.Zero(ct.In(i))
				default:
					args[i] = reflect.ValueOf(graph[graphIndex[i]])
				}
			}
			out := sig.fn.Call(args)
			res := reflect.New(ft.Out(0)).Elem()
			res.Set(out[0])
			if !factoryFallible {
				return []reflect.Value{res}
			}
			failure := reflect.Zero(errorType)
			if sig.fallible {
				failure = out[1]
			}
			return []reflect.Value{res, failure}
		})
		return fn.Interface(), nil, nil
	}
	return p, nil
}
