package distage

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/7mind/gore/internal/solver"
)

// scopedKey is a key in a scope: scope 0 is the module itself, every binding of a subcontext
// opens a scope for the module of that subcontext.
type scopedKey struct {
	scope int32
	key   Key
}

type scope struct {
	// parent is the scope in which the subcontext is bound; None for the module itself
	parent int32
	// own is the key of the subcontext, which is available inside it
	own Key
	// locals are the keys that the caller of Run supplies
	locals map[Key]bool
	// roots are what a run of the subcontext needs in the end
	roots []Key
	// keys lists the keys of the scope
	keys []int32
}

// compiledModule is a module translated into a problem of internal/solver, with what is needed to
// translate the answer back.
type compiledModule struct {
	keys     []scopedKey
	keyIndex map[scopedKey]int32
	scopes   []scope
	// axes and their choices, by the first declaration of every axis name
	axes        []*axisDef
	axisIndex   map[string]int32
	choiceIndex []map[string]int32
	// bindings maps a binding of the problem to the binding of a module and its position there;
	// opens is the scope that the binding of a subcontext opens, or None
	bindings []*Binding
	position []int
	opens    []int32
	// first is the position of the first binding of a key in its module
	first []int
	c     *solver.Compiled
}

func (cm *compiledModule) key(sc int32, k Key) int32 {
	sk := scopedKey{scope: sc, key: k}
	if i, ok := cm.keyIndex[sk]; ok {
		return i
	}
	i := int32(len(cm.keys))
	cm.keyIndex[sk] = i
	cm.keys = append(cm.keys, sk)
	cm.scopes[sc].keys = append(cm.scopes[sc].keys, i)
	return i
}

// compile translates a module without definition errors. provided tells which keys are available
// from outside.
//
// The module of a subcontext becomes a scope of its own inside the same problem. A key of such a
// scope that nothing binds there falls back to the same key of the enclosing scope; the local
// dependencies and the subcontext itself are available without a binding. That is all it takes
// for planning and verification to cover subcontexts.
func compile(m Module, roots []Key, space *axisSpace, provided func(Key) bool) (*compiledModule, error) {
	cm := &compiledModule{keyIndex: map[scopedKey]int32{}, axisIndex: map[string]int32{}}
	p := &solver.Problem{}
	for _, name := range space.names {
		cm.axisIndex[name] = int32(len(p.Axes))
		cm.axes = append(cm.axes, space.defs[name])
		choices := map[string]int32{}
		for i, v := range space.defs[name].choices {
			choices[v] = int32(i)
		}
		cm.choiceIndex = append(cm.choiceIndex, choices)
		p.Axes = append(p.Axes, int32(len(choices)))
	}

	isSet := map[int32]bool{}
	first := map[int32]int{}
	var add func(sc int32, m Module)
	add = func(sc int32, m Module) {
		for pos, b := range m.bs {
			k := cm.key(sc, b.Key)
			if _, ok := first[k]; !ok {
				first[k] = pos
			}
			sb := solver.Binding{Key: k}
			switch b.Kind {
			case SetBinding:
				isSet[k] = true
				continue
			case ElementBinding, WeakElementBinding:
				isSet[k] = true
				sb.Kind = solver.Element
				if b.Kind == WeakElementBinding {
					sb.Kind = solver.WeakElement
				}
			case ModifyBinding:
				sb.Kind = solver.Mutate
			default:
				sb.Kind = solver.Define
			}
			sb.Tags = cm.points(b.Tags)
			opens := solver.None
			if b.sub != nil {
				// the subcontext needs what its runs need
				opens = int32(len(cm.scopes))
				locals := make(map[Key]bool, len(b.sub.locals))
				for _, l := range b.sub.locals {
					locals[l] = true
				}
				cm.scopes = append(cm.scopes, scope{parent: sc, own: b.Key, locals: locals, roots: b.sub.roots()})
				for _, r := range b.sub.roots() {
					sb.Deps = append(sb.Deps, cm.key(opens, r))
				}
			} else {
				for _, d := range b.Provider.Dependencies() {
					// a modification receives the component it modifies; that is not a dependency
					if b.Kind == ModifyBinding && d == b.Key {
						continue
					}
					sb.Deps = append(sb.Deps, cm.key(sc, d))
				}
			}
			p.Bindings = append(p.Bindings, sb)
			cm.bindings = append(cm.bindings, b)
			cm.position = append(cm.position, pos)
			cm.opens = append(cm.opens, opens)
			if b.sub != nil {
				add(opens, b.sub.module)
			}
		}
	}
	cm.scopes = []scope{{parent: solver.None}}
	add(0, m)
	for _, r := range roots {
		p.Roots = append(p.Roots, cm.key(0, r))
	}

	// a fallback may add a key to the enclosing scope, so the keys grow while they are visited
	for i := 0; i < len(cm.keys); i++ {
		sk := cm.keys[i]
		sc := cm.scopes[sk.scope]
		available, fallback := false, solver.None
		switch {
		case sk.scope == 0:
			available = provided != nil && provided(sk.key)
		case sc.locals[sk.key] || sk.key == sc.own:
			available = true
		default:
			fallback = cm.key(sc.parent, sk.key)
		}
		k := int32(i)
		p.IsSet = append(p.IsSet, isSet[k])
		p.Provided = append(p.Provided, available)
		p.Fallback = append(p.Fallback, fallback)
		at := math.MaxInt
		if pos, ok := first[k]; ok {
			at = pos
		}
		cm.first = append(cm.first, at)
	}
	p.Keys = len(cm.keys)
	c, err := solver.Compile(p)
	if err != nil {
		// the module passed validation, so this is a defect of the translation above
		return nil, fmt.Errorf("distage: internal error: %w", err)
	}
	cm.c = c
	return cm, nil
}

// activation translates an activation that passed checkChoices and whose axes are in the space
// the module was compiled with.
func (cm *compiledModule) activation(a Activation) solver.Activation {
	out := make(solver.Activation, len(cm.choiceIndex))
	for i := range out {
		out[i] = solver.Unset
	}
	for _, pt := range cm.points(a.choices) {
		out[pt.Axis] = pt.Choice
	}
	return out
}

// points translates a valid conjunction of choices whose axes are in the space.
func (cm *compiledModule) points(choices []Choice) []solver.Point {
	out := make([]solver.Point, 0, len(choices))
	for _, c := range choices {
		axis := cm.axisIndex[c.axis.name]
		out = append(out, solver.Point{Axis: axis, Choice: cm.choiceIndex[axis][c.value]})
	}
	return out
}

// activationOf translates an activation of the solver back; axes without a choice are left out.
func (cm *compiledModule) activationOf(a solver.Activation) Activation {
	var choices []Choice
	for axis, ch := range a {
		if ch != solver.Unset {
			choices = append(choices, Choice{axis: cm.axes[axis], value: cm.axes[axis].choices[ch]})
		}
	}
	return Activation{choices: choices}
}

func (cm *compiledModule) keysOf(idx []int32) []Key {
	out := make([]Key, len(idx))
	for i, k := range idx {
		out[i] = cm.keys[k].key
	}
	return out
}

// pathOf translates a path through the scopes. Where a key of a subcontext falls back to the same
// key of the enclosing module, the key is named once.
func (cm *compiledModule) pathOf(idx []int32) []Key {
	out := make([]Key, 0, len(idx))
	for _, k := range idx {
		if key := cm.keys[k].key; len(out) == 0 || out[len(out)-1] != key {
			out = append(out, key)
		}
	}
	return out
}

func (cm *compiledModule) views(idx []int32) []Binding {
	out := make([]Binding, len(idx))
	for i, b := range idx {
		out[i] = cm.bindings[b].view()
	}
	return out
}

// selected lists the bindings that a solution uses for a key: its definition, its modifications
// and its elements.
func selected(sol *solver.Solution, key int32) []int32 {
	var out []int32
	if d := sol.Def[key]; d != solver.None {
		out = append(out, d)
	}
	out = append(out, sol.Mutators[key]...)
	return append(out, sol.Members[key]...)
}

// issue translates one failure of a solution.
func (cm *compiledModule) issue(sol *solver.Solution, is solver.Issue) Issue {
	p := cm.c.Problem()
	issue := Issue{Key: cm.keys[is.Key].key, Path: cm.pathOf(sol.Path(is.Key)), Bindings: cm.views(is.Bindings)}
	// the bindings of a key that ask for another key
	asking := func(key, dep int32) {
		for _, b := range selected(sol, key) {
			for _, d := range p.Bindings[b].Deps {
				if d == dep {
					issue.Bindings = append(issue.Bindings, cm.bindings[b].view())
					break
				}
			}
		}
	}
	switch is.Kind {
	case solver.Missing:
		issue.Kind = MissingBinding
		// who asks for it: past the keys of subcontexts that only pass the question on
		child, parent := is.Key, sol.Parent[is.Key]
		for parent != solver.None && sol.Status[parent] == solver.Delegated {
			child, parent = parent, sol.Parent[parent]
		}
		if parent != solver.None {
			asking(parent, child)
		}
	case solver.Conflict:
		issue.Kind = ConflictingBindings
	case solver.UndeterminedElement, solver.UndeterminedMutator:
		issue.Kind = UnsetAxis
		issue.Axis = cm.axes[is.Axis].name
	case solver.MutatorWithoutDefinition:
		issue.Kind = ModificationWithoutBinding
	case solver.Cycle:
		issue.Kind = DependencyCycle
		issue.Cycle = cm.pathOf(is.Cycle)
		for i, k := range is.Cycle {
			asking(k, is.Cycle[(i+1)%len(is.Cycle)])
		}
	}
	return issue
}

// issues translates the failures of a solution.
func (cm *compiledModule) issues(sol *solver.Solution) []Issue {
	out := make([]Issue, 0, len(sol.Issues))
	for _, is := range sol.Issues {
		out = append(out, cm.issue(sol, is))
	}
	return out
}

// ---- order of construction ----

type ready struct {
	keys     []int32
	priority []int // by key
}

func (r *ready) Len() int { return len(r.keys) }
func (r *ready) Less(i, j int) bool {
	a, b := r.keys[i], r.keys[j]
	if r.priority[a] != r.priority[b] {
		return r.priority[a] < r.priority[b]
	}
	return a < b
}
func (r *ready) Swap(i, j int) { r.keys[i], r.keys[j] = r.keys[j], r.keys[i] }
func (r *ready) Push(x any)    { r.keys = append(r.keys, x.(int32)) }
func (r *ready) Pop() any {
	last := len(r.keys) - 1
	k := r.keys[last]
	r.keys = r.keys[:last]
	return k
}

// order lists the reached keys among the given ones of a successful solution so that every key
// comes after its dependencies. Among the keys that could come next, the one that the module
// defines first is taken; what comes from outside precedes everything.
func (cm *compiledModule) order(keys []int32, sol *solver.Solution, deps func(key int32) []int32) []int32 {
	n := len(cm.keys)
	waiting := make([]int, n)        // dependencies not yet listed
	dependents := make([][]int32, n) // reverse edges
	priority := make([]int, n)
	queue := &ready{priority: priority}
	reached := 0
	for _, k := range keys {
		if sol.Status[k] == solver.Unreached {
			continue
		}
		reached++
		priority[k] = -1
		if sol.Status[k] == solver.Bound {
			priority[k] = cm.first[k]
			if d := sol.Def[k]; d != solver.None {
				priority[k] = cm.position[d]
			}
		}
		ds := deps(k)
		waiting[k] = len(ds)
		for _, d := range ds {
			dependents[d] = append(dependents[d], k)
		}
		if len(ds) == 0 {
			queue.keys = append(queue.keys, k)
		}
	}
	heap.Init(queue)
	out := make([]int32, 0, reached)
	for queue.Len() > 0 {
		k := heap.Pop(queue).(int32)
		out = append(out, k)
		for _, d := range dependents[k] {
			if waiting[d]--; waiting[d] == 0 {
				heap.Push(queue, d)
			}
		}
	}
	return out
}

// ---- the injector ----

// Injector makes plans from modules and executes them.
//
// An injector is immutable and may be used from several goroutines at once. The zero Injector is
// ready to use: it has no parent locator.
type Injector struct {
	parent         *Locator
	cleanupTimeout time.Duration
	// provided replaces the parent locator as the answer to "which keys come from outside"; it
	// lets the planner be tested without one.
	provided func(Key) bool
}

// InjectorOption configures an [Injector].
type InjectorOption func(*Injector)

// Inherit makes the components of a locator available to everything the injector plans and
// produces: a key that the module does not bind is taken from the parent, and a key that neither
// has is a planning error. The locators the injector produces are children of the parent and must
// be closed before it.
func Inherit(parent *Locator) InjectorOption {
	return func(inj *Injector) { inj.parent = parent }
}

// CleanupTimeout bounds the time that releasing takes when the injector itself has to release:
// after a failed Produce and at the end of Run. The release functions then receive a context with
// that deadline. Without the option their context has no deadline. In both cases it is not
// cancelled when the context of the call is, so that a cancelled application can still clean up.
func CleanupTimeout(d time.Duration) InjectorOption {
	return func(inj *Injector) { inj.cleanupTimeout = d }
}

// NewInjector returns an injector.
func NewInjector(options ...InjectorOption) *Injector {
	inj := &Injector{}
	for _, o := range options {
		o(inj)
	}
	return inj
}

// outside tells which keys the surroundings of the injector provide; nil means none.
func (inj *Injector) outside() func(Key) bool {
	switch {
	case inj == nil:
		return nil
	case inj.provided != nil:
		return inj.provided
	case inj.parent != nil:
		return inj.parent.has
	}
	return nil
}

// uniqueKeys returns the keys without repetitions, in the order of their first occurrence.
func uniqueKeys(keys []Key) []Key {
	seen := make(map[Key]bool, len(keys))
	out := make([]Key, 0, len(keys))
	for _, k := range keys {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// Plan decides which bindings of the module construct the roots under the activation, and in which
// order. It runs no constructor: a plan is computed from the declared dependencies alone.
//
// Only what the roots need takes part. A binding that nothing reaches is not part of the plan and
// cannot make planning fail, with one exception: mistakes in definitions, which [Module.Validate]
// reports, are returned for the whole module.
//
// The activation may leave axes open. Planning then succeeds as long as no decision depends on an
// open axis; see docs/activation-semantics.md.
//
// The roots are a set: a key that is given several times is one root.
//
// The error is a joined list of [DefinitionError], an [ActivationError], or a [PlanningError]
// that lists every defect found, each with the path from a root to the key at fault.
func (inj *Injector) Plan(m Module, activation Activation, roots ...Key) (*Plan, error) {
	space := newAxisSpace()
	errs := m.definitionErrors(space)
	space.add(activation.choices)
	if errs = append(errs, space.errs...); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if err := checkChoices(activation.choices); err != nil {
		return nil, &ActivationError{Activation: activation, Err: err}
	}
	for i, r := range roots {
		if err := keyError(r); err != nil {
			return nil, fmt.Errorf("root %d: %w", i, err)
		}
	}
	roots = uniqueKeys(roots)
	cm, err := compile(m, roots, space, inj.outside())
	if err != nil {
		return nil, err
	}
	sol, err := cm.c.Solve(cm.activation(activation))
	if err != nil {
		return nil, fmt.Errorf("distage: internal error: %w", err)
	}
	if !sol.OK() {
		return nil, &PlanningError{Activation: activation, Roots: append([]Key(nil), roots...), Issues: cm.issues(sol)}
	}
	return cm.plan(activation, roots, sol), nil
}

// plan builds the plan of a successful solution.
func (cm *compiledModule) plan(activation Activation, roots []Key, sol *solver.Solution) *Plan {
	return cm.scopePlan(0, activation, roots, sol)
}

// scopePlan builds the plan of one scope: of the module itself, or of the runs of a subcontext.
func (cm *compiledModule) scopePlan(sc int32, activation Activation, roots []Key, sol *solver.Solution) *Plan {
	p := cm.c.Problem()
	// the dependencies of a key of the scope, as far as they are keys of the scope
	deps := func(key int32) []int32 {
		seen := map[int32]bool{}
		var out []int32
		add := func(d int32) {
			if cm.keys[d].scope == sc && !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
		for _, b := range selected(sol, key) {
			if nested := cm.opens[b]; nested != solver.None {
				// a subcontext needs, in this scope, what its runs take from it
				for _, k := range cm.scopes[nested].keys {
					if sol.Status[k] == solver.Delegated {
						add(p.Fallback[k])
					}
				}
				continue
			}
			for _, d := range p.Bindings[b].Deps {
				add(d)
			}
		}
		return out
	}
	plan := &Plan{activation: activation, roots: append([]Key(nil), roots...), index: map[Key]int{}}
	for _, k := range cm.order(cm.scopes[sc].keys, sol, deps) {
		key := cm.keys[k].key
		s := &step{key: key, deps: cm.keysOf(deps(k))}
		switch {
		case sol.Status[k] == solver.Imported && cm.scopes[sc].locals[key]:
			s.kind = LocalStep
		case sol.Status[k] == solver.Imported, sol.Status[k] == solver.Delegated:
			s.kind = ImportStep
		case p.IsSet[k]:
			s.kind = SetStep
			for _, e := range sol.Members[k] {
				s.elements = append(s.elements, cm.bindings[e])
			}
		default:
			s.kind = MakeStep
			def := sol.Def[k]
			s.binding = cm.bindings[def]
			for _, mu := range sol.Mutators[k] {
				s.modifications = append(s.modifications, cm.bindings[mu])
			}
			if nested := cm.opens[def]; nested != solver.None {
				s.sub = cm.scopePlan(nested, activation, cm.scopes[nested].roots, sol)
			}
		}
		plan.index[s.key] = len(plan.steps)
		plan.steps = append(plan.steps, s)
	}
	return plan
}
