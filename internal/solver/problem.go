// Package solver holds the activation semantics of distage on an abstract problem: keys and axes
// are small integers, a binding is a kind, a set of axis points and a list of dependencies.
//
// Nothing here knows about Go types, constructors or modules. The public package translates a
// module into a [Problem]; the conformance corpus is replayed against this package directly.
//
// The rules are documented in docs/activation-semantics.md.
package solver

import (
	"errors"
	"fmt"
)

// Unset marks an axis without a choice in an [Activation].
const Unset int32 = -1

// None marks the absence of a key or of a binding.
const None int32 = -1

// Point is one choice on one axis.
type Point struct{ Axis, Choice int32 }

// Activation assigns a choice or [Unset] to every axis of a problem.
type Activation []int32

// Complete reports whether every axis has a choice.
func (a Activation) Complete() bool {
	for _, c := range a {
		if c == Unset {
			return false
		}
	}
	return true
}

func (a Activation) with(axis, choice int32) Activation {
	out := make(Activation, len(a))
	copy(out, a)
	out[axis] = choice
	return out
}

// Kind tells what a binding does to its key.
type Kind uint8

const (
	// Define provides the value of the key.
	Define Kind = iota
	// Mutate transforms the value that a Define binding of the same key provided.
	Mutate
	// Element adds one element to a set key.
	Element
	// WeakElement contributes its sole dependency only where it is independently bound.
	WeakElement
)

// Binding is one alternative for a key.
type Binding struct {
	Key  int32
	Kind Kind
	// Tags is a conjunction of axis points, at most one per axis.
	Tags []Point
	// Deps lists the keys the binding needs. A mutator does not list its own key.
	Deps []int32
}

// Problem is a module seen by the solver. Per-key slices have length Keys.
type Problem struct {
	// Axes holds the number of choices of every axis.
	Axes []int32
	Keys int
	// Bindings are in declaration order; mutators and set elements are applied in this order.
	Bindings []Binding
	// IsSet marks set keys: such a key is always bound, to the elements that are active.
	IsSet []bool
	// Provided marks keys that the outside supplies when no binding does.
	Provided []bool
	// Fallback names, for a key without a selectable binding, the key that stands in for it, or
	// None. It is how a nested scope uses its parent.
	Fallback []int32
	Roots    []int32
}

// Compiled is a validated problem with its bindings indexed by key. It is immutable.
type Compiled struct {
	p     Problem
	defs  [][]int32
	muts  [][]int32
	elems [][]int32
	weak  []int32 // indices of weak element bindings
}

// Problem returns the problem the receiver was compiled from. It must not be modified.
func (c *Compiled) Problem() *Problem { return &c.p }

// Compile validates a problem and indexes it.
func Compile(p *Problem) (*Compiled, error) {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if len(p.IsSet) != p.Keys || len(p.Provided) != p.Keys || len(p.Fallback) != p.Keys {
		bad("per-key slices must have length %d: IsSet %d, Provided %d, Fallback %d", p.Keys, len(p.IsSet), len(p.Provided), len(p.Fallback))
		return nil, errors.Join(errs...)
	}
	key := func(k int32) bool { return k >= 0 && int(k) < p.Keys }
	for a, n := range p.Axes {
		if n < 1 {
			bad("axis %d has no choices", a)
		}
	}
	for k, f := range p.Fallback {
		if f != None && (!key(f) || int(f) == k) {
			bad("key %d has an invalid fallback %d", k, f)
		}
	}
	for _, r := range p.Roots {
		if !key(r) {
			bad("root %d is not a key", r)
		}
	}
	c := &Compiled{p: *p, defs: make([][]int32, p.Keys), muts: make([][]int32, p.Keys), elems: make([][]int32, p.Keys)}
	for i, b := range p.Bindings {
		if !key(b.Key) {
			bad("binding %d has an invalid key %d", i, b.Key)
			continue
		}
		seen := map[int32]bool{}
		for _, t := range b.Tags {
			switch {
			case t.Axis < 0 || int(t.Axis) >= len(p.Axes) || t.Choice < 0 || t.Choice >= p.Axes[t.Axis]:
				bad("binding %d has an invalid tag %v", i, t)
			case seen[t.Axis]:
				bad("binding %d has two tags on axis %d", i, t.Axis)
			}
			seen[t.Axis] = true
		}
		for _, d := range b.Deps {
			if !key(d) {
				bad("binding %d depends on an invalid key %d", i, d)
			}
		}
		switch b.Kind {
		case Define:
			if p.IsSet[b.Key] {
				bad("binding %d defines the set key %d", i, b.Key)
			}
			c.defs[b.Key] = append(c.defs[b.Key], int32(i))
		case Mutate:
			if p.IsSet[b.Key] {
				bad("binding %d mutates the set key %d", i, b.Key)
			}
			c.muts[b.Key] = append(c.muts[b.Key], int32(i))
		case Element, WeakElement:
			if b.Kind == WeakElement {
				c.weak = append(c.weak, int32(i))
				if len(b.Deps) != 1 {
					bad("weak element %d must refer to exactly one key", i)
				}
			}
			if !p.IsSet[b.Key] {
				bad("binding %d is an element of key %d, which is not a set", i, b.Key)
			}
			c.elems[b.Key] = append(c.elems[b.Key], int32(i))
		default:
			bad("binding %d has an unknown kind %d", i, b.Kind)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

// State of a conjunction of points under an activation.
type State uint8

const (
	// Satisfied: every point is chosen.
	Satisfied State = iota
	// Contradicted: the axis of some point has another choice.
	Contradicted
	// Undetermined: nothing contradicts, but the axis of some point is unset.
	Undetermined
)

// Eval returns the state of tags under act and, when undetermined, the first unset axis.
func Eval(tags []Point, act Activation) (State, int32) {
	st, unset := Satisfied, None
	for _, t := range tags {
		switch act[t.Axis] {
		case t.Choice:
		case Unset:
			if st == Satisfied {
				st, unset = Undetermined, t.Axis
			}
		default:
			return Contradicted, None
		}
	}
	return st, unset
}

// strictSubset reports a ⊊ b for tag sets with at most one point per axis.
func strictSubset(a, b []Point) bool {
	if len(a) >= len(b) {
		return false
	}
	for _, x := range a {
		found := false
		for _, y := range b {
			if x == y {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (c *Compiled) checkActivation(act Activation) error {
	if len(act) != len(c.p.Axes) {
		return fmt.Errorf("activation has %d axes, the problem has %d", len(act), len(c.p.Axes))
	}
	for a, ch := range act {
		if ch != Unset && (ch < 0 || ch >= c.p.Axes[a]) {
			return fmt.Errorf("activation sets axis %d to an invalid choice %d", a, ch)
		}
	}
	return nil
}
