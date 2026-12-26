package distage

import (
	"context"
	"slices"
	"testing"
)

// Like upstream GcBasicTests, "properly handle weak references", with an extra root
// and a modification so the set must wait for the final instance.
func TestWeakSetMembership(t *testing.T) {
	type item struct{ id string }
	first, last := &item{"first"}, &item{"last"}
	set, target := KeyOf[[]*item](), NamedKey[*item]("optional")
	made, released := 0, 0
	m := ModuleOf(
		Many[*item]().AddValue(first).Weak(target).Ref(NamedKey[*item]("last")),
		Make[*item]().Named("last").FromValue(last),
		Make[*item]().Named("optional").FromResource(func() (*item, func()) {
			made++
			return &item{"original"}, func() { released++ }
		}),
		Modify[*item]().Named("optional").By(func(x *item) *item { return &item{x.id + "!"} }),
	)
	inj := NewInjector()
	without := mustProduce(t, inj, m, Activation{}, set)
	if got := mustGet[[]*item](t, without); !slices.Equal(got, []*item{first, last}) || made != 0 {
		t.Fatalf("set alone: %v, made %d", got, made)
	}
	if s, _ := without.Plan().Step(set); len(s.Elements) != 2 || slices.Contains(s.Dependencies, target) {
		t.Fatalf("pruned reference remains in plan: %+v", s)
	}
	if err := without.Close(bg); err != nil {
		t.Fatal(err)
	}
	for _, roots := range [][]Key{{set, target}, {target, set}} {
		made, released = 0, 0
		loc := mustProduce(t, inj, m, Activation{}, roots...)
		x, err := GetNamed[*item](loc, target.Name)
		if err != nil || x == nil || x.id != "original!" {
			t.Fatalf("target = %v, %v", x, err)
		}
		if got := mustGet[[]*item](t, loc); !slices.Equal(got, []*item{first, x, last}) || made != 1 {
			t.Fatalf("set and target: %v, made %d", got, made)
		}
		if s, _ := loc.Plan().Step(set); len(s.Elements) != 3 || !slices.Contains(s.Dependencies, target) {
			t.Fatalf("retained reference missing from plan: %+v", s)
		}
		if err := loc.Close(bg); err != nil || released != 1 {
			t.Fatalf("released %d times: %v", released, err)
		}
	}
}

// PlanVerifierTest: missing, named and tagged weak references are still weak.
func TestWeakDoesNotRequireABinding(t *testing.T) {
	set := NamedKey[[]string]("checks")
	prod := repoAxis.Is("prod")
	m := ModuleOf(
		Many[string]().Weak(str("missing")).Tagged(prod).Weak(str("conflict")).Named(set.Name),
		bind(t, "conflict"), bind(t, "conflict"),
	)
	inj := NewInjector()
	if r := inj.Verify(m, Roots(set)); !r.OK() {
		t.Fatal(r)
	}
	if issues := planIssues(t, m, Activation{}, set); len(issues) != 1 || issues[0].Kind != UnsetAxis {
		t.Fatal(issues)
	}
	loc := mustProduce(t, inj, m, Activate(prod), set)
	defer loc.Close(bg)
	if got, err := GetNamed[[]string](loc, set.Name); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty set: %#v, %v", got, err)
	}
	if issues := planIssues(t, m, Activate(prod), set, str("conflict")); len(issues) != 1 || issues[0].Kind != ConflictingBindings {
		t.Fatal(issues)
	}
	if err := ModuleOf(Many[any]().Weak(KeyOf[context.Context]())).Validate(); err == nil {
		t.Error("provisioning context accepted as a component")
	}
	for _, key := range []Key{{}, KeyOf[int]()} {
		if err := ModuleOf(Many[string]().Weak(key)).Validate(); err == nil {
			t.Errorf("invalid target accepted: %s", key)
		}
	}
}

func TestWeakOnlyRetainsBindingsOfItsScope(t *testing.T) {
	key := KeyOf[string]()
	parent := mustProduce(t, NewInjector(), ModuleOf(Make[string]().FromValue("parent")), Activation{}, key)
	defer parent.Close(bg)
	inner := ModuleOf(Many[string]().Weak(key))
	if err := NewInjector(Inherit(parent)).Run(bg, inner, Activation{}, func(xs []string, x string) {
		if len(xs) != 0 || x != "parent" {
			t.Errorf("weak member from parent: %v, %s", xs, x)
		}
	}); err != nil {
		t.Fatal(err)
	}
	local := repoAxis.Is("dummy")
	inner = ModuleOf(inner, Make[string]().Tagged(local).FromValue("inner"))
	outer := ModuleOf(Make[string]().FromValue("outer"), MakeSubcontext[[]string](inner).
		ExtractWith(func(xs []string, _ string) []string { return xs }))
	for _, tc := range []struct {
		choice Choice
		want   []string
	}{{local, []string{"inner"}}, {repoAxis.Is("prod"), nil}} {
		sub, loc := getSub[[]string](t, outer, Activate(tc.choice), "")
		if got := runSub(t, sub); !slices.Equal(got, tc.want) {
			t.Fatalf("%s: %v", tc.choice, got)
		}
		if err := loc.Close(bg); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWeakReferencesCannotRetainEachOther(t *testing.T) {
	a, b := NamedKey[[]any]("a"), NamedKey[[]any]("b")
	m := ModuleOf(Many[any]().Named(a.Name).Weak(b), Many[any]().Named(b.Name).Weak(a))
	for _, key := range []Key{a, b} {
		p := mustPlan(t, m, Activation{}, key)
		if steps := p.Steps(); len(steps) != 1 || len(steps[0].Elements) != 0 {
			t.Fatalf("weak edge retained its target: %s", p)
		}
		if r := NewInjector().Verify(m, Roots(key)); !r.OK() {
			t.Fatal(r)
		}
	}
	if issues := planIssues(t, m, Activation{}, a, b); len(issues) != 1 || issues[0].Kind != DependencyCycle {
		t.Fatal(issues)
	}
	if r := NewInjector().Verify(m, Roots(a, b)); len(r.Failures) != 1 || r.Failures[0].Kind != DependencyCycle {
		t.Fatal(r)
	}
}

func TestWeakCycleNeedsAnIndependentPathUnderTheSameActivation(t *testing.T) {
	prod, dummy := repoAxis.Is("prod"), repoAxis.Is("dummy")
	real := worldAxis.Is("real")
	set, target := KeyOf[[]string](), str("route")
	m := ModuleOf(
		Many[string]().Weak(target).Tagged(real),
		Make[string]().Named(target.Name).From(func([]string) string { return "route" }),
		Make[int]().Tagged(prod).FromValue(1).AddDependency(target),
		Make[int]().Tagged(dummy).FromValue(2),
	)
	roots := []Key{set, KeyOf[int]()}
	mustPlan(t, m, Activate(real, dummy), roots...)
	mustPlan(t, m, Activate(worldAxis.Is("mock"), prod), roots...)
	if issues := planIssues(t, m, Activate(real, prod), roots...); len(issues) != 1 || issues[0].Kind != DependencyCycle || len(issues[0].Bindings) != 2 {
		t.Fatal(issues)
	}
	inj := NewInjector()
	r := inj.Verify(m, Roots(roots...))
	if len(r.Failures) != 1 || r.Failures[0].Kind != DependencyCycle || len(r.Failures[0].Under.Choices()) != 2 {
		t.Fatal(r)
	}
	if r := inj.Verify(m, Roots(roots...), Exclude(real, prod)); !r.OK() {
		t.Fatal(r)
	}
}
