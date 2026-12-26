package solver

import (
	"container/heap"
	"errors"
	"fmt"
	"iter"
	"strconv"
	"strings"
)

// DefaultBudget is the number of pairs of a key and a partial activation that [Compiled.Verify]
// examines before it gives up, unless the options say otherwise.
const DefaultBudget = 4_000_000

// VerifyOptions configures [Compiled.Verify].
type VerifyOptions struct {
	// Excluded lists forbidden conjunctions of axis points. A complete activation that has all the
	// points of one of them is not permitted and is not examined.
	Excluded [][]Point
	// Budget bounds the pairs of a key and a partial activation that are examined; 0 means
	// DefaultBudget.
	Budget int
	// OnFinding, if set, receives every finding as it is made, before duplicates are dropped.
	OnFinding func(Finding)
}

// Finding is a failure of planning together with the activations under which it occurs.
type Finding struct {
	Issue
	// Cube is a partial activation: under every permitted complete activation that agrees with it,
	// planning the roots fails with this issue. It has a choice only on the axes that matter.
	Cube Activation
	// Example is one such complete activation.
	Example Activation
	// Regions counts the partial activations under which the issue was found; Cube is the first.
	// They may overlap.
	Regions int
}

// Verdict is the outcome of [Compiled.Verify].
type Verdict struct {
	// Findings are the failures, one per distinct issue.
	Findings []Finding
	// Reached marks the keys that planning reaches under some permitted complete activation.
	Reached []bool
	// Used marks the bindings that planning selects under some permitted complete activation.
	Used []bool
	// Unused lists the bindings that are never selected although they could be: the key is
	// reached under some permitted complete activation, and some permitted complete activation
	// satisfies the tags of the binding. A binding whose tags the exclusions forbid altogether is
	// not listed. Weak elements are optional and never listed. Unused is nil when incomplete.
	Unused []int32
	// Incomplete is set when the budget was exhausted. The absence of findings then proves nothing.
	Incomplete bool
	// Examined counts the pairs of a key and a partial activation that were examined.
	Examined int
}

// OK reports whether verification finished and found no failure.
func (v *Verdict) OK() bool { return !v.Incomplete && len(v.Findings) == 0 }

// subsumes reports that every complete activation that agrees with specific also agrees with
// general.
func subsumes(general, specific Activation) bool {
	for axis, ch := range general {
		if ch != Unset && ch != specific[axis] {
			return false
		}
	}
	return true
}

// entry is one partial activation under which a key is reached.
type entry struct {
	cube     Activation
	examined bool
}

type verifier struct {
	c      *Compiled
	o      VerifyOptions
	budget int
	v      *Verdict
	// reach holds, per key, the partial activations under which the key is reached, as an
	// antichain: none of them subsumes another
	reach [][]entry
	// For the two ends of each weak edge: where a strong path selects a local binding.
	bound map[int32][]Activation
	// rank orders the keys so that, cycles apart, a key comes before what it may depend on
	rank   []int32
	succ   [][]int32
	queue  rankQueue
	queued []bool
	// seen maps the identity of an issue to its position in the findings
	seen    map[string]int
	stopped bool
}

type rankQueue struct {
	keys []int32
	rank []int32
}

func (q *rankQueue) Len() int           { return len(q.keys) }
func (q *rankQueue) Less(i, j int) bool { return q.rank[q.keys[i]] < q.rank[q.keys[j]] }
func (q *rankQueue) Swap(i, j int)      { q.keys[i], q.keys[j] = q.keys[j], q.keys[i] }
func (q *rankQueue) Push(x any)         { q.keys = append(q.keys, x.(int32)) }
func (q *rankQueue) Pop() any {
	last := len(q.keys) - 1
	k := q.keys[last]
	q.keys = q.keys[:last]
	return k
}

// Verify decides whether planning the roots succeeds under every permitted complete activation,
// without enumerating the activations.
//
// It computes, for every key, the partial activations under which planning reaches the key. A
// partial activation is refined only on the axes that the bindings of the key itself test, and one
// that a more general one covers is dropped. The selection of a key under a partial activation that
// needs no further refinement holds for all its completions, so the dependencies of the selected
// bindings are reached under it too. Cycles are searched for afterwards, among the keys that can
// depend on each other at all.
//
// Verify fails only for invalid options. A verdict with Incomplete set means that the budget was
// exhausted.
func (c *Compiled) Verify(o VerifyOptions) (*Verdict, error) {
	for i, conj := range o.Excluded {
		if len(conj) == 0 {
			return nil, fmt.Errorf("exclusion %d is empty: it would forbid every activation", i)
		}
		seen := map[int32]bool{}
		for _, t := range conj {
			switch {
			case t.Axis < 0 || int(t.Axis) >= len(c.p.Axes) || t.Choice < 0 || t.Choice >= c.p.Axes[t.Axis]:
				return nil, fmt.Errorf("exclusion %d has an invalid point %v", i, t)
			case seen[t.Axis]:
				return nil, fmt.Errorf("exclusion %d has two points on axis %d", i, t.Axis)
			}
			seen[t.Axis] = true
		}
	}
	if o.Budget < 0 {
		return nil, errors.New("the budget is negative")
	}
	n := c.p.Keys
	vf := &verifier{
		c: c, o: o, budget: o.Budget,
		v:      &Verdict{Reached: make([]bool, n), Used: make([]bool, len(c.p.Bindings))},
		reach:  make([][]entry, n),
		rank:   make([]int32, n),
		succ:   make([][]int32, n),
		queued: make([]bool, n),
		seen:   map[string]int{},
	}
	if vf.budget == 0 {
		vf.budget = DefaultBudget
	}
	vf.queue.rank = vf.rank
	if len(c.weak) != 0 {
		vf.bound = make(map[int32][]Activation)
		for _, e := range c.weak {
			b := c.p.Bindings[e]
			vf.bound[b.Key], vf.bound[b.Deps[0]] = nil, nil
		}
	}
	vf.order()

	empty := make(Activation, len(c.p.Axes))
	for i := range empty {
		empty[i] = Unset
	}
	for _, root := range c.p.Roots {
		vf.add(root, empty)
	}
	for vf.queue.Len() > 0 && !vf.stopped {
		key := heap.Pop(&vf.queue).(int32)
		vf.queued[key] = false
		var todo []Activation
		for i := range vf.reach[key] {
			if e := &vf.reach[key][i]; !e.examined {
				e.examined = true
				todo = append(todo, e.cube)
			}
		}
		for _, cube := range todo {
			vf.examine(key, cube)
		}
	}
	// Only now are all strong paths known, including ones from other roots.
	if !vf.stopped {
		vf.markWeakMembers()
	}
	if !vf.stopped {
		vf.cycles()
	}
	if !vf.stopped {
		for i, b := range c.p.Bindings {
			if !vf.v.Reached[b.Key] || vf.v.Used[i] {
				continue
			}
			if b.Kind == WeakElement {
				continue
			}
			// could the binding apply at all, as far as the exclusions go?
			cube := append(Activation(nil), empty...)
			for _, t := range b.Tags {
				cube[t.Axis] = t.Choice
			}
			if _, ok := vf.permitted(cube); ok {
				vf.v.Unused = append(vf.v.Unused, int32(i))
			}
		}
	}
	return vf.v, nil
}

// order computes the union of all possible dependency edges and ranks the keys in the reverse
// postorder of a depth-first walk from the roots.
func (vf *verifier) order() {
	p := &vf.c.p
	for k := 0; k < p.Keys; k++ {
		seen := map[int32]bool{}
		add := func(d int32) {
			if !seen[d] {
				seen[d] = true
				vf.succ[k] = append(vf.succ[k], d)
			}
		}
		for _, group := range [][]int32{vf.c.defs[k], vf.c.muts[k], vf.c.elems[k]} {
			for _, b := range group {
				for _, d := range p.Bindings[b].Deps {
					add(d)
				}
			}
		}
		if f := p.Fallback[k]; f != None {
			add(f)
		}
	}
	visited := make([]bool, p.Keys)
	var post []int32
	var walk func(k int32)
	walk = func(k int32) {
		if visited[k] {
			return
		}
		visited[k] = true
		for _, d := range vf.succ[k] {
			walk(d)
		}
		post = append(post, k)
	}
	for _, r := range p.Roots {
		walk(r)
	}
	for i, k := range post {
		vf.rank[k] = int32(len(post) - 1 - i)
	}
}

// add records that a key is reached under a partial activation.
func (vf *verifier) add(key int32, cube Activation) {
	entries := vf.reach[key]
	covering := false
	for _, e := range entries {
		if subsumes(e.cube, cube) {
			return // nothing new
		}
		covering = covering || subsumes(cube, e.cube)
	}
	if covering {
		// drop what the new one covers; nothing holds on to the entries between two calls
		kept := entries[:0]
		for _, e := range entries {
			if !subsumes(cube, e.cube) {
				kept = append(kept, e)
			}
		}
		clear(entries[len(kept):])
		entries = kept
	}
	vf.reach[key] = append(entries, entry{cube: cube})
	if !vf.queued[key] {
		vf.queued[key] = true
		heap.Push(&vf.queue, key)
	}
}

// covers reports that an exclusion forbids every completion of the cube.
func (vf *verifier) covers(cube Activation) bool {
	for _, conj := range vf.o.Excluded {
		if st, _ := Eval(conj, cube); st == Satisfied {
			return true
		}
	}
	return false
}

// permitted finds a complete activation inside the cube that no exclusion forbids.
func (vf *verifier) permitted(cube Activation) (Activation, bool) {
	for _, conj := range vf.o.Excluded {
		switch st, axis := Eval(conj, cube); st {
		case Satisfied:
			return nil, false
		case Undetermined:
			// The conjunction can still forbid completions of the cube. That several conjunctions
			// forbid all of them together is found only by deciding their axes.
			for ch := int32(0); ch < vf.c.p.Axes[axis]; ch++ {
				if full, ok := vf.permitted(cube.with(axis, ch)); ok {
					return full, true
				}
			}
			return nil, false
		}
	}
	// every conjunction is contradicted: all completions are permitted
	full := make(Activation, len(cube))
	for i, ch := range cube {
		if ch == Unset {
			ch = 0
		}
		full[i] = ch
	}
	return full, true
}

// spend takes one unit of the budget; it reports false when there is none left.
func (vf *verifier) spend() bool {
	if vf.stopped {
		return false
	}
	if vf.v.Examined >= vf.budget {
		vf.stopped, vf.v.Incomplete = true, true
		return false
	}
	vf.v.Examined++
	return true
}

func (vf *verifier) report(f Finding) {
	if vf.o.OnFinding != nil {
		vf.o.OnFinding(f)
	}
	var id strings.Builder
	id.WriteString(strconv.Itoa(int(f.Kind)))
	id.WriteByte('/')
	id.WriteString(strconv.Itoa(int(f.Key)))
	for _, b := range f.Bindings {
		id.WriteString("/b" + strconv.Itoa(int(b)))
	}
	for _, k := range f.Cycle {
		id.WriteString("/c" + strconv.Itoa(int(k)))
	}
	at, ok := vf.seen[id.String()]
	if !ok {
		at = len(vf.v.Findings)
		vf.seen[id.String()] = at
		vf.v.Findings = append(vf.v.Findings, f)
	}
	vf.v.Findings[at].Regions++
}

// examine resolves a key that is reached under the cube.
func (vf *verifier) examine(key int32, cube Activation) {
	if vf.covers(cube) || !vf.spend() {
		return
	}
	r := vf.c.resolve(key, cube, true)
	if r.split != None {
		for ch := int32(0); ch < vf.c.p.Axes[r.split]; ch++ {
			vf.examine(key, cube.with(r.split, ch))
		}
		return
	}
	// The cube may be forbidden as a whole although no single exclusion covers it. Then nothing
	// is known here: neither a failure nor that the dependencies are reached.
	example, ok := vf.permitted(cube)
	if !ok {
		return
	}
	vf.v.Reached[key] = true
	if r.status == Failed {
		for _, is := range r.issues {
			vf.report(Finding{Issue: is, Cube: cube, Example: example})
		}
		return
	}
	if r.def != None {
		vf.v.Used[r.def] = true
	}
	for _, m := range r.mutators {
		vf.v.Used[m] = true
	}
	for _, e := range r.members {
		vf.v.Used[e] = true
	}
	if _, target := vf.bound[key]; target && r.status == Bound {
		vf.bound[key] = append(vf.bound[key], cube)
	}
	// the dependencies are reached wherever this selection holds
	vf.c.dependencies(key, &r, func(dep int32) { vf.add(dep, cube) })
}

func (vf *verifier) markWeakMembers() {
elements:
	for _, e := range vf.c.weak {
		b := vf.c.p.Bindings[e]
		for _, cube := range vf.bound[b.Key] {
			if vf.stopped {
				return
			}
			if st, _ := Eval(b.Tags, cube); st != Satisfied {
				continue
			}
			for range vf.weakRegions(b.Deps[0], cube) {
				vf.v.Used[e] = true
				continue elements
			}
		}
	}
}

// Intersect a path to the set (including the element's tags) with each independent
// path that binds the target. Usage needs one witness; cycles need every intersection.
func (vf *verifier) weakRegions(target int32, cube Activation) iter.Seq[Activation] {
	return func(yield func(Activation) bool) {
	regions:
		for _, bound := range vf.bound[target] {
			if !vf.spend() {
				return
			}
			joint := append(Activation(nil), cube...)
			for axis, ch := range bound {
				if ch == Unset {
					continue
				}
				if joint[axis] != Unset && joint[axis] != ch {
					continue regions
				}
				joint[axis] = ch
			}
			if _, ok := vf.permitted(joint); ok && !yield(joint) {
				return
			}
		}
	}
}

// ---- cycles ----

// components returns the strongly connected components of the union of all possible dependency
// edges among the reached keys, as a component number per key, and whether a component can hold a
// cycle at all.
func (vf *verifier) components() (comp []int32, cyclic []bool) {
	n := vf.c.p.Keys
	comp = make([]int32, n)
	index := make([]int32, n)
	low := make([]int32, n)
	onStack := make([]bool, n)
	for i := range comp {
		comp[i], index[i] = None, None
	}
	var stack []int32
	next := int32(0)
	var connect func(k int32)
	connect = func(k int32) {
		index[k], low[k] = next, next
		next++
		stack = append(stack, k)
		onStack[k] = true
		selfLoop := false
		for _, d := range vf.succ[k] {
			if len(vf.reach[d]) == 0 {
				continue
			}
			switch {
			case d == k:
				selfLoop = true
			case index[d] == None:
				connect(d)
				low[k] = min(low[k], low[d])
			case onStack[d]:
				low[k] = min(low[k], index[d])
			}
		}
		if low[k] != index[k] {
			return
		}
		id := int32(len(cyclic))
		size := 0
		for {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[top] = false
			comp[top] = id
			size++
			if top == k {
				break
			}
		}
		cyclic = append(cyclic, size > 1 || selfLoop)
	}
	for k := int32(0); int(k) < n; k++ {
		if len(vf.reach[k]) > 0 && index[k] == None {
			connect(k)
		}
	}
	return comp, cyclic
}

// cycles searches the components that can hold a cycle for one that some permitted complete
// activation realises.
//
// It walks depth-first from every key of such a component under every partial activation that
// reaches the key, refining the activation as examine does. A key that is met again on the current
// path closes a cycle under the activation at hand. A key whose walk under a partial activation is
// finished is not walked again under anything that this one subsumes: as in a depth-first search of
// a single graph, every cycle through it was met while it was on the path.
func (vf *verifier) cycles() {
	comp, cyclic := vf.components()
	n := vf.c.p.Keys
	done := make([][]Activation, n)
	onPath := make([]bool, n)
	var path []int32

	var walk func(key int32, cube Activation)
	walk = func(key int32, cube Activation) {
		for _, c := range done[key] {
			if subsumes(c, cube) {
				return
			}
		}
		if onPath[key] {
			if example, ok := vf.permitted(cube); ok {
				for i, k := range path {
					if k == key {
						vf.report(Finding{Issue: cycleIssue(path[i:]), Cube: cube, Example: example})
						break
					}
				}
			}
			return
		}
		if vf.covers(cube) || !vf.spend() {
			return
		}
		r := vf.c.resolve(key, cube, true)
		if r.split != None {
			for ch := int32(0); ch < vf.c.p.Axes[r.split]; ch++ {
				walk(key, cube.with(r.split, ch))
			}
			return
		}
		onPath[key] = true
		path = append(path, key)
		vf.c.dependencies(key, &r, func(dep int32) {
			if comp[dep] == comp[key] {
				walk(dep, cube)
			}
		})
		for _, e := range r.weak {
			target := vf.c.p.Bindings[e].Deps[0]
			if comp[target] == comp[key] {
				for joint := range vf.weakRegions(target, cube) {
					walk(target, joint)
				}
			}
		}
		path = path[:len(path)-1]
		onPath[key] = false
		if !vf.stopped {
			done[key] = append(done[key], cube)
		}
	}

	for k := int32(0); int(k) < n && !vf.stopped; k++ {
		if comp[k] == None || !cyclic[comp[k]] {
			continue
		}
		for _, e := range vf.reach[k] {
			walk(k, e.cube)
		}
	}
}

// cycleIssue describes a cycle with its smallest key first, so that one cycle found from
// different keys is one issue.
func cycleIssue(keys []int32) Issue {
	start := 0
	for i, k := range keys {
		if k < keys[start] {
			start = i
		}
	}
	rotated := make([]int32, 0, len(keys))
	rotated = append(rotated, keys[start:]...)
	rotated = append(rotated, keys[:start]...)
	return Issue{Kind: Cycle, Key: rotated[0], Axis: None, Cycle: rotated}
}
