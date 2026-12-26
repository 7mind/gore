package solver_test

import (
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/7mind/gore/internal/conformance"
	"github.com/7mind/gore/internal/solver"
)

// ---- the oracle: plan under every complete permitted activation ----

type oracle struct {
	failing map[string]bool // complete permitted activations under which planning fails
	issues  map[string]bool // "kind/key/bindings" of the issues that are not cycles
	cycles  bool
	used    []bool
	reached []bool
	unused  []int32
	space   int // complete permitted activations
}

func actKey(a solver.Activation) string { return fmt.Sprint([]int32(a)) }

func excluded(ex [][]solver.Point, a solver.Activation) bool {
	for _, conj := range ex {
		if st, _ := solver.Eval(conj, a); st == solver.Satisfied {
			return true
		}
	}
	return false
}

// complete enumerates the complete activations of a problem.
func complete(p *solver.Problem) []solver.Activation {
	acts := []solver.Activation{make(solver.Activation, len(p.Axes))}
	for axis, n := range p.Axes {
		var next []solver.Activation
		for _, a := range acts {
			for ch := int32(0); ch < n; ch++ {
				b := append(solver.Activation(nil), a...)
				b[axis] = ch
				next = append(next, b)
			}
		}
		acts = next
	}
	return acts
}

func issueKey(is solver.Issue) string {
	return fmt.Sprint(is.Kind, "/", is.Key, "/", is.Bindings)
}

func exhaustive(t *testing.T, c *solver.Compiled, ex [][]solver.Point) *oracle {
	t.Helper()
	p := c.Problem()
	o := &oracle{failing: map[string]bool{}, issues: map[string]bool{}, used: make([]bool, len(p.Bindings)), reached: make([]bool, p.Keys)}
	for _, a := range complete(p) {
		if excluded(ex, a) {
			continue
		}
		o.space++
		sol, err := c.Solve(a)
		if err != nil {
			t.Fatal(err)
		}
		if !sol.OK() {
			o.failing[actKey(a)] = true
		}
		for _, is := range sol.Issues {
			if is.Kind == solver.Cycle {
				o.cycles = true
			} else {
				o.issues[issueKey(is)] = true
			}
		}
		for k := 0; k < p.Keys; k++ {
			if sol.Status[k] != solver.Unreached {
				o.reached[k] = true
			}
			if sol.Status[k] != solver.Bound {
				continue
			}
			if d := sol.Def[k]; d != solver.None {
				o.used[d] = true
			}
			for _, b := range append(append([]int32(nil), sol.Mutators[k]...), sol.Members[k]...) {
				o.used[b] = true
			}
		}
	}
	// never selected, although the key is reached and the tags hold somewhere that is permitted
	for i, b := range p.Bindings {
		if b.Kind == solver.WeakElement || !o.reached[b.Key] || o.used[i] {
			continue
		}
		for _, a := range complete(p) {
			if st, _ := solver.Eval(b.Tags, a); st == solver.Satisfied && !excluded(ex, a) {
				o.unused = append(o.unused, int32(i))
				break
			}
		}
	}
	return o
}

func covers(general, specific solver.Activation) bool {
	for axis, ch := range general {
		if ch != solver.Unset && ch != specific[axis] {
			return false
		}
	}
	return true
}

// realCycle checks that the keys depend on each other in a circle under a solution.
func realCycle(c *solver.Compiled, sol *solver.Solution, keys []int32) bool {
	p := c.Problem()
	for i, k := range keys {
		next := keys[(i+1)%len(keys)]
		if sol.Status[k] != solver.Bound && sol.Status[k] != solver.Delegated {
			return false
		}
		found := sol.Status[k] == solver.Delegated && p.Fallback[k] == next
		selected := append(append([]int32(nil), sol.Mutators[k]...), sol.Members[k]...)
		if d := sol.Def[k]; d != solver.None {
			selected = append(selected, d)
		}
		for _, b := range selected {
			for _, d := range p.Bindings[b].Deps {
				found = found || d == next
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// compare verifies a problem and checks the verdict against the oracle. It returns the verdict.
func compare(t *testing.T, what string, c *solver.Compiled, ex [][]solver.Point) *solver.Verdict {
	t.Helper()
	p := c.Problem()
	var all []solver.Finding
	v, err := c.Verify(solver.VerifyOptions{Excluded: ex, OnFinding: func(f solver.Finding) { all = append(all, f) }})
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	o := exhaustive(t, c, ex)
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf("%s: %s\nproblem: %+v\nexcluded: %v", what, fmt.Sprintf(format, args...), *p, ex)
	}
	if v.Incomplete {
		fail("incomplete after %d pairs", v.Examined)
	}
	if v.OK() != (len(o.failing) == 0) {
		fail("verdict OK=%v, but %d of %d permitted activations fail", v.OK(), len(o.failing), o.space)
	}

	// every finding is true: wherever its cube is permitted, planning fails with that issue
	solutions := map[string]*solver.Solution{}
	covered := map[string]bool{}
	for _, f := range all {
		if !f.Example.Complete() || excluded(ex, f.Example) || !covers(f.Cube, f.Example) {
			fail("finding %+v: the example is not a complete permitted activation inside the cube", f)
		}
		for _, a := range complete(p) {
			if excluded(ex, a) || !covers(f.Cube, a) {
				continue
			}
			covered[actKey(a)] = true
			sol := solutions[actKey(a)]
			if sol == nil {
				sol, _ = c.Solve(a)
				solutions[actKey(a)] = sol
			}
			found := false
			for _, is := range sol.Issues {
				switch {
				case f.Kind == solver.Cycle:
					found = found || (is.Kind == solver.Cycle && realCycle(c, sol, f.Cycle))
				default:
					found = found || issueKey(is) == issueKey(f.Issue)
				}
			}
			if !found {
				fail("finding %+v does not hold under %v: planning reports %+v", f, a, sol.Issues)
			}
		}
	}
	// and nothing is missed: every failing activation is inside the cube of a finding
	for a := range o.failing {
		if !covered[a] {
			fail("planning fails under %s, no finding covers it (findings: %+v)", a, all)
		}
	}
	// the reported findings are the distinct issues
	reported := map[string]bool{}
	cycles := false
	for _, f := range v.Findings {
		if f.Kind == solver.Cycle {
			cycles = true
			continue
		}
		if reported[issueKey(f.Issue)] {
			fail("the issue %s is reported twice", issueKey(f.Issue))
		}
		reported[issueKey(f.Issue)] = true
	}
	if len(reported) != len(o.issues) || cycles != o.cycles {
		fail("reported issues %v (cycles: %v), planning shows %v (cycles: %v)", reported, cycles, o.issues, o.cycles)
	}
	for is := range o.issues {
		if !reported[is] {
			fail("the issue %s is not reported", is)
		}
	}
	// which bindings are ever selected, which keys are ever reached
	for b := range o.used {
		if v.Used[b] != o.used[b] {
			fail("binding %d: used=%v, planning says %v", b, v.Used[b], o.used[b])
		}
	}
	for k := range o.reached {
		if v.Reached[k] != o.reached[k] {
			fail("key %d: reached=%v, planning says %v", k, v.Reached[k], o.reached[k])
		}
	}
	if fmt.Sprint(v.Unused) != fmt.Sprint(o.unused) {
		fail("unused bindings %v, planning says %v", v.Unused, o.unused)
	}
	// a finding counts the partial activations under which it was made
	regions := 0
	for _, f := range v.Findings {
		regions += f.Regions
	}
	if regions != len(all) {
		fail("%d findings were made, the reported ones count %d", len(all), regions)
	}
	return v
}

// ---- random problems ----

type shape struct {
	cycles    bool // dependencies in any direction, also on the key itself
	sets      bool
	mutators  bool
	outside   bool // provided keys and fallbacks
	maxKeys   int
	maxAxes   int
	exclusion int // 0 none, 1 independent conjunctions, 2 conjunctions that forbid a region only together
}

func randomProblem(r *rand.Rand, s shape) *solver.Problem {
	p := &solver.Problem{}
	for i := 0; i < 1+r.Intn(s.maxAxes); i++ {
		p.Axes = append(p.Axes, int32(2+r.Intn(2)))
	}
	p.Keys = 2 + r.Intn(s.maxKeys-1)
	p.IsSet = make([]bool, p.Keys)
	p.Provided = make([]bool, p.Keys)
	p.Fallback = make([]int32, p.Keys)
	tags := func(prob float64) []solver.Point {
		var ts []solver.Point
		for axis, n := range p.Axes {
			if r.Float64() < prob {
				ts = append(ts, solver.Point{Axis: int32(axis), Choice: int32(r.Intn(int(n)))})
			}
		}
		return ts
	}
	deps := func(k int) []int32 {
		var ds []int32
		for d := 0; d < p.Keys; d++ {
			switch {
			case d > k && r.Float64() < 0.35:
				ds = append(ds, int32(d))
			case s.cycles && d < k && r.Float64() < 0.12:
				ds = append(ds, int32(d))
			case s.cycles && d == k && r.Float64() < 0.03:
				ds = append(ds, int32(d))
			}
		}
		return ds
	}
	for k := 0; k < p.Keys; k++ {
		p.Fallback[k] = solver.None
		key := int32(k)
		switch {
		case s.sets && r.Float64() < 0.25:
			p.IsSet[k] = true
			for e := r.Intn(4); e > 0; e-- {
				b := solver.Binding{Key: key, Kind: solver.Element, Tags: tags(0.35), Deps: deps(k)}
				if len(b.Deps) == 1 && r.Intn(2) == 0 {
					b.Kind = solver.WeakElement
				}
				p.Bindings = append(p.Bindings, b)
			}
		default:
			for d := r.Intn(4); d > 0; d-- {
				p.Bindings = append(p.Bindings, solver.Binding{Key: key, Kind: solver.Define, Tags: tags(0.45), Deps: deps(k)})
			}
			if s.mutators && r.Float64() < 0.3 {
				for m := 1 + r.Intn(2); m > 0; m-- {
					// a mutator does not list the key it mutates
					var ds []int32
					for _, d := range deps(k) {
						if d != key {
							ds = append(ds, d)
						}
					}
					p.Bindings = append(p.Bindings, solver.Binding{Key: key, Kind: solver.Mutate, Tags: tags(0.3), Deps: ds})
				}
			}
			if s.outside {
				switch x := r.Float64(); {
				case x < 0.15:
					p.Provided[k] = true
				case x < 0.3 && p.Keys > 1:
					f := r.Intn(p.Keys - 1)
					if f >= k {
						f++
					}
					if s.cycles || f > k {
						p.Fallback[k] = int32(f)
					}
				}
			}
		}
	}
	p.Roots = []int32{0}
	if r.Float64() < 0.3 {
		p.Roots = append(p.Roots, 1)
	}
	return p
}

func randomExclusions(r *rand.Rand, p *solver.Problem, mode int) [][]solver.Point {
	point := func(axis int) solver.Point {
		return solver.Point{Axis: int32(axis), Choice: int32(r.Intn(int(p.Axes[axis])))}
	}
	var ex [][]solver.Point
	independent := func() {
		for n := r.Intn(3); n > 0; n-- {
			var conj []solver.Point
			for axis := range p.Axes {
				if r.Float64() < 0.5 {
					conj = append(conj, point(axis))
				}
			}
			if len(conj) > 0 {
				ex = append(ex, conj)
			}
		}
	}
	switch mode {
	case 1:
		independent()
	case 2:
		// one conjunction per choice of a pivot axis, all with the same other points: together
		// they forbid a region that none of them forbids alone
		if len(p.Axes) < 2 {
			independent()
			break
		}
		pivot := r.Intn(len(p.Axes))
		var shared []solver.Point
		for axis := range p.Axes {
			if axis != pivot && r.Float64() < 0.5 {
				shared = append(shared, point(axis))
			}
		}
		for ch := int32(0); ch < p.Axes[pivot]; ch++ {
			if r.Float64() < 0.15 {
				continue // a hole now and then
			}
			ex = append(ex, append([]solver.Point{{Axis: int32(pivot), Choice: ch}}, shared...))
		}
		independent()
	}
	return ex
}

// TestVerifyAgreesWithExhaustivePlanning is the gate of the verifier: on random problems its
// verdict is compared with planning under every complete permitted activation. Every finding must
// hold wherever its cube is permitted, every failing activation must be inside the cube of a
// finding, and the bindings ever selected and the keys ever reached must be the same.
func TestVerifyAgreesWithExhaustivePlanning(t *testing.T) {
	shapes := []shape{
		{maxKeys: 6, maxAxes: 3},
		{sets: true, mutators: true, maxKeys: 6, maxAxes: 3},
		{sets: true, mutators: true, maxKeys: 6, maxAxes: 3, exclusion: 1},
		{sets: true, mutators: true, maxKeys: 6, maxAxes: 3, exclusion: 2},
		{cycles: true, maxKeys: 5, maxAxes: 3},
		{cycles: true, sets: true, mutators: true, maxKeys: 6, maxAxes: 3, exclusion: 1},
		{cycles: true, sets: true, mutators: true, outside: true, maxKeys: 7, maxAxes: 4, exclusion: 2},
		{sets: true, mutators: true, outside: true, maxKeys: 8, maxAxes: 4, exclusion: 1},
	}
	const n = 40000
	r := rand.New(rand.NewSource(20261206))
	var failing, withCycles, withExclusions, unused int
	for i := 0; i < n; i++ {
		s := shapes[i%len(shapes)]
		p := randomProblem(r, s)
		c, err := solver.Compile(p)
		if err != nil {
			t.Fatalf("problem %d: %v", i, err)
		}
		ex := randomExclusions(r, p, s.exclusion)
		v := compare(t, fmt.Sprintf("problem %d", i), c, ex)
		if !v.OK() {
			failing++
		}
		for _, f := range v.Findings {
			if f.Kind == solver.Cycle {
				withCycles++
				break
			}
		}
		if len(ex) > 0 {
			withExclusions++
		}
		if len(v.Unused) > 0 {
			unused++
		}
	}
	t.Logf("%d problems: %d fail verification, %d with a realisable cycle, %d with exclusions, %d with a binding that is never selected", n, failing, withCycles, withExclusions, unused)
	if failing < n/4 || failing > n*9/10 || withCycles < n/100 || unused < n/20 {
		t.Fatal("the test lost its subject")
	}
}

// ---- hand-written cases ----

func verifyModel(t *testing.T, m *conformance.Model, exclusions ...string) (*conformance.Translation, *solver.Verdict) {
	t.Helper()
	tr, err := m.Translate()
	if err != nil {
		t.Fatal(err)
	}
	var ex [][]solver.Point
	for _, e := range exclusions {
		var conj []solver.Point
		for _, p := range pts(e) {
			axis := int32(sort.SearchStrings(tr.Axes, p.Axis))
			conj = append(conj, solver.Point{Axis: axis, Choice: int32(sort.SearchStrings(m.Axes[p.Axis], p.Value))})
		}
		ex = append(ex, conj)
	}
	return tr, compare(t, m.ID, tr.Compiled, ex)
}

func unusedIDs(m *conformance.Model, tr *conformance.Translation, v *solver.Verdict) string {
	var ids []string
	for _, b := range v.Unused {
		ids = append(ids, m.Binds[b].ID)
	}
	sort.Strings(ids)
	return strings.Join(ids, " ")
}

// Transcribed from upstream PlanVerifierTest at izumi 27fc6cf7. The last column is what the
// upstream verifier answers. Where it fails a module because a binding can never be selected
// (ShadowedActivation), every complete activation still plans: here that is the list of unused
// bindings, not a failure. Where it fails with UnsaturatedAxis, the bindings in question are
// unreachable under every activation, and are unused here. A binding that is only ever part of a
// conflict is never selected either, so it is unused as well.
func TestUpstreamVerifierExpectations(t *testing.T) {
	f1 := func(more ...conformance.Bind) []conformance.Bind {
		return append([]conformance.Bind{def("A", "F1", "a1:a"), def("B", "F1", "a1:b", "F2")}, more...)
	}
	for _, tc := range []struct {
		name     string
		m        *conformance.Model
		ok       bool
		unused   string
		upstream string
	}{
		{"simple axis", model("F1", "", f1(def("C", "F2", "a2:c"), def("D", "F2", "a2:d"))...), true, "", "passes"},
		{"axis fork that mentions the only applicable axis", model("F1", "", f1(def("C", "F2", "a1:b a2:c"), def("D", "F2", "a1:b a2:d"))...), true, "", "passes"},
		{"only choice along the only applicable axis", model("F1", "", f1(def("C", "F2", "a1:b"))...), true, "", "passes"},
		{"axis fork with inapplicable axes", model("F1", "", f1(def("C", "F2", "a1:a a2:c"), def("D", "F2", "a1:a a2:d"))...), false, "C D", "UnsaturatedAxis"},
		{"only choice along inapplicable axis", model("F1", "", f1(def("C", "F2", "a1:a"))...), false, "C", "UnsaturatedAxis"},
		{"missing import only for ImplB", model("F1", "", f1()...), false, "", "MissingImport"},
		{"conflicting activations", model("F1", "", def("1", "F1", "a1:a"), def("2", "F1", "a1:b"), def("3", "F1", "a2:c"), def("4", "F1", "a2:d")), false, "1 2 3 4", "UnsolvableConflict"},
		{"axis-less unsolvable conflicts", model("F1", "", def("1", "F1", ""), def("2", "F1", "")), false, "1 2", "DuplicateActivations"},
		{"less-specific activations", model("F1", "", def("A", "F1", "a1:a"), def("A2", "F1", "a1:a a2:c"), def("B", "F1", "a1:b", "F2"), def("C", "F2", "a2:c"), def("D", "F2", "a2:d")), true, "", "passes"},
		{"specificity activation chains", model("F1", "", def("A2", "F1", "a1:a"), def("A5", "F1", "a1:a a2:d"), def("A4", "F1", "a1:a a2:c a3:f"),
			def("B", "F1", "a1:b a2:c", "F2"), def("A6", "F1", "a1:b a2:d"), def("CE", "F2", "a2:c a3:e"), def("C", "F2", "a2:c")), true, "", "passes"},
		{"shadowed activations", model("F1", "", def("A", "F1", "a1:a"), def("A2", "F1", "a1:a a2:c"), def("A3", "F1", "a1:a a2:d"), def("A4", "F1", "a1:b")), true, "A", "ShadowedActivation"},
		{"shadowed defaults", model("F1", "", def("A", "F1", ""), def("A2", "F1", "a1:a"), def("A3", "F1", "a1:b")), true, "A", "ShadowedActivation"},
		{"shadowed activations in specificity chains", model("F1", "", def("A", "F1", "a1:a"), def("A5", "F1", "a1:a a2:d"), def("A2", "F1", "a1:a a2:c"),
			def("A3", "F1", "a1:a a2:c a3:e"), def("A4", "F1", "a1:a a2:c a3:f"), def("A6", "F1", "a1:b")), true, "A A2", "ShadowedActivation, twice"},
	} {
		tr, v := verifyModel(t, tc.m)
		if v.OK() != tc.ok {
			t.Errorf("%s: OK=%v, want %v (upstream: %s); findings %+v", tc.name, v.OK(), tc.ok, tc.upstream, v.Findings)
		}
		if got := unusedIDs(tc.m, tr, v); got != tc.unused {
			t.Errorf("%s: unused %q, want %q (upstream: %s)", tc.name, got, tc.unused, tc.upstream)
		}
	}
}

// The choices of an axis are declared, not inferred from the tags. An untagged default beside a
// binding for repo:prod is selected under every other choice of repo, if there is one.
func TestDeclaredChoicesKeepADefaultAlive(t *testing.T) {
	m := model("T", "", def("I0", "T", ""), def("I1", "T", "repo:prod"))
	if tr, v := verifyModel(t, m); !v.OK() || unusedIDs(m, tr, v) != "I0" {
		t.Fatalf("with prod as the only choice the default is never selected: %+v", v)
	}
	declare(m, "repo", "dummy")
	if tr, v := verifyModel(t, m); !v.OK() || unusedIDs(m, tr, v) != "" {
		t.Fatalf("with a second choice the default is selected: %+v", v)
	}
	// with dummy excluded the default is unused again; with prod excluded the binding for prod
	// could not apply anyway, which is not worth a report
	if tr, v := verifyModel(t, m, "repo:dummy"); unusedIDs(m, tr, v) != "I0" {
		t.Fatalf("dummy excluded: unused %q", unusedIDs(m, tr, v))
	}
	if tr, v := verifyModel(t, m, "repo:prod"); !v.OK() || unusedIDs(m, tr, v) != "" {
		t.Fatalf("prod excluded: unused %q", unusedIDs(m, tr, v))
	}
	// a binding of a key that the roots never reach is not unused: it is not looked at
	far := model("T", "", def("t", "T", ""), def("u", "U", ""), def("w", "W", "repo:prod", "U"))
	if tr, v := verifyModel(t, far); !v.OK() || unusedIDs(far, tr, v) != "" {
		t.Fatalf("bindings out of reach were reported: %s", unusedIDs(far, tr, v))
	}
}

// The two holes of the upstream verifier that docs/activation-semantics.md describes: a product of
// two axes that is not covered, although each axis taken alone is.
func TestHolesAcrossTwoAxesAreFound(t *testing.T) {
	m := model("K", "", def("b10", "K", "x0:v1 x1:v0"), def("b11", "K", "x0:v0 x1:v1"))
	tr, v := verifyModel(t, m)
	// one issue, found in both uncovered corners
	if v.OK() || len(v.Findings) != 1 || v.Findings[0].Kind != solver.Missing || v.Findings[0].Regions != 2 {
		t.Fatalf("findings = %+v", v.Findings)
	}
	// the counterexample is one of the two uncovered corners
	ex := v.Findings[0].Example
	if ex[0] != ex[1] {
		t.Fatalf("counterexample %v on axes %v", ex, tr.Axes)
	}
}

// A region that only several exclusions forbid together must not count as examined: the same part
// of the graph is reached again where it is permitted, and fails there. Random problems rarely
// have this shape.
func TestJointlyExcludedRegion(t *testing.T) {
	m := model("R", "",
		def("r0", "R", "s:v0", "K"), def("r1", "R", "s:v1", "K"),
		def("k1", "K", "q:v1"), // nothing for q:v0
		def("y", "Y", "q:v0"), def("z0", "Z", "p:v0"), def("z1", "Z", "p:v1"),
	)
	_, v := verifyModel(t, m, "p:v0 s:v0 q:v0", "p:v1 s:v0 q:v0")
	if v.OK() || len(v.Findings) != 1 || v.Findings[0].Kind != solver.Missing {
		t.Fatalf("the failure under s:v1 q:v0 was missed: %+v", v)
	}
	// with the other half forbidden as well, nothing fails
	if _, v := verifyModel(t, m, "p:v0 s:v0 q:v0", "p:v1 s:v0 q:v0", "s:v1 q:v0"); !v.OK() {
		t.Fatalf("findings = %+v", v.Findings)
	}
}

// A cycle among the possible dependencies is a failure only if some activation selects all its
// edges at once.
func TestCyclesMustBeRealisable(t *testing.T) {
	// x depends on y under prod only, y depends on x always: a cycle under prod
	real := model("Y", "", def("xp", "X", "repo:prod", "Y"), def("xd", "X", "repo:dummy"), def("y", "Y", "", "X"))
	tr, v := verifyModel(t, real)
	if len(v.Findings) != 1 || v.Findings[0].Kind != solver.Cycle || len(v.Findings[0].Cycle) != 2 {
		t.Fatalf("findings = %+v", v.Findings)
	}
	prod := int32(sort.SearchStrings(real.Axes["repo"], "prod"))
	if f := v.Findings[0]; f.Cube[0] != prod || f.Example[0] != prod {
		t.Fatalf("the cycle is under repo:prod, found under %v (axes %v)", f.Cube, tr.Axes)
	}
	if _, v := verifyModel(t, real, "repo:prod"); !v.OK() {
		t.Fatalf("with prod excluded nothing fails: %+v", v.Findings)
	}
	// x depends on y under prod, y on x under dummy: no activation has both edges
	never := model("X", "", def("xp", "X", "repo:prod", "Y"), def("xd", "X", "repo:dummy"), def("yd", "Y", "repo:dummy", "X"), def("yp", "Y", "repo:prod"))
	if _, v := verifyModel(t, never); !v.OK() {
		t.Fatalf("a cycle that no activation selects was reported: %+v", v.Findings)
	}
	// a key that depends on itself
	self := model("S", "", def("s", "S", "", "S"))
	if _, v := verifyModel(t, self); len(v.Findings) != 1 || len(v.Findings[0].Cycle) != 1 {
		t.Fatalf("findings = %+v", v.Findings)
	}
	// One cycle met from different sides is one finding. Under r:a the walk goes K, Y, X and closes
	// the cycle of X and Y at Y; under r:b it goes K, X, Y and closes it at X.
	sides := model("K", "", def("ka", "K", "r:a", "Y"), def("kb", "K", "r:b", "X"), def("x", "X", "", "Y"), def("y", "Y", "", "X", "K"))
	_, v = verifyModel(t, sides)
	var cycles []string
	for _, f := range v.Findings {
		cycles = append(cycles, fmt.Sprint(f.Cycle))
	}
	sort.Strings(cycles)
	// keys by first mention: K=0, Y=1, X=2; the cycles are {K,Y}, {K,X,Y} and {Y,X}
	if strings.Join(cycles, " ") != "[0 1] [0 2 1] [1 2]" {
		t.Fatalf("cycles = %v", cycles)
	}
}

func TestVerifyOptions(t *testing.T) {
	m := model("K", "", def("a", "K", "x:v0"), def("b", "K", "x:v1"))
	tr, err := m.Translate()
	if err != nil {
		t.Fatal(err)
	}
	c := tr.Compiled
	for name, o := range map[string]solver.VerifyOptions{
		"is empty":               {Excluded: [][]solver.Point{{}}},
		"invalid point":          {Excluded: [][]solver.Point{{{Axis: 0, Choice: 7}}}},
		"two points on axis":     {Excluded: [][]solver.Point{{{Axis: 0, Choice: 0}, {Axis: 0, Choice: 1}}}},
		"the budget is negative": {Budget: -1},
	} {
		if _, err := c.Verify(o); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// a budget that does not suffice: the verdict says so and is not a success
	v, err := c.Verify(solver.VerifyOptions{Budget: 1})
	if err != nil || !v.Incomplete || v.OK() || v.Examined != 1 {
		t.Fatalf("verdict = %+v, err = %v", v, err)
	}
	if v, _ := c.Verify(solver.VerifyOptions{Budget: 3}); v.Incomplete || !v.OK() || v.Examined != 3 {
		t.Fatalf("three pairs suffice: %+v", v)
	}
	// the same problem gives the same verdict
	a, _ := c.Verify(solver.VerifyOptions{})
	b, _ := c.Verify(solver.VerifyOptions{})
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatal("two runs differ")
	}
}

// ---- size ----

// layered builds a problem in which every key has a binding under every activation, so that
// nothing lets verification stop early. A third of the keys fork on one axis.
func layered(r *rand.Rand, keys, axes, choices int) *solver.Problem {
	p := &solver.Problem{Keys: keys, IsSet: make([]bool, keys), Provided: make([]bool, keys), Fallback: make([]int32, keys), Roots: []int32{0}}
	for a := 0; a < axes; a++ {
		p.Axes = append(p.Axes, int32(choices))
	}
	for k := 0; k < keys; k++ {
		p.Fallback[k] = solver.None
		deps := func() []int32 {
			var ds []int32
			for j := 0; j < 2 && k+1 < keys; j++ {
				ds = append(ds, int32(k+1+r.Intn(min(keys-k-1, 40))))
			}
			return ds
		}
		if r.Float64() < 0.3 {
			axis := int32(r.Intn(axes))
			for ch := 0; ch < choices; ch++ {
				p.Bindings = append(p.Bindings, solver.Binding{Key: int32(k), Tags: []solver.Point{{Axis: axis, Choice: int32(ch)}}, Deps: deps()})
			}
		} else {
			p.Bindings = append(p.Bindings, solver.Binding{Key: int32(k), Deps: deps()})
		}
	}
	return p
}

// TestVerifyScale verifies problems whose activation spaces are far too large to enumerate. The
// number of pairs examined is fixed by the seed; it grows if partial activations that a more
// general one covers are no longer dropped.
func TestVerifyScale(t *testing.T) {
	for _, s := range []struct {
		keys, axes, choices int
		pairs               int
		limit               time.Duration
	}{
		{2000, 8, 3, 16827, 5 * time.Second},       // 6,561 activations
		{5000, 16, 2, 30772, 10 * time.Second},     // 65,536
		{20000, 20, 3, 1104113, 300 * time.Second}, // 3.5e9
	} {
		if (testing.Short() || raceDetector) && s.keys > 5000 {
			continue
		}
		c, err := solver.Compile(layered(rand.New(rand.NewSource(1)), s.keys, s.axes, s.choices))
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		v, err := c.Verify(solver.VerifyOptions{})
		took := time.Since(start)
		if err != nil || !v.OK() {
			t.Fatalf("keys=%d: verdict %+v, err %v", s.keys, v.Findings, err)
		}
		t.Logf("keys=%d bindings=%d axes=%d x %d: %d pairs examined in %v", s.keys, len(c.Problem().Bindings), s.axes, s.choices, v.Examined, took.Round(time.Millisecond))
		if v.Examined != s.pairs {
			t.Errorf("keys=%d: %d pairs examined, %d expected", s.keys, v.Examined, s.pairs)
		}
		if took > s.limit && !raceDetector {
			t.Errorf("keys=%d took %v, more than %v", s.keys, took, s.limit)
		}
	}
}

// FuzzVerify compares the verifier with exhaustive planning on problems that the fuzzer shapes:
// it chooses the seed of the generator and which features the problem has.
//
//	go test -fuzz FuzzVerify -fuzztime 1m ./internal/solver/
func FuzzVerify(f *testing.F) {
	for seed := int64(0); seed < 16; seed++ {
		f.Add(seed, uint16(seed*37))
	}
	f.Fuzz(func(t *testing.T, seed int64, bits uint16) {
		s := shape{
			cycles:    bits&1 != 0,
			sets:      bits&2 != 0,
			mutators:  bits&4 != 0,
			outside:   bits&8 != 0,
			maxKeys:   3 + int(bits>>4&7),
			maxAxes:   1 + int(bits>>7&3),
			exclusion: int(bits>>9) % 3,
		}
		r := rand.New(rand.NewSource(seed))
		p := randomProblem(r, s)
		c, err := solver.Compile(p)
		if err != nil {
			t.Fatal(err)
		}
		compare(t, fmt.Sprintf("seed %d, shape %+v", seed, s), c, randomExclusions(r, p, s.exclusion))
	})
}
