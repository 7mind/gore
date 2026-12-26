package solver_test

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/7mind/gore/internal/conformance"
	"github.com/7mind/gore/internal/solver"
)

// ---- a small notation for hand-written models ----

func pts(s string) []conformance.Point {
	var out []conformance.Point
	for _, p := range strings.Fields(s) {
		ax, v, _ := strings.Cut(p, ":")
		out = append(out, conformance.Point{Axis: ax, Value: v})
	}
	return out
}

func act(s string) conformance.Activation {
	a := conformance.Activation{}
	for _, p := range pts(s) {
		a[p.Axis] = p.Value
	}
	return a
}

func def(id, key, tags string, deps ...string) conformance.Bind {
	return conformance.Bind{ID: id, Kind: conformance.Plain, Key: key, Tags: pts(tags), Deps: deps}
}

func mut(id, key, tags string, deps ...string) conformance.Bind {
	return conformance.Bind{ID: id, Kind: conformance.Mutator, Key: key, Tags: pts(tags), Deps: deps}
}

func elem(id, set, tags string, deps ...string) conformance.Bind {
	return conformance.Bind{ID: id, Kind: conformance.SetElement, Key: set, Tags: pts(tags), Deps: deps}
}

// model builds a model whose axes have exactly the choices its bindings mention.
func model(roots, sets string, binds ...conformance.Bind) *conformance.Model {
	m := &conformance.Model{ID: "m", Axes: map[string][]string{}, Roots: strings.Fields(roots), Sets: strings.Fields(sets), Binds: binds}
	for _, b := range binds {
		for _, t := range b.Tags {
			m.Axes[t.Axis] = appendUnique(m.Axes[t.Axis], t.Value)
		}
	}
	return m
}

func appendUnique(xs []string, x string) []string {
	for _, y := range xs {
		if x == y {
			return xs
		}
	}
	xs = append(xs, x)
	sort.Strings(xs)
	return xs
}

// declare adds choices that no binding mentions.
func declare(m *conformance.Model, axis string, values ...string) *conformance.Model {
	for _, v := range values {
		m.Axes[axis] = appendUnique(m.Axes[axis], v)
	}
	return m
}

func solve(t *testing.T, m *conformance.Model, a conformance.Activation) (*conformance.Translation, *solver.Solution) {
	t.Helper()
	tr, err := m.Translate()
	if err != nil {
		t.Fatal(err)
	}
	// a choice the bindings do not mention is still a choice of the axis
	for ax, v := range a {
		if _, ok := m.Axes[ax]; ok && !containsString(m.Axes[ax], v) {
			declare(m, ax, v)
			if tr, err = m.Translate(); err != nil {
				t.Fatal(err)
			}
		}
	}
	sa, err := tr.Activation(a)
	if err != nil {
		t.Fatal(err)
	}
	sol, err := tr.Compiled.Solve(sa)
	if err != nil {
		t.Fatal(err)
	}
	return tr, sol
}

func containsString(xs []string, x string) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}

// render prints a solution compactly: "FAIL" or the selections, sets and unbound keys.
func render(m *conformance.Model, tr *conformance.Translation, sol *solver.Solution) string {
	view := conformance.UpstreamView(m, tr, sol)
	if view == "ERR" {
		return "FAIL"
	}
	var parts []string
	for _, section := range strings.Fields(strings.TrimPrefix(view, "OK ")) {
		name, body, _ := strings.Cut(section, "=")
		if body == "" {
			continue
		}
		sep := ";"
		if name == "imports" {
			sep = ","
		}
		for _, item := range strings.Split(body, sep) {
			if name == "imports" {
				item = "import:" + item
			}
			parts = append(parts, item)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}

type expect struct {
	act  string
	want string // "FAIL", or "key=id" selections, "set=[a+b]" and "import:key" in sorted order
}

// Expectations transcribed from upstream tests at izumi 27fc6cf7:
// distage-core/src/test/scala/izumi/distage/injector/AxisTest.scala and the injector assertions
// inside PlanVerifierTest.scala. A key that upstream leaves as an import shows as "import:key".
func TestUpstreamInjectorExpectations(t *testing.T) {
	fork2 := []conformance.Bind{def("C", "F2", "a2:c"), def("D", "F2", "a2:d")}
	tests := []struct {
		name  string
		m     *conformance.Model
		cases []expect
	}{
		{"AxisTest: choose between dependency implementations",
			model("T", "", def("I0", "T", "repo:dummy"), def("I1", "T", "repo:prod")),
			[]expect{{"repo:prod", "T=I1"}, {"repo:dummy", "T=I0"}}},
		{"AxisTest: remove the sole existing implementation if the opposite axis is the current choice",
			model("T", "", def("I0", "T", "repo:dummy")),
			[]expect{{"repo:prod", "import:T"}}},
		{"AxisTest: an implementation with no axis and one with the current/opposite/unset choice",
			model("T", "", def("I0", "T", ""), def("I1", "T", "repo:prod")),
			[]expect{{"repo:prod", "T=I1"}, {"repo:dummy", "T=I0"}, {"", "FAIL"}, {"mode:prod", "FAIL"}}},
		{"AxisTest: an implementation with no axis and one with more choices than the current choice",
			model("T", "", def("I0", "T", ""), def("I1", "T", "repo:prod mode:prod")),
			[]expect{{"mode:prod", "FAIL"}}},
		{"AxisTest: a sole existing implementation with an axis is selected unless contradicted",
			model("T", "", def("I1", "T", "repo:prod mode:prod")),
			[]expect{{"repo:prod", "T=I1"}, {"mode:prod", "T=I1"}, {"", "T=I1"}}},
		{"AxisTest #1221: choose set elements with expected axis tag",
			model("S", "S", elem("e1", "S", "repo:prod"), elem("e2", "S", "repo:dummy"), elem("e5", "S", "")),
			[]expect{{"repo:dummy", "S=[e2+e5]"}}},
		{"AxisTest #1221: throw on elements with at least one undefined axis",
			model("S", "S", elem("e1", "S", "repo:prod"), elem("e5", "S", "")),
			[]expect{{"", "FAIL"}}},
		{"AxisTest #1221: throw on elements with an undefined axis (several elements)",
			model("S", "S", elem("e1", "S", "repo:prod"), elem("e2", "S", "repo:dummy"), elem("e3", "S", "repo:dummy mode:test"), elem("e5", "S", "")),
			[]expect{{"", "FAIL"}}},
		{"AxisTest: exclude set elements with unselected unsaturated axis",
			model("S", "S", elem("e1", "S", "repo:prod")),
			[]expect{{"repo:dummy", "S=[]"}, {"repo:prod", "S=[e1]"}}},
		{"AxisTest: choose according to specificity rules, defaults module",
			model("C", "", def("Green", "C", ""), def("RED", "C", "style:allcaps")),
			[]expect{{"style:allcaps", "C=RED"}, {"style:normal", "C=Green"}, {"", "FAIL"}}},
		{"AxisTest: choose according to specificity rules, specificity module",
			model("C", "", def("Blue", "C", "mode:test"), def("Green", "C", "mode:prod"), def("RED", "C", "mode:prod style:allcaps")),
			[]expect{
				{"mode:prod style:allcaps", "C=RED"}, {"mode:test style:allcaps", "C=Blue"},
				{"mode:prod style:normal", "C=Green"}, {"mode:test", "C=Blue"}, {"style:normal", "FAIL"},
			}},
		{"PlanVerifierTest: Verifier flags conflicting activations",
			model("F1", "", def("1", "F1", "a1:a"), def("2", "F1", "a1:b"), def("3", "F1", "a2:c"), def("4", "F1", "a2:d")),
			[]expect{{"a1:b a2:d", "FAIL"}, {"a1:b", "FAIL"}}},
		{"PlanVerifierTest: Verifier flags conflicting activations in dependency",
			model("F1", "", def("B", "F1", "a1:a", "F2"), def("B2", "F1", "a1:b", "F2"),
				def("C", "F2", "a1:a"), def("D", "F2", "a1:b"), def("C2", "F2", "a2:c"), def("D2", "F2", "a2:d")),
			[]expect{{"a1:b a2:d", "FAIL"}}},
		{"PlanVerifierTest: Verifier flags conflicting activations with partially shared axis",
			model("F1", "", def("1", "F1", "a1:a a3:e"), def("2", "F1", "a1:b a3:f"), def("3", "F1", "a1:a a2:c"), def("4", "F1", "a1:b a2:d")),
			[]expect{{"a1:b a2:d", "FAIL"}, {"a1:b", "FAIL"}}},
		{"PlanVerifierTest: Verifier flags shadowed activations",
			model("F1", "", def("A", "F1", "a1:a"), def("A2", "F1", "a1:a a2:c"), def("A3", "F1", "a1:a a2:d"), def("A4", "F1", "a1:b")),
			[]expect{{"a1:a a2:c", "F1=A2"}, {"a1:a", "FAIL"}}},
		{"PlanVerifierTest: Verifier flags shadowed defaults",
			model("F1", "", def("A", "F1", ""), def("A2", "F1", "a1:a"), def("A3", "F1", "a1:b")),
			[]expect{{"a1:b", "F1=A3"}, {"", "FAIL"}}},
		{"PlanVerifierTest: Verifier handles less-specific activations",
			model("F1", "", append([]conformance.Bind{def("A", "F1", "a1:a"), def("A2", "F1", "a1:a a2:c"), def("B", "F1", "a1:b", "F2")}, fork2...)...),
			[]expect{
				{"a1:a", "FAIL"}, {"a1:a a2:d", "F1=A"}, {"a1:a a2:c", "F1=A2"}, {"a1:b", "FAIL"},
				{"a1:b a2:c", "F1=B F2=C"}, {"a1:b a2:d", "F1=B F2=D"},
			}},
		{"PlanVerifierTest: Verifier flags shadowed activations in specificity activation chains",
			model("F1", "", def("A", "F1", "a1:a"), def("A5", "F1", "a1:a a2:d"), def("A2", "F1", "a1:a a2:c"),
				def("A3", "F1", "a1:a a2:c a3:e"), def("A4", "F1", "a1:a a2:c a3:f"), def("A6", "F1", "a1:b")),
			[]expect{
				{"a1:a", "FAIL"}, {"a1:a a2:d", "F1=A5"}, {"a1:a a2:d a3:f", "F1=A5"}, {"a1:a a2:c", "FAIL"},
				{"a1:a a2:c a3:e", "F1=A3"}, {"a1:a a2:c a3:f", "F1=A4"}, {"a1:b", "F1=A6"},
				{"a1:b a2:d", "F1=A6"}, {"a1:b a2:c", "F1=A6"}, {"a1:b a2:c a3:e", "F1=A6"},
			}},
		{"PlanVerifierTest: Verifier handles specificity activation chains",
			model("F1", "", def("A2", "F1", "a1:a"), def("A5", "F1", "a1:a a2:d"), def("A4", "F1", "a1:a a2:c a3:f"),
				def("B", "F1", "a1:b a2:c", "F2"), def("A6", "F1", "a1:b a2:d"),
				def("CE", "F2", "a2:c a3:e"), def("C", "F2", "a2:c")),
			[]expect{
				{"a1:a", "FAIL"}, {"a1:a a2:d", "F1=A5"}, {"a1:a a2:d a3:f", "F1=A5"}, {"a1:a a2:c", "FAIL"},
				{"a1:a a2:c a3:e", "F1=A2"}, {"a1:a a2:c a3:f", "F1=A4"}, {"a1:b", "FAIL"}, {"a1:b a2:d", "F1=A6"},
				{"a1:b a2:c", "FAIL"}, {"a1:b a2:c a3:e", "F1=B F2=CE"}, {"a1:b a2:c a3:f", "F1=B F2=C"},
				{"a1:b a2:d a3:e", "F1=A6"}, {"a1:b a2:d a3:f", "F1=A6"},
			}},
	}
	for _, tt := range tests {
		for _, c := range tt.cases {
			tr, sol := solve(t, tt.m, act(c.act))
			if got := render(tt.m, tr, sol); got != c.want {
				t.Errorf("%s\n  activation {%s}: got %q, want %q; issues %v", tt.name, c.act, got, c.want, sol.Issues)
			}
		}
	}
}

func kinds(sol *solver.Solution) string {
	var ks []string
	for _, is := range sol.Issues {
		ks = append(ks, is.Kind.String())
	}
	return strings.Join(ks, "; ")
}

// Mutators: applied in declaration order when satisfied, dropped when contradicted, an error when
// their axis is unset, and their dependencies are reached.
func TestMutators(t *testing.T) {
	m := model("X", "",
		def("x", "X", ""), mut("m1", "X", ""), mut("m2", "X", "repo:prod", "Y"), mut("m3", "X", ""),
		def("y", "Y", ""),
	)
	declare(m, "repo", "dummy")
	tr, sol := solve(t, m, act("repo:prod"))
	x := tr.KeyIndex["X"]
	if !sol.OK() || !reflect.DeepEqual(sol.Mutators[x], []int32{1, 2, 3}) || sol.Status[tr.KeyIndex["Y"]] != solver.Bound {
		t.Fatalf("prod: issues=%v mutators=%v", sol.Issues, sol.Mutators[x])
	}
	tr, sol = solve(t, m, act("repo:dummy"))
	if !sol.OK() || !reflect.DeepEqual(sol.Mutators[x], []int32{1, 3}) || sol.Status[tr.KeyIndex["Y"]] != solver.Unreached {
		t.Fatalf("dummy: issues=%v mutators=%v", sol.Issues, sol.Mutators[x])
	}
	_, sol = solve(t, m, act(""))
	if len(sol.Issues) != 1 || sol.Issues[0].Kind != solver.UndeterminedMutator || sol.Issues[0].Axis != 0 {
		t.Fatalf("unset axis: %+v", sol.Issues)
	}

	// a mutator whose key has no definition under the activation
	m = model("X", "", def("x", "X", "repo:prod"), mut("m1", "X", ""))
	declare(m, "repo", "dummy")
	_, sol = solve(t, m, act("repo:dummy"))
	if len(sol.Issues) != 1 || sol.Issues[0].Kind != solver.MutatorWithoutDefinition {
		t.Fatalf("mutator without a definition: %+v", sol.Issues)
	}
}

// A set element or a mutator on an unset axis fails only when its key is reached. Upstream refuses
// such a module wherever the binding is.
func TestUnreachedBindingsAreNotExamined(t *testing.T) {
	m := model("R", "S",
		def("r", "R", ""),
		elem("e", "S", "repo:prod"), def("u", "U", ""), mut("mu", "U", "repo:prod"),
		def("c1", "C", ""), def("c2", "C", ""), // an outright conflict, unreached as well
	)
	tr, sol := solve(t, m, act(""))
	if !sol.OK() {
		t.Fatalf("unreached keys were examined: %s", kinds(sol))
	}
	sa, _ := tr.Activation(act(""))
	if !conformance.UpstreamModuleWideFailure(m, tr, sa) {
		t.Fatal("the model was meant to be one that upstream refuses")
	}
}

func TestProvidedFallbackAndMissing(t *testing.T) {
	// A depends on B and C; nothing binds B or C
	m := model("A", "", def("a", "A", "", "B", "C"))
	tr, _ := m.Translate()
	p := *tr.Problem
	a, b, c := tr.KeyIndex["A"], tr.KeyIndex["B"], tr.KeyIndex["C"]

	compile := func(mod func(p *solver.Problem)) *solver.Solution {
		q := p
		q.Provided = append([]bool(nil), p.Provided...)
		q.Fallback = append([]int32(nil), p.Fallback...)
		// one more key, standing for B in an enclosing scope
		q.Keys++
		q.IsSet, q.Provided, q.Fallback = append(append([]bool(nil), p.IsSet...), false), append(q.Provided, false), append(q.Fallback, solver.None)
		mod(&q)
		cp, err := solver.Compile(&q)
		if err != nil {
			t.Fatal(err)
		}
		sol, err := cp.Solve(solver.Activation{})
		if err != nil {
			t.Fatal(err)
		}
		return sol
	}
	outer := int32(p.Keys)

	sol := compile(func(*solver.Problem) {})
	if len(sol.Issues) != 2 || sol.Issues[0].Kind != solver.Missing || sol.Issues[0].Key != b || sol.Issues[1].Key != c {
		t.Fatalf("both unbound: %+v", sol.Issues)
	}
	// a failed key is recorded and the others are still resolved
	if sol.Status[a] != solver.Bound || sol.Status[b] != solver.Failed {
		t.Fatalf("statuses: %v", sol.Status)
	}
	if got := sol.Path(c); !reflect.DeepEqual(got, []int32{a, c}) {
		t.Fatalf("path to C = %v", got)
	}

	sol = compile(func(q *solver.Problem) { q.Provided[b], q.Provided[c] = true, true })
	if !sol.OK() || sol.Status[b] != solver.Imported || !reflect.DeepEqual(sol.Order, []int32{b, c, a}) {
		t.Fatalf("provided: issues=%v status=%v order=%v", sol.Issues, sol.Status, sol.Order)
	}

	// B falls back to the outer key, which is provided there; C stays unbound
	sol = compile(func(q *solver.Problem) { q.Fallback[b] = outer; q.Provided[outer] = true })
	if len(sol.Issues) != 1 || sol.Issues[0].Key != c || sol.Status[b] != solver.Delegated || sol.Status[outer] != solver.Imported {
		t.Fatalf("fallback: issues=%+v status=%v", sol.Issues, sol.Status)
	}
	// a fallback is used only when nothing binds the key here
	q := p
	q.Bindings = append(append([]solver.Binding(nil), p.Bindings...), solver.Binding{Key: b, Kind: solver.Define})
	q.Fallback = append([]int32(nil), p.Fallback...)
	q.Fallback[b] = c
	cp, err := solver.Compile(&q)
	if err != nil {
		t.Fatal(err)
	}
	sol, _ = cp.Solve(solver.Activation{})
	if sol.Status[b] != solver.Bound {
		t.Fatalf("a bound key delegated: %v", sol.Status)
	}
}

func TestCycle(t *testing.T) {
	m := model("A", "", def("a", "A", "", "B"), def("b", "B", "", "C"), def("c1", "C", "x:1", "A"), def("c2", "C", "x:2"))
	tr, sol := solve(t, m, act("x:1"))
	if len(sol.Issues) != 1 || sol.Issues[0].Kind != solver.Cycle {
		t.Fatalf("expected one cycle, got %+v", sol.Issues)
	}
	want := []int32{tr.KeyIndex["A"], tr.KeyIndex["B"], tr.KeyIndex["C"]}
	if !reflect.DeepEqual(sol.Issues[0].Cycle, want) {
		t.Fatalf("cycle = %v, want %v", sol.Issues[0].Cycle, want)
	}
	// the cycle exists only under x:1
	if _, sol = solve(t, m, act("x:2")); !sol.OK() {
		t.Fatalf("no cycle under x:2, got %+v", sol.Issues)
	}
	// a key that depends on itself
	if _, sol = solve(t, model("A", "", def("a", "A", "", "A")), act("")); len(sol.Issues) != 1 || sol.Issues[0].Kind != solver.Cycle {
		t.Fatalf("self-dependency: %+v", sol.Issues)
	}
}

func TestUndeterminedSelectionIsReported(t *testing.T) {
	m := model("T", "", def("only", "T", "repo:prod"))
	_, sol := solve(t, m, act(""))
	if !sol.OK() || !reflect.DeepEqual(sol.Undetermined, []int32{0}) {
		t.Fatalf("issues=%v undetermined=%v", sol.Issues, sol.Undetermined)
	}
	if _, sol = solve(t, m, act("repo:prod")); len(sol.Undetermined) != 0 {
		t.Fatalf("a satisfied binding reported as undetermined: %v", sol.Undetermined)
	}
}

func TestCompileRejectsMalformedProblems(t *testing.T) {
	base := func() *solver.Problem {
		return &solver.Problem{Axes: []int32{2}, Keys: 2, IsSet: []bool{false, true}, Provided: []bool{false, false}, Fallback: []int32{solver.None, solver.None}}
	}
	bad := map[string]func(p *solver.Problem){
		"per-key slice length": func(p *solver.Problem) { p.IsSet = p.IsSet[:1] },
		"axis without choices": func(p *solver.Problem) { p.Axes[0] = 0 },
		"binding key":          func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 5}} },
		"tag axis":             func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 0, Tags: []solver.Point{{Axis: 3}}}} },
		"tag choice": func(p *solver.Problem) {
			p.Bindings = []solver.Binding{{Key: 0, Tags: []solver.Point{{Axis: 0, Choice: 2}}}}
		},
		"two tags on one axis": func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 0, Tags: []solver.Point{{0, 0}, {0, 1}}}} },
		"dependency":           func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 0, Deps: []int32{9}}} },
		"definition of a set":  func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 1, Kind: solver.Define}} },
		"mutator of a set":     func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 1, Kind: solver.Mutate}} },
		"element of a non-set": func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 0, Kind: solver.Element}} },
		"weak element without target": func(p *solver.Problem) {
			p.Bindings = []solver.Binding{{Key: 1, Kind: solver.WeakElement}}
		},
		"weak element with two targets": func(p *solver.Problem) {
			p.Bindings = []solver.Binding{{Key: 1, Kind: solver.WeakElement, Deps: []int32{0, 1}}}
		},
		"root":                    func(p *solver.Problem) { p.Roots = []int32{2} },
		"fallback to itself":      func(p *solver.Problem) { p.Fallback[0] = 0 },
		"fallback out of range":   func(p *solver.Problem) { p.Fallback[0] = 7 },
		"unknown kind of binding": func(p *solver.Problem) { p.Bindings = []solver.Binding{{Key: 0, Kind: 9}} },
	}
	if _, err := solver.Compile(base()); err != nil {
		t.Fatalf("the base problem is valid: %v", err)
	}
	for name, mod := range bad {
		p := base()
		mod(p)
		if _, err := solver.Compile(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c, _ := solver.Compile(base())
	for name, a := range map[string]solver.Activation{"too short": {}, "choice out of range": {2}, "negative": {-2}} {
		if _, err := c.Solve(a); err == nil {
			t.Errorf("activation %s: accepted", name)
		}
	}
}

// Order lists every key after its dependencies, and solving twice gives the same solution.
func TestOrderIsTopologicalAndDeterministic(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 3000; i++ {
		m := conformance.Generate(r, fmt.Sprintf("m%d", i), conformance.GenOptions{Sets: true, Mutators: true, MaxKeys: 10, MaxAxes: 4})
		tr, err := m.Translate()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range m.Activations(false) {
			sa, _ := tr.Activation(a)
			sol, _ := tr.Compiled.Solve(sa)
			again, _ := tr.Compiled.Solve(sa)
			if !reflect.DeepEqual(sol, again) {
				t.Fatalf("model %d: two runs differ", i)
			}
			if !sol.OK() {
				continue
			}
			pos := map[int32]int{}
			for j, k := range sol.Order {
				pos[k] = j
			}
			for _, k := range sol.Order {
				var deps []int32
				if d := sol.Def[k]; d != solver.None {
					deps = append(deps, tr.Problem.Bindings[d].Deps...)
				}
				for _, b := range append(append([]int32(nil), sol.Mutators[k]...), sol.Members[k]...) {
					deps = append(deps, tr.Problem.Bindings[b].Deps...)
				}
				for _, d := range deps {
					if p, ok := pos[d]; !ok || p >= pos[k] {
						t.Fatalf("model %d under {%s}: %s is ordered before its dependency %s\n%s", i, a, tr.Keys[k], tr.Keys[d], m.Protocol(nil, nil))
					}
				}
			}
		}
	}
}

// A plan that succeeds under a partial activation survives every completion of it: no key gets
// another binding and nothing new is reached. The only possible change is that a definition which
// was the sole candidate while one of its axes was unset disappears.
func TestCompletionsPreserveASuccessfulPlan(t *testing.T) {
	r := rand.New(rand.NewSource(99))
	var checked, identical, shrunk int
	for i := 0; i < 4000; i++ {
		m := conformance.Generate(r, fmt.Sprintf("m%d", i), conformance.GenOptions{Sets: true, Mutators: true})
		tr, err := m.Translate()
		if err != nil {
			t.Fatal(err)
		}
		complete := m.Activations(false)
		for _, a := range m.Activations(true) {
			if len(a) == len(m.Axes) {
				continue
			}
			sa, _ := tr.Activation(a)
			base, _ := tr.Compiled.Solve(sa)
			if !base.OK() {
				continue
			}
			for _, c := range complete {
				extends := true
				for ax, v := range a {
					extends = extends && c[ax] == v
				}
				if !extends {
					continue
				}
				checked++
				sc, _ := tr.Activation(c)
				got, _ := tr.Compiled.Solve(sc)
				same := true
				for _, is := range got.Issues {
					// the only admissible change: a key lost its sole, undetermined definition
					if is.Kind != solver.Missing || base.Def[is.Key] == solver.None || !containsInt(base.Undetermined, base.Def[is.Key]) {
						t.Fatalf("model %d: the plan under {%s} succeeds, under {%s} there is %s for %s\n%s", i, a, c, is.Kind, tr.Keys[is.Key], m.Protocol(nil, nil))
					}
					same = false
				}
				for k := range got.Status {
					if got.Status[k] != solver.Bound {
						continue
					}
					if base.Status[k] != solver.Bound || got.Def[k] != base.Def[k] ||
						!reflect.DeepEqual(got.Mutators[k], base.Mutators[k]) || !reflect.DeepEqual(got.Members[k], base.Members[k]) {
						t.Fatalf("model %d: key %s is resolved differently under {%s} and under its completion {%s}\n%s", i, tr.Keys[k], a, c, m.Protocol(nil, nil))
					}
				}
				if same {
					identical++
				} else {
					shrunk++
				}
			}
		}
	}
	if checked < 5000 || shrunk == 0 {
		t.Fatalf("the test lost its subject: %d pairs checked, %d with a lost binding", checked, shrunk)
	}
	t.Logf("%d (successful partial plan, completion) pairs: %d identical, %d lost a definition that was selected with an unset axis", checked, identical, shrunk)
}

func containsInt(xs []int32, x int32) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}
