// Package conformance compares this implementation with the Scala distage it is a port of.
//
// A [Model] is a small synthetic module. The Scala driver in oracle/oracle.scala plans a model under
// given activations with the released upstream artifact; the answers are recorded once into the
// corpus under testdata and replayed by ordinary tests, which need neither a JVM nor the network.
// See docs/activation-semantics.md for what the comparison covers.
package conformance

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"

	"github.com/7mind/gore/internal/solver"
)

// Point is one choice on one axis, by name.
type Point struct{ Axis, Value string }

func (p Point) String() string { return p.Axis + ":" + p.Value }

// Kind of a model binding.
type Kind int

const (
	Plain Kind = iota
	Mutator
	SetElement
)

// Bind is one binding of a model.
type Bind struct {
	ID   string
	Kind Kind
	Key  string // target key; for a set element, the key of the set
	Tags []Point
	Deps []string
}

// Model is a synthetic module with named keys, axes and bindings.
type Model struct {
	ID string
	// Axes maps an axis to its choices. The Scala verifier infers this from the tags, so a
	// generated model declares exactly the choices its bindings mention.
	Axes  map[string][]string
	Sets  []string
	Binds []Bind
	Roots []string
}

// Activation is a partial assignment of axes, by name.
type Activation map[string]string

func (a Activation) String() string {
	if len(a) == 0 {
		return "-"
	}
	ps := make([]string, 0, len(a))
	for ax, v := range a {
		ps = append(ps, ax+":"+v)
	}
	sort.Strings(ps)
	return strings.Join(ps, ",")
}

// With returns a copy of the activation with one more choice.
func (a Activation) With(axis, value string) Activation {
	out := make(Activation, len(a)+1)
	for k, v := range a {
		out[k] = v
	}
	out[axis] = value
	return out
}

// AxisNames returns the axes of the model in a fixed order.
func (m *Model) AxisNames() []string {
	out := make([]string, 0, len(m.Axes))
	for a := range m.Axes {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// Activations enumerates the assignments of the model's axes. With partial set, an axis may also
// be left without a choice.
func (m *Model) Activations(partial bool) []Activation {
	acts := []Activation{{}}
	for _, ax := range m.AxisNames() {
		var next []Activation
		for _, a := range acts {
			if partial {
				next = append(next, a)
			}
			for _, v := range m.Axes[ax] {
				next = append(next, a.With(ax, v))
			}
		}
		acts = next
	}
	return acts
}

// Translation maps the names of a model to the integers of a solver problem.
type Translation struct {
	Problem  *solver.Problem
	Compiled *solver.Compiled
	Keys     []string // key index -> name
	KeyIndex map[string]int32
	Axes     []string // axis index -> name
	axisIdx  map[string]int32
	choices  []map[string]int32
}

// Translate builds the solver problem of a model. Keys that the model only mentions as
// dependencies or roots exist in the problem without bindings.
func (m *Model) Translate() (*Translation, error) {
	t := &Translation{KeyIndex: map[string]int32{}, axisIdx: map[string]int32{}}
	key := func(name string) int32 {
		if i, ok := t.KeyIndex[name]; ok {
			return i
		}
		i := int32(len(t.Keys))
		t.KeyIndex[name] = i
		t.Keys = append(t.Keys, name)
		return i
	}
	p := &solver.Problem{}
	for _, ax := range m.AxisNames() {
		t.axisIdx[ax] = int32(len(t.Axes))
		t.Axes = append(t.Axes, ax)
		idx := map[string]int32{}
		for i, v := range m.Axes[ax] {
			idx[v] = int32(i)
		}
		t.choices = append(t.choices, idx)
		p.Axes = append(p.Axes, int32(len(m.Axes[ax])))
	}
	isSet := map[int32]bool{}
	for _, s := range m.Sets {
		isSet[key(s)] = true
	}
	for _, b := range m.Binds {
		sb := solver.Binding{Key: key(b.Key)}
		switch b.Kind {
		case Plain:
			sb.Kind = solver.Define
		case Mutator:
			sb.Kind = solver.Mutate
		case SetElement:
			sb.Kind = solver.Element
		}
		for _, tag := range b.Tags {
			ax, ok := t.axisIdx[tag.Axis]
			if !ok {
				return nil, fmt.Errorf("binding %s: unknown axis %s", b.ID, tag.Axis)
			}
			ch, ok := t.choices[ax][tag.Value]
			if !ok {
				return nil, fmt.Errorf("binding %s: unknown choice %s", b.ID, tag)
			}
			sb.Tags = append(sb.Tags, solver.Point{Axis: ax, Choice: ch})
		}
		for _, d := range b.Deps {
			sb.Deps = append(sb.Deps, key(d))
		}
		p.Bindings = append(p.Bindings, sb)
	}
	for _, r := range m.Roots {
		p.Roots = append(p.Roots, key(r))
	}
	p.Keys = len(t.Keys)
	p.IsSet = make([]bool, p.Keys)
	p.Provided = make([]bool, p.Keys)
	p.Fallback = make([]int32, p.Keys)
	for i := range p.Fallback {
		p.Fallback[i] = solver.None
		p.IsSet[i] = isSet[int32(i)]
	}
	c, err := solver.Compile(p)
	if err != nil {
		return nil, err
	}
	t.Problem, t.Compiled = p, c
	return t, nil
}

// Activation converts a named activation to the solver's form.
func (t *Translation) Activation(a Activation) (solver.Activation, error) {
	out := make(solver.Activation, len(t.Axes))
	for i := range out {
		out[i] = solver.Unset
	}
	for ax, v := range a {
		i, ok := t.axisIdx[ax]
		if !ok {
			// an axis that no binding mentions cannot influence the plan
			continue
		}
		ch, ok := t.choices[i][v]
		if !ok {
			return nil, fmt.Errorf("unknown choice %s:%s", ax, v)
		}
		out[i] = ch
	}
	return out, nil
}

// GenOptions shapes random models.
type GenOptions struct {
	Sets     bool
	Mutators bool
	// MaxKeys and MaxAxes bound the size; zero means 6 and 3.
	MaxKeys, MaxAxes int
}

// Generate builds a random acyclic model.
//
// Two shapes that upstream accepts are left out on purpose, because this port defines them
// differently (docs/activation-semantics.md): set elements that share one implementation, and
// mutators of a key that may have no definition. Every mutated key has an untagged definition.
func Generate(r *rand.Rand, id string, o GenOptions) *Model {
	if o.MaxKeys == 0 {
		o.MaxKeys = 6
	}
	if o.MaxAxes == 0 {
		o.MaxAxes = 3
	}
	nAxes := 1 + r.Intn(o.MaxAxes)
	pool := map[string][]string{}
	var axisNames []string
	for i := 0; i < nAxes; i++ {
		name := fmt.Sprintf("x%d", i)
		axisNames = append(axisNames, name)
		for j := 0; j < 2+r.Intn(2); j++ {
			pool[name] = append(pool[name], fmt.Sprintf("v%d", j))
		}
	}
	randTags := func(p float64) []Point {
		var ts []Point
		for _, ax := range axisNames {
			if r.Float64() < p {
				ts = append(ts, Point{ax, pool[ax][r.Intn(len(pool[ax]))]})
			}
		}
		return ts
	}
	nKeys := 2 + r.Intn(o.MaxKeys-1)
	m := &Model{ID: id, Axes: map[string][]string{}}
	seq := 0
	nextID := func(prefix string) string { seq++; return fmt.Sprintf("%s%d", prefix, seq) }
	isSet := map[int]bool{}
	name := func(i int) string {
		if isSet[i] {
			return fmt.Sprintf("s%d", i)
		}
		return fmt.Sprintf("k%d", i)
	}
	for i := 0; i < nKeys; i++ {
		isSet[i] = o.Sets && r.Float64() < 0.25
	}
	randDeps := func(i int) []string {
		var ds []string
		for j := i + 1; j < nKeys; j++ {
			if r.Float64() < 0.35 {
				ds = append(ds, name(j))
			}
		}
		return ds
	}
	for i := 0; i < nKeys; i++ {
		switch {
		case isSet[i]:
			m.Sets = append(m.Sets, name(i))
			for e := 0; e < r.Intn(4); e++ {
				m.Binds = append(m.Binds, Bind{ID: nextID("e"), Kind: SetElement, Key: name(i), Tags: randTags(0.35), Deps: randDeps(i)})
			}
		case o.Mutators && r.Float64() < 0.25:
			m.Binds = append(m.Binds, Bind{ID: nextID("b"), Kind: Plain, Key: name(i), Deps: randDeps(i)})
			for q := 0; q < r.Intn(3); q++ { // tagged alternatives beside the default
				m.Binds = append(m.Binds, Bind{ID: nextID("b"), Kind: Plain, Key: name(i), Tags: randTags(0.45), Deps: randDeps(i)})
			}
			for q := 0; q < 1+r.Intn(2); q++ {
				m.Binds = append(m.Binds, Bind{ID: nextID("m"), Kind: Mutator, Key: name(i), Tags: randTags(0.3), Deps: randDeps(i)})
			}
		default:
			for q := 0; q < r.Intn(5); q++ {
				m.Binds = append(m.Binds, Bind{ID: nextID("b"), Kind: Plain, Key: name(i), Tags: randTags(0.45), Deps: randDeps(i)})
			}
		}
	}
	m.Roots = []string{name(0)}
	if nKeys > 2 && r.Float64() < 0.3 {
		m.Roots = append(m.Roots, name(1))
	}
	for _, b := range m.Binds {
		for _, t := range b.Tags {
			if !contains(m.Axes[t.Axis], t.Value) {
				m.Axes[t.Axis] = append(m.Axes[t.Axis], t.Value)
			}
		}
	}
	for ax := range m.Axes {
		sort.Strings(m.Axes[ax])
	}
	return m
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}
