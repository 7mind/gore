package solver

import "slices"

// Status of a key in a [Solution].
type Status uint8

const (
	// Unreached: no selected binding leads to the key from the roots.
	Unreached Status = iota
	// Bound: a definition was selected, or the key is a set.
	Bound
	// Imported: nothing binds the key here and the outside provides it.
	Imported
	// Delegated: nothing binds the key here and its fallback key stands in.
	Delegated
	// Failed: an issue was recorded for the key; its dependencies were not followed.
	Failed
)

// IssueKind classifies a planning failure.
type IssueKind uint8

const (
	// Missing: a reached key has no selectable binding, is not provided and has no fallback.
	Missing IssueKind = iota + 1
	// Conflict: several bindings remain and none is satisfied and strictly more specific than all others.
	Conflict
	// UndeterminedElement: a set element is tagged on an axis that has no choice.
	UndeterminedElement
	// UndeterminedMutator: a mutator is tagged on an axis that has no choice.
	UndeterminedMutator
	// MutatorWithoutDefinition: mutators apply to a key that has no selected definition.
	MutatorWithoutDefinition
	// Cycle: the selected bindings depend on each other in a circle.
	Cycle
)

func (k IssueKind) String() string {
	switch k {
	case Missing:
		return "missing binding"
	case Conflict:
		return "conflicting bindings"
	case UndeterminedElement:
		return "set element on an unset axis"
	case UndeterminedMutator:
		return "mutator on an unset axis"
	case MutatorWithoutDefinition:
		return "mutator without a definition"
	case Cycle:
		return "dependency cycle"
	}
	return "unknown issue"
}

// Issue is one planning failure.
type Issue struct {
	Kind IssueKind
	Key  int32
	// Bindings are the candidates in conflict, the undetermined element or mutator, or the
	// mutators that lack a definition.
	Bindings []int32
	// Axis is the unset axis of an undetermined element or mutator, otherwise None.
	Axis int32
	// Cycle lists the keys of a cycle; each depends on the next and the last on the first.
	Cycle []int32
}

// Solution is the outcome of planning under one activation. Per-key slices have length Keys.
type Solution struct {
	Status []Status
	// Def is the selected Define binding of a key, or None.
	Def []int32
	// Mutators are the applied mutators of a key in declaration order.
	Mutators [][]int32
	// Members are the active elements of a set key in declaration order.
	Members [][]int32
	// Order lists the reached keys that did not fail, every key after its dependencies.
	// It is meaningful only when there are no issues.
	Order []int32
	// Parent is the key through which a key was first reached, None for a root.
	Parent []int32
	// Undetermined lists definitions that were selected as sole candidates while one of their
	// axes was unset. Completing the activation can remove them, never replace them.
	Undetermined []int32
	Issues       []Issue
}

// OK reports whether planning succeeded.
func (s *Solution) OK() bool { return len(s.Issues) == 0 }

// Path returns the keys from a root down to key, following first-reach parents.
func (s *Solution) Path(key int32) []int32 {
	var rev []int32
	for k := key; k != None; k = s.Parent[k] {
		rev = append(rev, k)
		if len(rev) > len(s.Parent) { // a corrupted parent chain must not loop forever
			break
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// resolution of a single key under an activation
type resolution struct {
	status       Status
	def          int32
	mutators     []int32
	members      []int32
	weak         []int32 // tag satisfied, membership depends on strong reachability
	undetermined bool
	issues       []Issue
	// split is the axis on which the outcome is not yet decided; only in split mode.
	split int32
}

// resolve applies the selection rule to one key.
//
// In split mode an undetermined binding is not decided: the axis is returned in split and the
// caller examines every choice of it. That is how the verifier keeps its regions uniform.
func (c *Compiled) resolve(key int32, act Activation, splitMode bool) resolution {
	r := resolution{def: None, split: None}
	p := &c.p

	if p.IsSet[key] {
		r.status = Bound
		for _, e := range c.elems[key] {
			switch st, axis := Eval(p.Bindings[e].Tags, act); st {
			case Satisfied:
				if p.Bindings[e].Kind == WeakElement {
					r.weak = append(r.weak, e)
				} else {
					r.members = append(r.members, e)
				}
			case Undetermined:
				if splitMode {
					return resolution{def: None, split: axis}
				}
				r.issues = append(r.issues, Issue{Kind: UndeterminedElement, Key: key, Bindings: []int32{e}, Axis: axis})
			}
		}
		if len(r.issues) > 0 {
			r.status, r.members, r.weak = Failed, nil, nil
		}
		return r
	}

	// definitions: drop the contradicted ones
	var valid []int32
	var sole State
	for _, d := range c.defs[key] {
		st, axis := Eval(p.Bindings[d].Tags, act)
		if st == Contradicted {
			continue
		}
		if st == Undetermined && splitMode {
			return resolution{def: None, split: axis}
		}
		valid = append(valid, d)
		sole = st
	}
	conflict := false
	switch len(valid) {
	case 0:
	case 1:
		r.def = valid[0]
		r.undetermined = sole == Undetermined
	default:
		// one binding wins iff its tags strictly include the tags of every other candidate
		// and all its axes are chosen
		for _, cand := range valid {
			if st, _ := Eval(p.Bindings[cand].Tags, act); st != Satisfied {
				continue
			}
			top := true
			for _, other := range valid {
				if other != cand && !strictSubset(p.Bindings[other].Tags, p.Bindings[cand].Tags) {
					top = false
					break
				}
			}
			if top {
				r.def = cand
				break
			}
		}
		if r.def == None {
			conflict = true
			r.issues = append(r.issues, Issue{Kind: Conflict, Key: key, Bindings: valid, Axis: None})
		}
	}

	for _, m := range c.muts[key] {
		switch st, axis := Eval(p.Bindings[m].Tags, act); st {
		case Satisfied:
			r.mutators = append(r.mutators, m)
		case Undetermined:
			if splitMode {
				return resolution{def: None, split: axis}
			}
			r.issues = append(r.issues, Issue{Kind: UndeterminedMutator, Key: key, Bindings: []int32{m}, Axis: axis})
		}
	}

	switch {
	case r.def != None && len(r.issues) == 0:
		r.status = Bound
	case r.def == None && !conflict && len(r.mutators) > 0 && len(r.issues) == 0:
		r.issues = append(r.issues, Issue{Kind: MutatorWithoutDefinition, Key: key, Bindings: r.mutators, Axis: None})
	case r.def == None && !conflict && len(r.issues) == 0:
		switch {
		case p.Fallback[key] != None:
			r.status = Delegated
		case p.Provided[key]:
			r.status = Imported
		default:
			r.issues = append(r.issues, Issue{Kind: Missing, Key: key, Axis: None})
		}
	}
	if len(r.issues) > 0 {
		r.status, r.def, r.mutators, r.undetermined = Failed, None, nil, false
	}
	return r
}

// dependencies of a resolved key, in declaration order, possibly with repetitions
func (c *Compiled) dependencies(key int32, r *resolution, visit func(dep int32)) {
	p := &c.p
	switch r.status {
	case Delegated:
		visit(p.Fallback[key])
	case Bound:
		if r.def != None {
			for _, d := range p.Bindings[r.def].Deps {
				visit(d)
			}
		}
		for _, m := range r.mutators {
			for _, d := range p.Bindings[m].Deps {
				visit(d)
			}
		}
		for _, e := range r.members {
			for _, d := range p.Bindings[e].Deps {
				visit(d)
			}
		}
	}
}

// strongReach resolves the graph without weak edges. Looking at the keys visited so far in
// Solve instead would make membership depend on the order in which the roots are visited.
func (c *Compiled) strongReach(act Activation) []Status {
	status := make([]Status, c.p.Keys)
	var visit func(int32)
	visit = func(key int32) {
		if status[key] != Unreached {
			return
		}
		r := c.resolve(key, act, false)
		status[key] = r.status
		c.dependencies(key, &r, visit)
	}
	for _, root := range c.p.Roots {
		visit(root)
	}
	return status
}

// Solve plans the roots under an activation, which may be partial. It does not stop at the first
// failure: a failed key is recorded and the keys reached through other bindings are still resolved.
func (c *Compiled) Solve(act Activation) (*Solution, error) {
	if err := c.checkActivation(act); err != nil {
		return nil, err
	}
	var strong []Status
	if len(c.weak) != 0 {
		strong = c.strongReach(act)
	}
	n := c.p.Keys
	s := &Solution{
		Status:   make([]Status, n),
		Def:      make([]int32, n),
		Mutators: make([][]int32, n),
		Members:  make([][]int32, n),
		Parent:   make([]int32, n),
	}
	for i := range s.Def {
		s.Def[i], s.Parent[i] = None, None
	}

	const (
		white = iota
		grey
		black
	)
	colour := make([]uint8, n)
	var stack []int32

	var visit func(key, parent int32)
	visit = func(key, parent int32) {
		switch colour[key] {
		case black:
			return
		case grey:
			// the key is on the current path: everything from it to the top of the stack is a cycle
			for i, k := range stack {
				if k == key {
					s.Issues = append(s.Issues, Issue{Kind: Cycle, Key: key, Axis: None, Cycle: append([]int32(nil), stack[i:]...)})
					break
				}
			}
			return
		}
		colour[key] = grey
		stack = append(stack, key)
		s.Parent[key] = parent

		r := c.resolve(key, act, false)
		if len(r.weak) != 0 {
			for _, e := range r.weak {
				if strong[c.p.Bindings[e].Deps[0]] == Bound {
					r.members = append(r.members, e)
				}
			}
			slices.Sort(r.members) // binding indices are declaration order
		}
		s.Status[key], s.Def[key], s.Mutators[key], s.Members[key] = r.status, r.def, r.mutators, r.members
		s.Issues = append(s.Issues, r.issues...)
		if r.undetermined {
			s.Undetermined = append(s.Undetermined, r.def)
		}
		c.dependencies(key, &r, func(dep int32) { visit(dep, key) })

		stack = stack[:len(stack)-1]
		colour[key] = black
		if r.status != Failed {
			s.Order = append(s.Order, key)
		}
	}
	for _, root := range c.p.Roots {
		visit(root, None)
	}
	return s, nil
}
