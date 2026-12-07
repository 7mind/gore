package distage

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/7mind/gore/internal/conformance"
	"github.com/7mind/gore/internal/conformance/corpus"
)

// ---- helpers ----

// never is a constructor that must not run: planning works on declarations alone.
func never[T any](t *testing.T) func() T {
	return func() T {
		t.Helper()
		t.Error("a constructor ran during planning")
		var zero T
		return zero
	}
}

func str(name string) Key { return NamedKey[string](name) }

// bind binds the named string key to a constructor that must not run and that depends on the
// given named string keys.
func bind(t *testing.T, name string, deps ...string) BoundDSL[string] {
	ks := make([]Key, len(deps))
	for i, d := range deps {
		ks[i] = str(d)
	}
	return Make[string]().Named(name).From(Fn0(never[string](t)).AddDependency(ks...))
}

func mustPlan(t *testing.T, m Module, a Activation, roots ...Key) *Plan {
	t.Helper()
	p, err := NewInjector().Plan(m, a, roots...)
	if err != nil {
		t.Fatalf("planning failed: %v", err)
	}
	return p
}

func planIssues(t *testing.T, m Module, a Activation, roots ...Key) []Issue {
	t.Helper()
	_, err := NewInjector().Plan(m, a, roots...)
	var pe *PlanningError
	if !errors.As(err, &pe) {
		t.Fatalf("a PlanningError expected, got %T: %v", err, err)
	}
	return pe.Issues
}

func stepNames(p *Plan) string {
	var out []string
	for _, s := range p.Steps() {
		out = append(out, s.Key.Name)
	}
	return strings.Join(out, " ")
}

// ---- the gate: the recorded upstream answers, through the public API ----

type builtModel struct {
	module Module
	ids    map[*Binding]string
	keys   map[string]Key
	axes   map[string]Axis[string]
}

// buildModel turns a conformance model into a module of named string components. Every provider
// counts its calls.
func buildModel(m *conformance.Model, calls *int) *builtModel {
	bm := &builtModel{ids: map[*Binding]string{}, keys: map[string]Key{}, axes: map[string]Axis[string]{}}
	for name, choices := range m.Axes {
		bm.axes[name] = DefineAxis(name, choices...)
	}
	isSet := map[string]bool{}
	for _, s := range m.Sets {
		isSet[s] = true
	}
	key := func(name string) Key {
		if isSet[name] {
			return NamedKey[[]string](name)
		}
		return str(name)
	}
	var defs []Def
	for _, s := range m.Sets {
		defs = append(defs, Many[string]().Named(s))
	}
	for _, b := range m.Binds {
		id := b.ID
		tags := make([]Choice, len(b.Tags))
		for i, tag := range b.Tags {
			tags[i] = bm.axes[tag.Axis].Is(tag.Value)
		}
		deps := make([]Key, len(b.Deps))
		for i, d := range b.Deps {
			deps[i] = key(d)
		}
		make0 := Fn0(func() string { *calls++; return id }).AddDependency(deps...)
		var def Def
		switch b.Kind {
		case conformance.Plain:
			def = Make[string]().Named(b.Key).Tagged(tags...).From(make0)
			bm.ids[def.defs()[0]] = id
		case conformance.Mutator:
			def = Modify[string]().Named(b.Key).Tagged(tags...).By(Fn1(func(s string) string { *calls++; return s }).AddDependency(deps...))
			bm.ids[def.defs()[0]] = id
		case conformance.SetElement:
			def = Many[string]().Named(b.Key).Add(make0).Tagged(tags...)
			bm.ids[def.defs()[1]] = id
		}
		defs = append(defs, def)
	}
	bm.module = ModuleOf(defs...)
	for _, b := range m.Binds {
		bm.keys[b.Key] = key(b.Key)
		for _, d := range b.Deps {
			bm.keys[d] = key(d)
		}
	}
	for _, r := range m.Roots {
		bm.keys[r] = key(r)
	}
	return bm
}

// upstreamView renders a plan the way the oracle prints an upstream plan.
func (bm *builtModel) upstreamView(p *Plan) string {
	var calls, sets, imports []string
	for _, s := range p.steps {
		switch s.kind {
		case ImportStep:
			imports = append(imports, s.key.Name)
		case SetStep:
			ids := make([]string, 0, len(s.elements))
			for _, e := range s.elements {
				ids = append(ids, bm.ids[e])
			}
			sort.Strings(ids)
			sets = append(sets, s.key.Name+"=["+strings.Join(ids, "+")+"]")
		default:
			ids := []string{bm.ids[s.binding]}
			for _, m := range s.modifications {
				ids = append(ids, bm.ids[m])
			}
			sort.Strings(ids)
			calls = append(calls, s.key.Name+"="+strings.Join(ids, "+"))
		}
	}
	sort.Strings(calls)
	sort.Strings(sets)
	sort.Strings(imports)
	return "OK calls=" + strings.Join(calls, ";") + " sets=" + strings.Join(sets, ";") + " imports=" + strings.Join(imports, ",")
}

// TestCorpusThroughThePublicAPI replays the recorded answers of the Scala planner against
// Injector.Plan. A key that nothing binds is an import upstream; here that needs an injector
// whose surroundings provide every key.
//
// Every case must give what internal/solver gives, which the corpus test of that package compares
// with upstream: equal, or different only by upstream's module-wide check of set elements and
// modifications. No provider may run.
func TestCorpusThroughThePublicAPI(t *testing.T) {
	c, err := corpus.Load()
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	everything := &Injector{provided: func(Key) bool { return true }}
	models := map[*conformance.Model]*builtModel{}
	translations := map[*conformance.Model]*conformance.Translation{}
	var agree, moduleWide int
	for _, cs := range c.Cases {
		bm := models[cs.Model]
		if bm == nil {
			bm = buildModel(cs.Model, &calls)
			if err := bm.module.Validate(); err != nil {
				t.Fatalf("model %s: %v", cs.Model.ID, err)
			}
			models[cs.Model] = bm
			if translations[cs.Model], err = cs.Model.Translate(); err != nil {
				t.Fatal(err)
			}
		}
		var choices []Choice
		for axis, value := range cs.Activation {
			choices = append(choices, bm.axes[axis].Is(value))
		}
		roots := make([]Key, len(cs.Model.Roots))
		for i, r := range cs.Model.Roots {
			roots[i] = bm.keys[r]
		}
		got := "ERR"
		plan, err := everything.Plan(bm.module, Activate(choices...), roots...)
		var pe *PlanningError
		switch {
		case err == nil:
			got = bm.upstreamView(plan)
		case !errors.As(err, &pe):
			t.Fatalf("model %s under {%s}: %v", cs.Model.ID, cs.Activation, err)
		}

		tr := translations[cs.Model]
		act, err := tr.Activation(cs.Activation)
		if err != nil {
			t.Fatal(err)
		}
		sol, err := tr.Compiled.Solve(act)
		if err != nil {
			t.Fatal(err)
		}
		if want := conformance.UpstreamView(cs.Model, tr, sol); got != want {
			t.Fatalf("model %s under {%s}: the planner and the solver disagree\n planner: %s\n solver:  %s\n%s", cs.Model.ID, cs.Activation, got, want, cs.Model.Protocol(nil, nil))
		}
		switch {
		case got == cs.Upstream:
			agree++
		case cs.Upstream == "ERR" && conformance.UpstreamModuleWideFailure(cs.Model, tr, act):
			moduleWide++
		default:
			t.Fatalf("model %s under {%s}\n upstream: %s\n here:     %s\n%s", cs.Model.ID, cs.Activation, cs.Upstream, got, cs.Model.Protocol(nil, nil))
		}
	}
	t.Logf("%d cases of %d models through Injector.Plan: %d agree with upstream, %d differ only by upstream's module-wide check", len(c.Cases), len(c.Models), agree, moduleWide)
	if len(c.Cases) < 50000 {
		t.Fatalf("the corpus has only %d cases", len(c.Cases))
	}
	if calls != 0 {
		t.Fatalf("planning ran providers %d times", calls)
	}
}

// ---- plans ----

func TestPlanSelectsByActivationAndPrunes(t *testing.T) {
	m := ModuleOf(
		Make[Repository]().Tagged(repoAxis.Is("prod")).From(NewPgRepo),
		Make[Repository]().Tagged(repoAxis.Is("dummy")).From(func() Repository { t.Error("ran"); return nil }),
		Make[DSN]().FromValue("dsn"),
		Make[*Logger]().From(never[*Logger](t)),
		Make[*Service]().From(NewService),
		// never reached: neither its missing dependency nor its conflict matter
		Make[int]().From(func(missing float64) int { return 0 }),
		Make[int]().From(func() int { return 1 }),
	)
	prod := mustPlan(t, m, Activate(repoAxis.Is("prod")), KeyOf[*Service]())
	var kinds []string
	for _, s := range prod.Steps() {
		kinds = append(kinds, s.Kind.String()+" "+s.Key.String())
	}
	want := "make distage.DSN|make distage.Repository|make *distage.Logger|make *distage.Service"
	if strings.Join(kinds, "|") != want {
		t.Fatalf("steps:\n got %s\nwant %s", strings.Join(kinds, "|"), want)
	}
	repo, ok := prod.Step(KeyOf[Repository]())
	if !ok || tagString(repo.Binding) != "repo:prod" || !reflect.DeepEqual(repo.Dependencies, keys(KeyOf[DSN]())) {
		t.Fatalf("repository step = %+v", repo)
	}
	if _, ok := prod.Step(KeyOf[int]()); ok {
		t.Fatal("an unreached key is in the plan")
	}
	dummy := mustPlan(t, m, Activate(repoAxis.Is("dummy")), KeyOf[*Service]())
	if _, ok := dummy.Step(KeyOf[DSN]()); ok || len(dummy.Steps()) != 3 {
		t.Fatalf("the dependency of the other branch was not pruned:\n%s", dummy)
	}
	if prod.Activation().String() != "repo:prod" || !reflect.DeepEqual(prod.Roots(), keys(KeyOf[*Service]())) || len(prod.Imports()) != 0 {
		t.Fatalf("plan metadata: %s %v %v", prod.Activation(), prod.Roots(), prod.Imports())
	}
	// no roots: nothing to do
	if empty := mustPlan(t, m, Activate()); len(empty.Steps()) != 0 {
		t.Fatalf("a plan without roots has steps:\n%s", empty)
	}
}

// Transcribed from upstream AxisTest; the rule itself is covered by the corpus.
func TestActivationRuleExamples(t *testing.T) {
	val := func(v string, tags ...Choice) BoundDSL[string] {
		return Make[string]().Named("k").Tagged(tags...).FromValue(v)
	}
	chosen := func(m Module, a Activation) string {
		p, err := NewInjector().Plan(m, a, str("k"))
		if err != nil {
			var pe *PlanningError
			if !errors.As(err, &pe) {
				t.Fatalf("unexpected error %v", err)
			}
			return pe.Issues[0].Kind.String()
		}
		s, _ := p.Step(str("k"))
		return call(t, s.Binding.Provider, nil).(string)
	}
	prod, dummy := repoAxis.Is("prod"), repoAxis.Is("dummy")
	real, mock := worldAxis.Is("real"), worldAxis.Is("mock")

	// "choose between dependency implementations"
	two := ModuleOf(val("prod", prod), val("dummy", dummy))
	// "remove the sole existing implementation if the opposite axis is the current choice"
	sole := ModuleOf(val("prod", prod))
	// "should choose more specific binding" and the default beside a tagged one
	def := ModuleOf(val("default"), val("prod", prod))
	// "#1221: choose set elements with expected axis" in the form of plain bindings on two axes
	both := ModuleOf(val("prod", prod), val("prod+mock", prod, mock), val("dummy", dummy))
	cross := ModuleOf(val("prod", prod), val("mock", mock))

	for _, c := range []struct {
		name string
		m    Module
		a    Activation
		want string
	}{
		{"two/prod", two, Activate(prod), "prod"},
		{"two/dummy", two, Activate(dummy), "dummy"},
		{"two/unset", two, Activate(), "conflicting bindings"},
		{"sole/prod", sole, Activate(prod), "prod"},
		{"sole/unset: the only candidate is taken while its axis is open", sole, Activate(), "prod"},
		{"sole/dummy", sole, Activate(dummy), "missing binding"},
		{"default/prod: the tagged binding is more specific", def, Activate(prod), "prod"},
		{"default/dummy", def, Activate(dummy), "default"},
		{"default/unset: it is not known whether the tagged one applies", def, Activate(), "conflicting bindings"},
		{"both/prod+mock: the superset of tags wins", both, Activate(prod, mock), "prod+mock"},
		{"both/prod+real", both, Activate(prod, real), "prod"},
		{"both/prod: the axis of the more specific one is open", both, Activate(prod), "conflicting bindings"},
		{"cross/prod+mock: neither includes the other", cross, Activate(prod, mock), "conflicting bindings"},
		{"cross/prod+real", cross, Activate(prod, real), "prod"},
		{"cross/dummy+mock", cross, Activate(dummy, mock), "mock"},
		{"cross/dummy+real", cross, Activate(dummy, real), "missing binding"},
	} {
		if got := chosen(c.m, c.a); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// an activation may be written with another declaration of the same axis
	reordered := DefineAxis("repo", "dummy", "prod")
	if got := chosen(two, Activate(reordered.Is("dummy"))); got != "dummy" {
		t.Errorf("axis declared in another order: %s", got)
	}
	// and may choose on axes the module does not use
	if got := chosen(two, Activate(prod, modeAxis.Is(Fast))); got != "prod" {
		t.Errorf("an unrelated axis changed the choice: %s", got)
	}
}

func TestStepsFollowDependenciesThenDeclarationOrder(t *testing.T) {
	// declared: a b c d e root; root needs e, d, c in that order; c needs b; a is not needed by anything but root
	m := ModuleOf(
		bind(t, "a"), bind(t, "b"), bind(t, "c", "b"), bind(t, "d"), bind(t, "e", "d"),
		bind(t, "root", "e", "d", "c", "a"),
	)
	if got := stepNames(mustPlan(t, m, Activate(), str("root"))); got != "a b c d e root" {
		t.Fatalf("order = %s", got)
	}
	// a dependency declared later comes as late as it may
	late := ModuleOf(bind(t, "root", "x", "y"), bind(t, "y", "z"), bind(t, "x"), bind(t, "z"))
	if got := stepNames(mustPlan(t, late, Activate(), str("root"))); got != "x z y root" {
		t.Fatalf("order = %s", got)
	}
	// several roots, one plan; a root may depend on another
	if got := stepNames(mustPlan(t, m, Activate(), str("e"), str("c"), str("d"))); got != "b c d e" {
		t.Fatalf("order = %s", got)
	}
}

func TestSetsAndModificationsInPlans(t *testing.T) {
	prod := repoAxis.Is("prod")
	m := ModuleOf(
		Many[string]().Named("set").
			Add(Fn1(func(string) string { return "a" }).AnnotateArg(0, "dep")).
			AddValue("b").Tagged(prod).
			AddValue("c").Tagged(repoAxis.Is("dummy")),
		bind(t, "dep"),
		bind(t, "k"),
		Modify[string]().Named("k").By(func(s string) string { return s + "1" }),
		Modify[string]().Named("k").Tagged(prod).By(Fn2(func(s, extra string) string { return s + extra }).AnnotateArg(1, "extra")),
		Modify[string]().Named("k").Tagged(repoAxis.Is("dummy")).By(func(s string) string { return s + "3" }),
		bind(t, "extra"),
		Make[int]().From(Fn2(func(set []string, k string) int { return 0 }).AnnotateArg(0, "set").AnnotateArg(1, "k")),
		Many[string]().Named("empty"),
	)
	p := mustPlan(t, m, Activate(prod), KeyOf[int](), NamedKey[[]string]("empty"))
	set, _ := p.Step(NamedKey[[]string]("set"))
	if set.Kind != SetStep || len(set.Elements) != 2 || tagString(set.Elements[1]) != "repo:prod" || !reflect.DeepEqual(set.Dependencies, keys(str("dep"))) {
		t.Fatalf("set step = %+v", set)
	}
	k, _ := p.Step(str("k"))
	if k.Kind != MakeStep || len(k.Modifications) != 2 || tagString(k.Modifications[1]) != "repo:prod" {
		t.Fatalf("modified step = %+v", k)
	}
	// the component a modification receives is not a dependency of its step
	if !reflect.DeepEqual(k.Dependencies, keys(str("extra"))) {
		t.Fatalf("dependencies of the modified step = %v", k.Dependencies)
	}
	if empty, ok := p.Step(NamedKey[[]string]("empty")); !ok || empty.Kind != SetStep || len(empty.Elements) != 0 {
		t.Fatalf("empty set step = %+v", empty)
	}

	// an element or a modification on an axis without a choice: it is not known whether it takes part
	issues := planIssues(t, m, Activate(), KeyOf[int]())
	if len(issues) != 4 {
		t.Fatalf("four issues expected: %v", issues)
	}
	for _, is := range issues {
		if is.Kind != UnsetAxis || is.Axis != "repo" || len(is.Bindings) != 1 || len(is.Bindings[0].Tags) != 1 {
			t.Fatalf("issue = %+v", is)
		}
	}
	// but only where the roots reach
	mustPlan(t, m, Activate(), str("dep"))
}

func TestImports(t *testing.T) {
	m := ModuleOf(bind(t, "root", "outside", "inside"), bind(t, "inside", "outside"))
	issues := planIssues(t, m, Activate(), str("root"))
	if len(issues) != 1 || issues[0].Kind != MissingBinding || issues[0].Key != str("outside") {
		t.Fatalf("issues = %v", issues)
	}
	inj := &Injector{provided: func(k Key) bool { return k == str("outside") }}
	p, err := inj.Plan(m, Activate(), str("root"))
	if err != nil {
		t.Fatal(err)
	}
	if stepNames(p) != "outside inside root" || !reflect.DeepEqual(p.Imports(), keys(str("outside"))) || p.Steps()[0].Kind != ImportStep {
		t.Fatalf("plan:\n%s", p)
	}
	// a binding of the module takes precedence over what is provided
	local := ModuleOf(m, bind(t, "outside"))
	if p, err = inj.Plan(local, Activate(), str("root")); err != nil || len(p.Imports()) != 0 {
		t.Fatalf("imports = %v, err = %v", p.Imports(), err)
	}
	// a nil injector plans like a new one
	var none *Injector
	if _, err := none.Plan(local, Activate(), str("root")); err != nil {
		t.Fatal(err)
	}
}

// ---- failures ----

func TestPlanningErrors(t *testing.T) {
	prod, dummy := repoAxis.Is("prod"), repoAxis.Is("dummy")
	atNeeds := nextLine()
	needs := Make[string]().Named("b").From(Fn1(func(string) string { t.Error("ran"); return "" }).AnnotateArg(0, "missing"))
	m := ModuleOf(
		bind(t, "root", "a", "b", "c", "d"),
		Make[string]().Named("a").Tagged(prod).FromValue("1"),
		Make[string]().Named("a").Tagged(dummy).FromValue("2"),
		needs,
		Modify[string]().Named("c").By(func(s string) string { return s }),
		bind(t, "d", "e"), bind(t, "e", "f"), bind(t, "f", "d"),
	)
	_, err := NewInjector().Plan(m, Activate(worldAxis.Is("mock")), str("root"))
	var pe *PlanningError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v", err)
	}
	if pe.Activation.String() != "world:mock" || !reflect.DeepEqual(pe.Roots, keys(str("root"))) || len(pe.Issues) != 4 {
		t.Fatalf("error = %v", pe)
	}
	by := map[IssueKind]Issue{}
	for _, is := range pe.Issues {
		by[is.Kind] = is
	}

	conflict := by[ConflictingBindings]
	if conflict.Key != str("a") || keysString(conflict.Path, ">") != "string@root>string@a" || len(conflict.Bindings) != 2 {
		t.Errorf("conflict = %+v", conflict)
	}
	missing := by[MissingBinding]
	if missing.Key != str("missing") || keysString(missing.Path, ">") != "string@root>string@b>string@missing" ||
		len(missing.Bindings) != 1 || missing.Bindings[0].Origin.Line != atNeeds {
		t.Errorf("missing = %+v", missing)
	}
	orphan := by[ModificationWithoutBinding]
	if orphan.Key != str("c") || len(orphan.Bindings) != 1 || orphan.Bindings[0].Kind != ModifyBinding {
		t.Errorf("modification without a binding = %+v", orphan)
	}
	cycle := by[DependencyCycle]
	if keysString(cycle.Cycle, ">") != "string@d>string@e>string@f" || len(cycle.Bindings) != 3 || keysString(cycle.Path, ">") != "string@root>string@d" {
		t.Errorf("cycle = %+v", cycle)
	}

	text := err.Error()
	for _, fragment := range []string{
		"planning failed under the activation world:mock: 4 issues",
		"conflicting bindings: string@a\n    path: string@root -> string@a\n    candidates:\n        make string@a {repo:prod} := value() string (",
		"missing binding: string@missing\n    path: string@root -> string@b -> string@missing\n    needed by:\n        make string@b := ",
		"modification without a binding: string@c",
		"dependency cycle: string@d\n    path: string@root -> string@d\n    cycle: string@d -> string@e -> string@f -> string@d\n    bindings:",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("the message lacks %q:\n%s", fragment, text)
		}
	}
	// a component that depends on itself is a cycle of one
	self := planIssues(t, ModuleOf(bind(t, "s", "s")), Activate(), str("s"))
	if len(self) != 1 || self[0].Kind != DependencyCycle || keysString(self[0].Cycle, ">") != "string@s" {
		t.Errorf("self-dependency = %v", self)
	}
	// a cycle that the activation does not select is no cycle
	gated := ModuleOf(
		Make[string]().Named("x").Tagged(prod).From(Fn1(func(string) string { return "" }).AnnotateArg(0, "y")),
		Make[string]().Named("x").Tagged(dummy).FromValue("x"),
		Make[string]().Named("y").From(Fn1(func(string) string { return "" }).AnnotateArg(0, "x")),
	)
	mustPlan(t, gated, Activate(dummy), str("y"))
	if is := planIssues(t, gated, Activate(prod), str("y")); len(is) != 1 || is[0].Kind != DependencyCycle {
		t.Errorf("issues = %v", is)
	}
}

func TestPlanRefusesFaultyInput(t *testing.T) {
	good := ModuleOf(bind(t, "k"))
	// a mistake in a definition is reported even where no root reaches it
	faulty := ModuleOf(good, Make[int]().From("not a function"), Make[float64]())
	_, err := NewInjector().Plan(faulty, Activate(), str("k"))
	var de *DefinitionError
	if !errors.As(err, &de) || len(flatten(err)) != 2 {
		t.Fatalf("definition errors expected: %v", err)
	}
	for name, a := range map[string]Activation{
		`"staging" is not a choice`: Activate(repoAxis.Is("staging")),
		"two choices of the axis":   Activate(repoAxis.Is("prod"), repoAxis.Is("dummy")),
		"zero Choice":               Activate(Choice{}),
	} {
		_, err := NewInjector().Plan(good, a, str("k"))
		var ae *ActivationError
		if !errors.As(err, &ae) || !strings.Contains(err.Error(), name) || !strings.HasPrefix(err.Error(), "invalid activation ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// an activation that declares an axis of the module differently
	other := DefineAxis("repo", "prod", "dummy", "staging")
	tagged := ModuleOf(Make[string]().Named("k").Tagged(repoAxis.Is("prod")).FromValue("v"))
	if _, err := NewInjector().Plan(tagged, Activate(other.Is("staging")), str("k")); !errors.As(err, &de) || !strings.Contains(err.Error(), `the axis "repo" is declared`) {
		t.Errorf("inconsistent axis: %v", err)
	}
	if _, err := NewInjector().Plan(good, Activate(), Key{}); err == nil || !strings.Contains(err.Error(), "root 0: the key has no type") {
		t.Errorf("root without a type: %v", err)
	}
}

// ---- rendering and reuse ----

func TestPlanRendering(t *testing.T) {
	m := ModuleOf(
		Make[Repository]().Tagged(repoAxis.Is("prod")).From(NewPgRepo),
		Make[*Service]().From(NewService),
		Modify[*Service]().By(func(s *Service) *Service { return s }),
		Many[Plugin]().Add(NewAuditPlugin),
		Make[int]().From(func(*Service, []Plugin) int { return 0 }),
	)
	inj := &Injector{provided: func(k Key) bool { return k == KeyOf[DSN]() || k == KeyOf[*Logger]() }}
	p, err := inj.Plan(m, Activate(repoAxis.Is("prod")), KeyOf[int]())
	if err != nil {
		t.Fatal(err)
	}
	text := p.String()
	for _, fragment := range []string{
		"plan for int under the activation repo:prod\n  import distage.DSN\n  import *distage.Logger\n  make distage.Repository := gore.NewPgRepo(distage.DSN) *distage.pgRepo {repo:prod} (",
		"\n  make *distage.Service := gore.NewService(distage.Repository, *distage.Logger) *distage.Service (",
		"\n    modify by gore.TestPlanRendering.func1(*distage.Service) *distage.Service (",
		"\n  set []distage.Plugin\n    + gore.NewAuditPlugin(*distage.Logger) distage.Plugin (",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("the rendering lacks %q:\n%s", fragment, text)
		}
	}
	dot := p.DOT()
	for _, fragment := range []string{
		"digraph plan {",
		`n0 [label="distage.DSN\n(imported)", style=dashed];`,
		`n2 [label="distage.Repository\ngore.NewPgRepo\n{repo:prod}"];`,
		`[label="[]distage.Plugin\n(1 elements)"];`,
		`[label="int\ngore.TestPlanRendering.func2", style=bold];`,
		"  n2 -> n0;\n",
	} {
		if !strings.Contains(dot, fragment) {
			t.Errorf("the graph lacks %q:\n%s", fragment, dot)
		}
	}
	if edges := strings.Count(dot, " -> "); edges != 6 {
		t.Errorf("%d edges, want 6:\n%s", edges, dot)
	}
}

func TestPlansAreDeterministicAndDoNotShareState(t *testing.T) {
	m := ModuleOf(bind(t, "root", "a", "b"), bind(t, "a", "c"), bind(t, "b", "c"), bind(t, "c"),
		Many[string]().Named("s").AddValue("x"), Modify[string]().Named("a").By(func(s string) string { return s }))
	before := m.String()
	first := mustPlan(t, m, Activate(), str("root"), NamedKey[[]string]("s"))
	text := first.String()
	for i := 0; i < 20; i++ {
		if again := mustPlan(t, m, Activate(), str("root"), NamedKey[[]string]("s")); again.String() != text {
			t.Fatalf("run %d gave another plan:\n%s\n---\n%s", i, text, again)
		}
	}
	// what a plan returns is a copy
	root, _ := first.Step(str("root"))
	want := fmt.Sprint(root.Dependencies)
	root.Dependencies[0] = Key{}
	steps := first.Steps()
	steps[0].Key = Key{}
	for i := range steps {
		if len(steps[i].Dependencies) > 0 {
			steps[i].Dependencies[0] = Key{}
		}
	}
	first.Roots()[0] = Key{}
	if again, _ := first.Step(str("root")); fmt.Sprint(again.Dependencies) != want {
		t.Fatalf("Step exposed the dependencies of the plan: %v", again.Dependencies)
	}
	if first.String() != text || m.String() != before || first.Steps()[0].Key == (Key{}) {
		t.Fatal("a caller changed the plan or the module through what they return")
	}
}

// The roots are a set.
func TestRootsAreASet(t *testing.T) {
	m := ModuleOf(bind(t, "a", "b"), bind(t, "b"), bind(t, "c"))
	plan := mustPlan(t, m, Activate(), str("c"), str("a"), str("c"), str("a"), str("b"))
	if got := plan.Roots(); !reflect.DeepEqual(got, keys(str("c"), str("a"), str("b"))) {
		t.Fatalf("roots = %v", got)
	}
	if !strings.HasPrefix(plan.String(), "plan for string@c, string@a, string@b under") || len(plan.Steps()) != 3 {
		t.Fatalf("plan:\n%s", plan)
	}
	// and in what a failure reports
	_, err := NewInjector().Plan(m, Activate(), str("x"), str("x"))
	var pe *PlanningError
	if !errors.As(err, &pe) || len(pe.Roots) != 1 || len(pe.Issues) != 1 {
		t.Fatalf("err = %v", err)
	}
}
