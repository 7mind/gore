package distage

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/7mind/gore/internal/conformance"
)

var sceneAxis = DefineAxis("scene", "managed", "provided")

// ---- an application with three axes ----

type DBConfig struct{ url string }
type DB struct{ cfg DBConfig }
type Orders struct {
	repo Repository
}

func verifiedApp(t *testing.T) Module {
	return ModuleOf(
		Make[Repository]().Tagged(repoAxis.Is("prod")).From(func(db *DB) Repository { t.Error("ran"); return nil }),
		Make[Repository]().Tagged(repoAxis.Is("dummy")).From(func() Repository { t.Error("ran"); return nil }),
		Make[*DB]().From(func(cfg DBConfig) *DB { t.Error("ran"); return nil }),
		// the configuration of the database exists only where the scene is managed
		Make[DBConfig]().Tagged(sceneAxis.Is("managed")).From(func() DBConfig { t.Error("ran"); return DBConfig{} }),
		Make[*Orders]().From(func(r Repository, l *Logger) *Orders { t.Error("ran"); return nil }),
		Make[*Logger]().Tagged(worldAxis.Is("real")).From(never[*Logger](t)),
		Make[*Logger]().Tagged(worldAxis.Is("mock")).From(never[*Logger](t)),
	)
}

func TestVerifyFindsAnActivationDependentFailure(t *testing.T) {
	app := verifiedApp(t)
	inj := NewInjector()
	report := inj.Verify(app, Roots(KeyOf[*Orders]()))
	if report.OK() || report.Invalid != nil || report.Incomplete || len(report.Failures) != 1 || len(report.Unused) != 0 {
		t.Fatalf("report:\n%s", report)
	}
	f := report.Failures[0]
	if f.Kind != MissingBinding || f.Key != KeyOf[DBConfig]() || f.Under.String() != "repo:prod, scene:provided" {
		t.Fatalf("failure = %+v", f)
	}
	if keysString(f.Path, " > ") != "*distage.Orders > distage.Repository > *distage.DB > distage.DBConfig" {
		t.Fatalf("path = %v", f.Path)
	}
	// the counterexample is complete, and planning under it fails in the way the report says
	if len(f.Counterexample.Choices()) != 3 || !strings.Contains(f.Counterexample.String(), "repo:prod, scene:provided") {
		t.Fatalf("counterexample = %s", f.Counterexample)
	}
	_, err := inj.Plan(app, f.Counterexample, KeyOf[*Orders]())
	var pe *PlanningError
	if !errors.As(err, &pe) || len(pe.Issues) != 1 || pe.Issues[0].Kind != MissingBinding || pe.Issues[0].Key != KeyOf[DBConfig]() {
		t.Fatalf("planning under the counterexample: %v", err)
	}

	text := report.String()
	for _, fragment := range []string{
		"verification failed: 1 failure, 0 unused bindings",
		"missing binding: distage.DBConfig\n    path: *distage.Orders -> distage.Repository -> *distage.DB -> distage.DBConfig\n    needed by:\n        make *distage.DB := gore.verifiedApp.func3(distage.DBConfig) *distage.DB (",
		"\n    under: repo:prod, scene:provided\n    counterexample: repo:prod, scene:provided, world:real",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("the report lacks %q:\n%s", fragment, text)
		}
	}
	var ve *VerificationError
	if err := report.Err(); !errors.As(err, &ve) || ve.Report != report || err.Error() != text {
		t.Errorf("Err() = %v", err)
	}

	// the combination is not one the application runs under: forbid it
	ok := inj.Verify(app, Roots(KeyOf[*Orders]()), Exclude(repoAxis.Is("prod"), sceneAxis.Is("provided")))
	if !ok.OK() || ok.Err() != nil || !strings.HasPrefix(ok.String(), "verification passed: every permitted activation gives a plan (") {
		t.Fatalf("with the exclusion:\n%s", ok)
	}
	// or the surroundings provide the configuration
	if r := inj.Verify(app, Roots(KeyOf[*Orders]()), Provided(KeyOf[DBConfig]())); !r.OK() {
		t.Fatalf("with the key provided:\n%s", r)
	}
	// a root that does not need the database is fine as it is
	if r := inj.Verify(app, Roots(KeyOf[*Logger]())); !r.OK() {
		t.Fatalf("another root:\n%s", r)
	}
	// forbidding one choice of an axis alone
	if r := inj.Verify(app, Roots(KeyOf[*Orders]()), Exclude(repoAxis.Is("prod"))); !r.OK() {
		t.Fatalf("without prod:\n%s", r)
	}
}

func TestVerifyWithAParentLocator(t *testing.T) {
	app := verifiedApp(t)
	parent := mustProduce(t, NewInjector(), ModuleOf(Make[DBConfig]().FromValue(DBConfig{url: "x"})), Activate(), KeyOf[DBConfig]())
	if r := NewInjector(Inherit(parent)).Verify(app, Roots(KeyOf[*Orders]())); !r.OK() {
		t.Fatalf("the parent has the configuration:\n%s", r)
	}
}

// Two bindings that cover each axis but not their product; the verifier of upstream distage
// 1.2.25 passes this module.
func TestVerifyFindsHolesAcrossTwoAxes(t *testing.T) {
	m := ModuleOf(
		Make[int]().Tagged(repoAxis.Is("prod"), worldAxis.Is("mock")).FromValue(1),
		Make[int]().Tagged(repoAxis.Is("dummy"), worldAxis.Is("real")).FromValue(2),
	)
	r := NewInjector().Verify(m, Roots(KeyOf[int]()))
	// one defect, in both uncovered corners; the first is the counterexample
	if len(r.Failures) != 1 || r.Failures[0].Kind != MissingBinding || r.Failures[0].Regions != 2 || r.Failures[0].Under.String() != "repo:prod, world:real" {
		t.Fatalf("report:\n%s", r)
	}
	if !strings.Contains(r.String(), "\n    under: repo:prod, world:real (and under 1 more)\n    counterexample: repo:prod, world:real") {
		t.Fatalf("report:\n%s", r)
	}
	// with one corner forbidden the other is the counterexample
	r = NewInjector().Verify(m, Roots(KeyOf[int]()), Exclude(repoAxis.Is("prod"), worldAxis.Is("real")))
	if len(r.Failures) != 1 || r.Failures[0].Regions != 1 || r.Failures[0].Counterexample.String() != "repo:dummy, world:mock" {
		t.Fatalf("report:\n%s", r)
	}
}

func TestVerifyUnusedBindings(t *testing.T) {
	prod, dummy := repoAxis.Is("prod"), repoAxis.Is("dummy")
	fallback := Make[int]().FromValue(0)
	fork := ModuleOf(Make[int]().Tagged(prod).FromValue(1), Make[int]().Tagged(dummy).FromValue(2))
	inj := NewInjector()

	// both choices of the axis have a binding of their own: the default is never selected
	r := inj.Verify(ModuleOf(fallback, fork), Roots(KeyOf[int]()))
	if r.OK() || len(r.Failures) != 0 || len(r.Unused) != 1 || len(r.Unused[0].Tags) != 0 {
		t.Fatalf("report:\n%s", r)
	}
	if text := r.String(); !strings.Contains(text, "verification failed: 0 failures, 1 unused binding\n\nnever selected under any permitted activation:\n    make int := value() int (") {
		t.Errorf("report:\n%s", text)
	}
	allowed := inj.Verify(ModuleOf(fallback, fork), Roots(KeyOf[int]()), AllowUnused())
	if !allowed.OK() || len(allowed.Unused) != 1 || !strings.Contains(allowed.String(), "verification passed") || !strings.Contains(allowed.String(), "never selected") {
		t.Fatalf("with AllowUnused:\n%s", allowed)
	}
	// The choices of an axis are those of its declaration. Beside a binding for prod alone the
	// default is what dummy gets; upstream, which infers the choices from the tags, calls it shadowed.
	if r := inj.Verify(ModuleOf(fallback, Make[int]().Tagged(prod).FromValue(1)), Roots(KeyOf[int]())); !r.OK() {
		t.Fatalf("a default beside one tagged binding:\n%s", r)
	}
	// with dummy forbidden the default is unused again
	if r := inj.Verify(ModuleOf(fallback, Make[int]().Tagged(prod).FromValue(1)), Roots(KeyOf[int]()), Exclude(dummy)); r.OK() || len(r.Unused) != 1 {
		t.Fatalf("with dummy excluded:\n%s", r)
	}
	// a binding whose condition is forbidden is not reported: it could not apply anyway
	if r := inj.Verify(fork, Roots(KeyOf[int]()), Exclude(prod)); !r.OK() || len(r.Unused) != 0 {
		t.Fatalf("with prod excluded:\n%s", r)
	}
	// a binding whose condition never holds where its key is needed is reported
	gated := ModuleOf(
		Make[string]().Tagged(prod).From(func(int) string { return "" }),
		Make[string]().Tagged(dummy).FromValue("d"),
		fork, Make[int]().Tagged(dummy, worldAxis.Is("mock")).FromValue(3),
	)
	if r := inj.Verify(gated, Roots(KeyOf[string]())); r.OK() || len(r.Unused) != 2 || tagString(r.Unused[0]) != "repo:dummy" || tagString(r.Unused[1]) != "repo:dummy, world:mock" {
		t.Fatalf("an int is needed under prod only:\n%s", r)
	}
	// a binding that a failure names is not listed a second time
	conflict := inj.Verify(ModuleOf(Make[int]().FromValue(1), Make[int]().FromValue(2)), Roots(KeyOf[int]()))
	if len(conflict.Failures) != 1 || conflict.Failures[0].Kind != ConflictingBindings || len(conflict.Failures[0].Bindings) != 2 || len(conflict.Unused) != 0 {
		t.Fatalf("report:\n%s", conflict)
	}
	// what the roots cannot need is not looked at
	if r := inj.Verify(ModuleOf(fork, Make[string]().FromValue("a"), Make[string]().FromValue("b")), Roots(KeyOf[int]())); !r.OK() {
		t.Fatalf("report:\n%s", r)
	}
}

func TestVerifyCycles(t *testing.T) {
	prod, dummy := repoAxis.Is("prod"), repoAxis.Is("dummy")
	x := func(tag Choice, deps ...string) Def {
		f := Fn0(never[string](t))
		for _, d := range deps {
			f = f.AddDependency(str(d))
		}
		return Make[string]().Named("x").Tagged(tag).From(f)
	}
	// x needs y under prod only, y always needs x
	real := ModuleOf(x(prod, "y"), x(dummy), bind(t, "y", "x"))
	r := NewInjector().Verify(real, Roots(str("y")))
	if len(r.Failures) != 1 {
		t.Fatalf("report:\n%s", r)
	}
	f := r.Failures[0]
	if f.Kind != DependencyCycle || len(f.Cycle) != 2 || len(f.Bindings) != 2 || f.Under.String() != "repo:prod" || f.Counterexample.String() != "repo:prod" {
		t.Fatalf("failure = %+v", f)
	}
	if !strings.Contains(r.String(), "dependency cycle: string@y\n    cycle: string@y -> string@x -> string@y\n") {
		t.Errorf("report:\n%s", r)
	}
	if ok := NewInjector().Verify(real, Roots(str("y")), Exclude(prod)); !ok.OK() {
		t.Fatalf("with prod excluded:\n%s", ok)
	}
	// x needs y under prod, y needs x under dummy: the edges exist, but never together
	never := ModuleOf(x(prod, "y"), x(dummy),
		Make[string]().Named("y").Tagged(dummy).From(Fn0(never[string](t)).AddDependency(str("x"))),
		Make[string]().Named("y").Tagged(prod).From(never[string](t)))
	if ok := NewInjector().Verify(never, Roots(str("x"), str("y"))); !ok.OK() {
		t.Fatalf("a cycle that no activation selects:\n%s", ok)
	}
	// with x as the only root, y is needed under prod only: its binding for dummy never applies
	if r := NewInjector().Verify(never, Roots(str("x"))); len(r.Failures) != 0 || len(r.Unused) != 1 || tagString(r.Unused[0]) != "repo:dummy" {
		t.Fatalf("report:\n%s", r)
	}
}

func TestVerifyRefusesFaultyInput(t *testing.T) {
	good := ModuleOf(Make[int]().Tagged(repoAxis.Is("prod")).FromValue(1), Make[int]().Tagged(repoAxis.Is("dummy")).FromValue(2))
	root := Roots(KeyOf[int]())
	other := DefineAxis("repo", "prod", "dummy", "staging")
	for name, options := range map[string][]VerifyOption{
		"needs at least one root":       {},
		"root 0: the key has no type":   {Roots(Key{})},
		"Exclude 0 has no choices":      {root, Exclude()},
		`"x" is not a choice`:           {root, Exclude(repoAxis.Is("x"))},
		"two choices of the axis":       {root, Exclude(repoAxis.Is("prod"), repoAxis.Is("dummy"))},
		"zero Choice":                   {root, Exclude(Choice{})},
		"Budget must be positive":       {root, Budget(0)},
		`the axis "repo" is declared`:   {root, Exclude(other.Is("staging"))},
		"Exclude 1: two choices of the": {root, Exclude(worldAxis.Is("mock")), Exclude(worldAxis.Is("mock"), worldAxis.Is("real"))},
	} {
		r := NewInjector().Verify(good, options...)
		if r.OK() || r.Invalid == nil || !strings.Contains(r.Invalid.Error(), name) || r.Err() != r.Invalid || !strings.HasPrefix(r.String(), "verification did not run: ") {
			t.Errorf("%s: report: %s", name, r)
		}
	}
	// mistakes in definitions, wherever they are
	faulty := ModuleOf(good, Make[string]().From(42))
	r := NewInjector().Verify(faulty, root)
	var de *DefinitionError
	if r.OK() || !errors.As(r.Err(), &de) {
		t.Errorf("report: %s", r)
	}
	// the same choice twice in an exclusion is one choice
	if r := NewInjector().Verify(good, root, Exclude(repoAxis.Is("prod"), repoAxis.Is("prod"))); !r.OK() {
		t.Errorf("report: %s", r)
	}
}

func TestVerifyBudget(t *testing.T) {
	app := verifiedApp(t)
	r := NewInjector().Verify(app, Roots(KeyOf[*Orders]()), Exclude(repoAxis.Is("prod"), sceneAxis.Is("provided")), Budget(2))
	var ve *VerificationError
	if r.OK() || !r.Incomplete || r.Examined != 2 || !errors.As(r.Err(), &ve) || len(r.Unused) != 0 {
		t.Fatalf("report: %s", r)
	}
	if !strings.HasPrefix(r.String(), "verification is incomplete: the budget was exhausted after 2 pairs") {
		t.Errorf("report: %s", r)
	}
	enough := NewInjector().Verify(app, Roots(KeyOf[*Orders]()), Exclude(repoAxis.Is("prod"), sceneAxis.Is("provided")), Budget(1000))
	if !enough.OK() || enough.Examined >= 1000 {
		t.Fatalf("report: %s", enough)
	}
}

// ---- the gate at the level of the public API ----

// TestVerifyAgainstPlanning verifies random modules and compares the report with planning under
// every complete activation that the exclusions permit: the report is OK exactly if no plan fails,
// every counterexample fails planning in the way its failure says, and no binding reported as
// unused is in any plan. Neither verification nor planning runs a provider.
func TestVerifyAgainstPlanning(t *testing.T) {
	gen := rand.New(rand.NewSource(77))
	inj := NewInjector()
	var failing, withExclusions, counterexamples, unused int
	const n = 1500
	for i := 0; i < n; i++ {
		model := conformance.Generate(gen, fmt.Sprintf("m%d", i), conformance.GenOptions{Sets: true, Mutators: true, MaxKeys: 7})
		rg := &rig{}
		rg.start(-1, noFailure, "")
		module, axes, key, ids := rigModule(model, rg)
		roots := make([]Key, len(model.Roots))
		for j, root := range model.Roots {
			roots[j] = key(root)
		}
		options := []VerifyOption{Roots(roots...)}
		var exclusions [][]Choice
		if i%2 == 1 {
			for k := gen.Intn(3); k > 0; k-- {
				var conj []Choice
				for _, axis := range model.AxisNames() {
					if gen.Float64() < 0.5 {
						cs := model.Axes[axis]
						conj = append(conj, axes[axis].Is(cs[gen.Intn(len(cs))]))
					}
				}
				if len(conj) > 0 {
					exclusions = append(exclusions, conj)
					options = append(options, Exclude(conj...))
				}
			}
		}
		if len(exclusions) > 0 {
			withExclusions++
		}
		report := inj.Verify(module, options...)
		if report.Invalid != nil || report.Incomplete {
			t.Fatalf("model %d: %s", i, report)
		}

		permitted := func(a Activation) bool {
			has := map[string]bool{}
			for _, c := range a.Choices() {
				has[c.String()] = true
			}
			for _, conj := range exclusions {
				all := true
				for _, c := range conj {
					all = all && has[c.String()]
				}
				if all {
					return false
				}
			}
			return true
		}
		anyFails := false
		inPlans := map[string]bool{} // ids of the bindings that some plan uses
		for _, act := range model.Activations(false) {
			var choices []Choice
			for axis, value := range act {
				choices = append(choices, axes[axis].Is(value))
			}
			a := Activate(choices...)
			if !permitted(a) {
				continue
			}
			plan, err := inj.Plan(module, a, roots...)
			if err != nil {
				anyFails = true
				continue
			}
			for _, s := range plan.steps {
				for _, b := range append(append([]*Binding{s.binding}, s.modifications...), s.elements...) {
					if b != nil {
						inPlans[ids[b]] = true
					}
				}
			}
		}
		if (len(report.Failures) == 0) == anyFails {
			t.Fatalf("model %d: %d failures reported, planning fails somewhere: %v\n%s\n%s", i, len(report.Failures), anyFails, report, model.Protocol(nil, nil))
		}
		if anyFails {
			failing++
		}
		for _, f := range report.Failures {
			counterexamples++
			if len(f.Counterexample.Choices()) != len(model.Axes) || !permitted(f.Counterexample) {
				t.Fatalf("model %d: the counterexample %s is not a complete permitted activation", i, f.Counterexample)
			}
			_, err := inj.Plan(module, f.Counterexample, roots...)
			var pe *PlanningError
			if !errors.As(err, &pe) {
				t.Fatalf("model %d: planning succeeds under the counterexample %s of\n%s", i, f.Counterexample, f)
			}
			found := false
			for _, is := range pe.Issues {
				found = found || (is.Kind == f.Kind && is.Key == f.Key && keysString(is.Path, ">") == keysString(f.Path, ">"))
			}
			if !found {
				t.Fatalf("model %d: under %s planning reports\n%v\nand not\n%s", i, f.Counterexample, err, f)
			}
		}
		for _, u := range report.Unused {
			unused++
			// find the id of the unused binding through its provider, which is shared with the module
			for b, id := range ids {
				if b.Provider == u.Provider && inPlans[id] {
					t.Fatalf("model %d: %s is reported as unused and is part of a plan", i, id)
				}
			}
		}
		if rg.ops != 0 {
			t.Fatalf("model %d: verification or planning ran %d providers", i, rg.ops)
		}
	}
	t.Logf("%d modules: %d fail somewhere, %d with exclusions, %d counterexamples replayed, %d unused bindings", n, failing, withExclusions, counterexamples, unused)
	if failing < n/4 || counterexamples < n/4 || unused < n/10 {
		t.Fatal("the test lost its subject")
	}
}
