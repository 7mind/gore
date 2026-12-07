package distage

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// ---- the fixtures of upstream SubcontextTest ----

type GlobalServiceDependency struct{}

func (*GlobalServiceDependency) uselessConst() int { return 88 }

type GlobalService struct{ dep *GlobalServiceDependency }

func NewGlobalService(dep *GlobalServiceDependency) *GlobalService { return &GlobalService{dep} }
func (g *GlobalService) sum(i int) int                             { return i + 42 + g.dep.uselessConst() }

type LocalService interface{ localSum() int }

type Arg struct{ value int }

type localServiceGood struct {
	main  *GlobalService
	value Arg
}

func NewLocalServiceGood(main *GlobalService, value Arg) *localServiceGood {
	return &localServiceGood{main, value}
}
func (l *localServiceGood) localSum() int { return l.main.sum(l.value.value) + 99 }

type localServiceBad struct{}

func (localServiceBad) localSum() int { panic("boom") }

type localRecursive struct {
	value Arg
	self  Subcontext[int]
}

func (r *localRecursive) localSum() (int, error) {
	if r.value.value <= 0 {
		return 0, nil
	}
	inner := 0
	err := r.self.Run(bg, func(v int) error { inner = v; return nil }, Local(Arg{r.value.value - 1}))
	return 2 + inner, err
}

func globals() Module {
	return ModuleOf(
		Make[*GlobalServiceDependency]().From(func() *GlobalServiceDependency { return &GlobalServiceDependency{} }),
		Make[*GlobalService]().From(NewGlobalService),
	)
}

func localSum(s LocalService) int { return s.localSum() }

// runSub runs a subcontext and returns what it produced.
func runSub[T any](t *testing.T, s Subcontext[T], locals ...LocalValue) T {
	t.Helper()
	var out T
	if err := s.Run(bg, func(v T) error { out = v; return nil }, locals...); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return out
}

func getSub[T any](t *testing.T, m Module, a Activation, name string) (Subcontext[T], *Locator) {
	t.Helper()
	loc := mustProduce(t, NewInjector(), m, a, NamedKey[Subcontext[T]](name))
	s, err := GetNamed[Subcontext[T]](loc, name)
	if err != nil {
		t.Fatal(err)
	}
	return s, loc
}

// ---- transcribed from upstream SubcontextTest at izumi 27fc6cf7 ----

// "support local contexts"
func TestSubcontextLocalContexts(t *testing.T) {
	module := ModuleOf(
		globals(),
		// this will not be used or instantiated
		Make[LocalService]().From(func() LocalService { t.Error("the binding of the outer module was used"); return localServiceBad{} }),
		MakeSubcontext[int](ModuleOf(
			Make[LocalService]().From(NewLocalServiceGood).AnnotateArg(1, "x"),
		)).
			Named("test").
			ExtractWith(localSum).
			LocalDependency(NamedKey[Arg]("x")),
	)
	local, context := getSub[int](t, module, Activate(), "test")
	if _, err := Get[*GlobalServiceDependency](context); err != nil {
		t.Error(err)
	}
	if _, err := Get[*GlobalService](context); err != nil {
		t.Error(err)
	}
	if _, err := Get[LocalService](context); !errors.Is(err, ErrNoInstance) {
		t.Errorf("the local service must not be in the outer locator: %v", err)
	}
	if out := runSub(t, local, LocalNamed("x", Arg{1})); out != 230 {
		t.Fatalf("out = %d", out)
	}
	if r := NewInjector().Verify(module, Roots(NamedKey[Subcontext[int]]("test"))); !r.OK() {
		t.Fatalf("verification:\n%s", r)
	}
}

// "support incomplete dsl chains (good case, no externals)"
func TestSubcontextWithoutLocalDependencies(t *testing.T) {
	module := ModuleOf(
		globals(),
		MakeSubcontext[int](ModuleOf(
			Make[Arg]().FromValue(Arg{2}),
			Make[LocalService]().From(NewLocalServiceGood),
		)).Named("test").ExtractWith(localSum),
	)
	local, _ := getSub[int](t, module, Activate(), "test")
	if out := runSub(t, local); out != 231 {
		t.Fatalf("out = %d", out)
	}
}

// "support self references"
func TestSubcontextSelfReference(t *testing.T) {
	module := ModuleOf(
		MakeSubcontext[int](ModuleOf(
			Make[*localRecursive]().From(func(value Arg, self Subcontext[int]) *localRecursive { return &localRecursive{value, self} }),
			Make[int]().From(func(r *localRecursive) (int, error) { return r.localSum() }),
		)).LocalDependency(KeyOf[Arg]()),
	)
	local, _ := getSub[int](t, module, Activate(), "")
	if out := runSub(t, local, Local(Arg{10})); out != 20 {
		t.Fatalf("out = %d", out)
	}
}

// "support activations on subcontexts"
func TestSubcontextActivationsOnSubcontexts(t *testing.T) {
	module := ModuleOf(
		globals(),
		Make[LocalService]().From(NewLocalServiceGood),
		Make[Arg]().FromValue(Arg{1}),
		MakeSubcontext[int](Module{}).Named("test").Tagged(repoAxis.Is("dummy")).
			ExtractWith(localSum).
			LocalDependency(KeyOf[bool]()), // an extraneous dependency is ignored
		MakeSubcontext[int](Module{}).Named("test").Tagged(repoAxis.Is("prod")).
			ExtractWith(func(s LocalService) int { return s.localSum() - 2 }).
			LocalDependency(KeyOf[bool]()),
	)
	dummy, _ := getSub[int](t, module, Activate(repoAxis.Is("dummy")), "test")
	prod, _ := getSub[int](t, module, Activate(repoAxis.Is("prod")), "test")
	if d, p := runSub(t, dummy), runSub(t, prod); d != 230 || p != 228 {
		t.Fatalf("dummy = %d, prod = %d", d, p)
	}
}

// "support activations in subcontexts"
func TestSubcontextActivationsInSubcontexts(t *testing.T) {
	module := ModuleOf(
		globals(),
		MakeSubcontext[int](ModuleOf(
			Make[LocalService]().From(NewLocalServiceGood),
			Make[Arg]().Tagged(repoAxis.Is("dummy")).FromValue(Arg{1}),
			Make[Arg]().Tagged(repoAxis.Is("prod")).FromValue(Arg{-1}),
		)).ExtractWith(localSum),
	)
	dummy, _ := getSub[int](t, module, Activate(repoAxis.Is("dummy")), "")
	prod, _ := getSub[int](t, module, Activate(repoAxis.Is("prod")), "")
	if d, p := runSub(t, dummy), runSub(t, prod); d != 230 || p != 228 {
		t.Fatalf("dummy = %d, prod = %d", d, p)
	}
	// the choice is made where the surrounding module is planned: without it the subcontext cannot be planned
	if is := planIssues(t, module, Activate(), KeyOf[Subcontext[int]]()); len(is) != 1 || is[0].Kind != ConflictingBindings || is[0].Key != KeyOf[Arg]() {
		t.Fatalf("issues = %v", is)
	}
	if r := NewInjector().Verify(module, Roots(KeyOf[Subcontext[int]]())); !r.OK() {
		t.Fatalf("verification:\n%s", r)
	}
}

// "support value types in subcontexts"
func TestSubcontextValueTypes(t *testing.T) {
	module := ModuleOf(
		globals(),
		MakeSubcontext[int](ModuleOf(
			Make[LocalService]().From(func(main *GlobalService, value int) LocalService { return &localServiceGood{main, Arg{value}} }).AnnotateArg(1, "arg"),
			Make[int]().From(localSum),
		)).LocalDependency(NamedKey[int]("arg")),
	)
	sub, _ := getSub[int](t, module, Activate(), "")
	if plus, minus := runSub(t, sub, LocalNamed("arg", 1)), runSub(t, sub, LocalNamed("arg", -1)); plus != 230 || minus != 228 {
		t.Fatalf("plus = %d, minus = %d", plus, minus)
	}
}

// ---- what a run owns and what it shares ----

func TestSubcontextRunsOwnTheirComponents(t *testing.T) {
	j := &journal{}
	type mark struct{}
	request := func(name string, deps ...string) BoundDSL[string] {
		ks := make([]Key, len(deps))
		for i, d := range deps {
			ks[i] = str(d)
		}
		return Make[string]().Named(name).FromResource(Resource[string](func(ctx context.Context, id int) (string, func(), error) {
			j.add("open %s#%d ctx=%v", name, id, ctx.Value(mark{}))
			return fmt.Sprintf("%s#%d", name, id), func() { j.add("close %s#%d", name, id) }, nil
		}).AddDependency(ks...))
	}
	module := ModuleOf(
		res(j, "pool"),
		res(j, "unused"),
		MakeSubcontext[string](ModuleOf(
			request("session", "pool"),
			request("handler", "session"),
		)).
			ExtractWith(Fn2(func(h, pool string) string { return h + "@" + pool }).AnnotateArg(0, "handler").AnnotateArg(1, "pool")).
			LocalDependency(KeyOf[int]()),
	)
	inj := NewInjector()
	loc := mustProduce(t, inj, module, Activate(), KeyOf[Subcontext[string]]())
	// what the runs share is made once, with the locator; nothing of a run exists yet
	if got := j.String(); got != "open pool" {
		t.Fatalf("after Produce: %s", got)
	}
	sub := mustGet[Subcontext[string]](t, loc)
	ctx := context.WithValue(bg, mark{}, "m")
	for id := 1; id <= 2; id++ {
		j.reset()
		var got string
		err := sub.Run(ctx, func(v string) error { got = v; j.add("use"); return nil }, Local(id))
		if err != nil || got != fmt.Sprintf("handler#%d@pool", id) {
			t.Fatalf("run %d: %q, %v", id, got, err)
		}
		// constructed for the run, with the context of the run, and released after the function
		want := fmt.Sprintf("open session#%d ctx=m,open handler#%d ctx=m,use,close handler#%d,close session#%d", id, id, id, id)
		if j.String() != want {
			t.Fatalf("run %d:\n got %s\nwant %s", id, j, want)
		}
	}
	// the error of the function comes back; so does a failing release, and the others still run
	j.reset()
	boom := errors.New("boom")
	if err := sub.Run(bg, func(string) error { return boom }, Local(3)); !errors.Is(err, boom) || !strings.HasSuffix(j.String(), "close handler#3,close session#3") {
		t.Fatalf("err = %v, events %s", err, j)
	}
	// a panic of the function passes through after the release
	j.reset()
	func() {
		defer func() {
			if r := recover(); r != "stop" {
				t.Errorf("recovered %v", r)
			}
		}()
		_ = sub.Run(bg, func(string) error { panic("stop") }, Local(4))
	}()
	if !strings.HasSuffix(j.String(), "close handler#4,close session#4") {
		t.Fatalf("after a panic: %s", j)
	}
	// closing the locator ends the subcontext; what it shared is released then
	j.reset()
	if err := loc.Close(bg); err != nil || j.String() != "close pool" {
		t.Fatalf("Close: %v, %s", err, j)
	}
	if err := sub.Run(bg, func(string) error { return nil }, Local(5)); !errors.Is(err, ErrClosed) {
		t.Fatalf("Run after Close: %v", err)
	}
}

func TestSubcontextRunFailures(t *testing.T) {
	j := &journal{}
	boom := errors.New("boom")
	module := ModuleOf(
		MakeSubcontext[int](ModuleOf(
			res(j, "a"),
			Make[int]().From(FnE2(func(n int, flag bool) (int, error) {
				if flag {
					return 0, boom
				}
				return n * 2, nil
			}).AnnotateArg(0, "n").AddDependency(str("a"))),
		)).LocalDependency(NamedKey[int]("n"), KeyOf[bool](), KeyOf[float64]()),
		MakeSubcontext[string](ModuleOf(res(j, "b"))).
			ExtractWith(FnE1(func(b string) (string, error) { return "", boom }).AnnotateArg(0, "b")),
	)
	loc := mustProduce(t, NewInjector(), module, Activate(), KeyOf[Subcontext[int]](), KeyOf[Subcontext[string]]())
	sub := mustGet[Subcontext[int]](t, loc)
	n, flag := LocalNamed("n", 21), Local(false)
	if got := runSub(t, sub, n, flag); got != 42 {
		t.Fatalf("got %d", got)
	}
	use := func(int) error { t.Error("the function ran"); return nil }
	for name, locals := range map[string][]LocalValue{
		"the local dependency bool is not given":               {n},
		"the local dependency int@n is not given":              {flag},
		"string is not declared as a local dependency":         {n, flag, Local("x")},
		"int is not declared as a local dependency":            {n, flag, Local(1)},
		"the local dependency bool is given twice":             {n, flag, Local(true)},
		"the zero LocalValue is not a local dependency":        {n, flag, {}},
		"distage.Subcontext[int]: the local dependency int@n ": {},
	} {
		j.reset()
		if err := sub.Run(bg, use, locals...); err == nil || !strings.Contains(err.Error(), name) || j.String() != "" {
			t.Errorf("%s: err = %v, events %s", name, err, j)
		}
	}
	// a declared local dependency that nothing needs may be given or not
	if got := runSub(t, sub, n, flag, Local(1.5)); got != 42 {
		t.Fatalf("got %d", got)
	}
	// a constructor of the run fails: what the run acquired is released
	j.reset()
	err := sub.Run(bg, use, n, Local(true))
	var pe *ProvisioningError
	if !errors.As(err, &pe) || !errors.Is(err, boom) || pe.Key != KeyOf[int]() || j.String() != "open a,close a" {
		t.Fatalf("err = %v, events %s", err, j)
	}
	// so it is when the extractor fails
	j.reset()
	err = mustGet[Subcontext[string]](t, loc).Run(bg, func(string) error { t.Error("ran"); return nil })
	if !errors.As(err, &pe) || !errors.Is(err, boom) || pe.Key != KeyOf[string]() || j.String() != "open b,close b" {
		t.Fatalf("extractor: err = %v, events %s", err, j)
	}
	if err := sub.Run(bg, nil, n, flag); err == nil || !strings.Contains(err.Error(), "the function is nil") {
		t.Errorf("nil function: %v", err)
	}
	var zero Subcontext[int]
	if err := zero.Run(bg, use); err == nil || !strings.Contains(err.Error(), "zero Subcontext") {
		t.Errorf("zero subcontext: %v", err)
	}
}

func TestSubcontextsNest(t *testing.T) {
	// request > transaction; the inner run sees the outer run's components and local dependencies
	type Tx struct{ request, user, db string }
	inner := MakeSubcontext[*Tx](ModuleOf(
		Make[*Tx]().From(Fn3(func(request, user, db string) *Tx { return &Tx{request, user, db} }).
			AnnotateArg(0, "request").AnnotateArg(1, "user").AnnotateArg(2, "db")),
	))
	outer := MakeSubcontext[[]string](ModuleOf(
		inner,
		Make[string]().Named("user").From(Fn1(func(request string) string { return "user-of-" + request }).AnnotateArg(0, "request")),
		Make[[]string]().From(func(tx Subcontext[*Tx]) ([]string, error) {
			var out []string
			for i := 0; i < 2; i++ {
				if err := tx.Run(bg, func(t *Tx) error { out = append(out, t.request+"/"+t.user+"/"+t.db); return nil }); err != nil {
					return nil, err
				}
			}
			return out, nil
		}),
	)).LocalDependency(str("request"))
	module := ModuleOf(outer, Make[string]().Named("db").FromValue("db"))

	loc := mustProduce(t, NewInjector(), module, Activate(), KeyOf[Subcontext[[]string]]())
	got := runSub(t, mustGet[Subcontext[[]string]](t, loc), LocalNamed("request", "r1"))
	if strings.Join(got, " ") != "r1/user-of-r1/db r1/user-of-r1/db" {
		t.Fatalf("got %v", got)
	}
	// the outer locator made what both levels share, and only that
	if !reflect.DeepEqual(loc.Keys(), keys(str("db"), KeyOf[Subcontext[[]string]]())) {
		t.Fatalf("keys = %v", loc.Keys())
	}
	if r := NewInjector().Verify(module, Roots(KeyOf[Subcontext[[]string]]())); !r.OK() {
		t.Fatalf("verification:\n%s", r)
	}
}

func TestSubcontextConcurrentRuns(t *testing.T) {
	module := ModuleOf(
		globals(),
		MakeSubcontext[int](ModuleOf(Make[LocalService]().From(NewLocalServiceGood))).ExtractWith(localSum).LocalDependency(KeyOf[Arg]()),
	)
	sub, loc := getSub[int](t, module, Activate(), "")
	defer loc.Close(bg)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				arg := g*100 + i
				var got int
				if err := sub.Run(bg, func(v int) error { got = v; return nil }, Local(Arg{arg})); err != nil || got != arg+42+88+99 {
					t.Errorf("run %d: %d, %v", arg, got, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// ---- planning ----

func TestSubcontextInPlans(t *testing.T) {
	module := ModuleOf(
		globals(),
		Make[Arg]().FromValue(Arg{1}), // shadowed inside the subcontext by a local dependency
		MakeSubcontext[int](ModuleOf(
			Make[LocalService]().From(NewLocalServiceGood),
		)).ExtractWith(localSum).LocalDependency(KeyOf[Arg](), KeyOf[bool]()),
		Make[string]().From(func(Subcontext[int]) string { return "" }),
	)
	plan := mustPlan(t, module, Activate(), KeyOf[string]())
	var names []string
	for _, s := range plan.Steps() {
		names = append(names, s.Kind.String()+" "+s.Key.String())
	}
	// what the runs take from the module is made before the subcontext; the Arg of the module is not needed
	want := "make *distage.GlobalServiceDependency|make *distage.GlobalService|make distage.Subcontext[int]|make string"
	if strings.Join(names, "|") != want {
		t.Fatalf("steps:\n got %s\nwant %s", strings.Join(names, "|"), want)
	}
	step, _ := plan.Step(KeyOf[Subcontext[int]]())
	if !reflect.DeepEqual(step.Dependencies, keys(KeyOf[*GlobalService]())) || step.Subplan == nil {
		t.Fatalf("step = %+v", step)
	}
	// also when the module defines the subcontext first
	reordered := ModuleOf(MakeSubcontext[int](ModuleOf(Make[LocalService]().From(NewLocalServiceGood))).ExtractWith(localSum).LocalDependency(KeyOf[Arg]()), globals())
	if got := mustPlan(t, reordered, Activate(), KeyOf[Subcontext[int]]()).Steps(); len(got) != 3 || got[2].Key != KeyOf[Subcontext[int]]() {
		t.Fatalf("the subcontext comes before what its runs take from the module: %v", got)
	}
	if _, locals, ok := step.Binding.Subcontext(); !ok || !reflect.DeepEqual(locals, keys(KeyOf[Arg](), KeyOf[bool]())) {
		t.Fatalf("Subcontext() of the binding: %v %v", locals, ok)
	}
	if _, _, ok := plan.Steps()[0].Binding.Subcontext(); ok {
		t.Fatal("an ordinary binding claims a subcontext")
	}
	names = nil
	for _, s := range step.Subplan.Steps() {
		names = append(names, s.Kind.String()+" "+s.Key.String())
	}
	// the plan of a run: what comes from outside, the local dependency that is needed, what is made
	if got := strings.Join(names, "|"); got != "import *distage.GlobalService|local distage.Arg|make distage.LocalService" {
		t.Fatalf("steps of a run: %s", got)
	}
	if !reflect.DeepEqual(step.Subplan.Roots(), keys(KeyOf[LocalService]())) {
		t.Fatalf("roots of a run: %v", step.Subplan.Roots())
	}
	text := plan.String()
	for _, fragment := range []string{
		"\n  make distage.Subcontext[int] := subcontext() distage.Subcontext[int] (",
		"\n    each run, for distage.LocalService:\n      import *distage.GlobalService\n      local distage.Arg\n      make distage.LocalService := gore.NewLocalServiceGood(*distage.GlobalService, distage.Arg) *distage.localServiceGood (",
		"\n  make string := ",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("the rendering lacks %q:\n%s", fragment, text)
		}
	}
}

func TestSubcontextPlanningFailures(t *testing.T) {
	sub := MakeSubcontext[int](ModuleOf(
		Make[LocalService]().From(NewLocalServiceGood),
	)).ExtractWith(localSum)
	atNeeds := nextLine()
	needs := Make[LocalService]().From(NewLocalServiceGood)
	missing := ModuleOf(Make[*GlobalServiceDependency]().FromValue(nil), Make[*GlobalService]().From(NewGlobalService),
		MakeSubcontext[int](ModuleOf(needs)).ExtractWith(localSum))
	// a key that neither the subcontext nor the module binds is missing when the module is planned
	is := planIssues(t, missing, Activate(), KeyOf[Subcontext[int]]())
	if len(is) != 1 || is[0].Kind != MissingBinding || is[0].Key != KeyOf[Arg]() {
		t.Fatalf("issues = %v", is)
	}
	if keysString(is[0].Path, " > ") != "distage.Subcontext[int] > distage.LocalService > distage.Arg" || len(is[0].Bindings) != 1 || is[0].Bindings[0].Origin.Line != atNeeds {
		t.Fatalf("issue = %v", is[0])
	}
	// the verifier says the same, without an activation
	r := NewInjector().Verify(missing, Roots(KeyOf[Subcontext[int]]()))
	if len(r.Failures) != 1 || r.Failures[0].Kind != MissingBinding || r.Failures[0].Key != KeyOf[Arg]() || keysString(r.Failures[0].Path, " > ") != keysString(is[0].Path, " > ") {
		t.Fatalf("verification:\n%s", r)
	}
	// a component of the module that the runs need cannot itself need the subcontext
	cyclic := ModuleOf(sub,
		Make[*GlobalService]().From(func(Subcontext[int]) *GlobalService { return nil }),
		Make[Arg]().FromValue(Arg{}))
	is = planIssues(t, cyclic, Activate(), KeyOf[Subcontext[int]]())
	if len(is) != 1 || is[0].Kind != DependencyCycle || keysString(is[0].Cycle, " > ") != "distage.Subcontext[int] > distage.LocalService > *distage.GlobalService" {
		t.Fatalf("issues = %v", is)
	}
	// an unused binding inside a subcontext; a module shared by two subcontexts
	shared := ModuleOf(
		Make[string]().Tagged(repoAxis.Is("prod")).FromValue("p"),
		Make[string]().Tagged(repoAxis.Is("dummy")).FromValue("d"),
		Make[string]().FromValue("default"),
	)
	two := ModuleOf(
		MakeSubcontext[string](shared).Named("a").Tagged(worldAxis.Is("real")),
		MakeSubcontext[string](shared).Named("a").Tagged(worldAxis.Is("mock")),
	)
	r = NewInjector().Verify(two, Roots(NamedKey[Subcontext[string]]("a")))
	if r.OK() || len(r.Failures) != 0 || len(r.Unused) != 1 || len(r.Unused[0].Tags) != 0 {
		t.Fatalf("verification:\n%s", r)
	}
	// One module serves two subcontexts. Its default is selected in the first, under dummy, and
	// never in the second, which exists under prod only: selected somewhere is not unused.
	prod, real, mock := repoAxis.Is("prod"), worldAxis.Is("real"), worldAxis.Is("mock")
	fork := ModuleOf(Make[string]().Tagged(prod).FromValue("p"), Make[string]().FromValue("default"))
	uneven := ModuleOf(
		MakeSubcontext[string](fork).Named("a").Tagged(real),
		MakeSubcontext[string](fork).Named("a").Tagged(mock, prod),
	)
	root := Roots(NamedKey[Subcontext[string]]("a"))
	if r := NewInjector().Verify(uneven, root, Exclude(mock, repoAxis.Is("dummy"))); !r.OK() {
		t.Fatalf("verification:\n%s", r)
	}
	// without the first subcontext nothing selects the default
	if r := NewInjector().Verify(uneven, root, Exclude(mock, repoAxis.Is("dummy")), Exclude(real)); r.OK() || len(r.Unused) != 1 || len(r.Unused[0].Tags) != 0 {
		t.Fatalf("verification:\n%s", r)
	}
}

// ---- definitions ----

func TestSubcontextDefinitions(t *testing.T) {
	inner := ModuleOf(Make[int]().FromValue(1))
	at := nextLine()
	base := MakeSubcontext[int](inner)
	b := only(t, base)
	if b.Key != KeyOf[Subcontext[int]]() || b.Kind != MakeBinding || b.Err != nil || b.Origin.Line != at {
		t.Fatalf("binding = %v", b)
	}
	if m, locals, ok := b.Subcontext(); !ok || len(locals) != 0 || len(m.Bindings()) != 1 {
		t.Fatalf("Subcontext() = %v %v %v", m, locals, ok)
	}
	// every step is a definition of its own and leaves the one it started from as it was
	named := base.Named("n").Tagged(repoAxis.Is("prod")).LocalDependency(KeyOf[string]())
	more := named.LocalDependency(KeyOf[bool]())
	other := named.LocalDependency(KeyOf[float64]())
	if _, locals, _ := only(t, more).Subcontext(); !reflect.DeepEqual(locals, keys(KeyOf[string](), KeyOf[bool]())) {
		t.Fatalf("locals = %v", locals)
	}
	if _, locals, _ := only(t, other).Subcontext(); !reflect.DeepEqual(locals, keys(KeyOf[string](), KeyOf[float64]())) {
		t.Fatalf("locals = %v", locals)
	}
	if nb := only(t, named); nb.Key != NamedKey[Subcontext[int]]("n") || tagString(nb) != "repo:prod" {
		t.Fatalf("named = %v", nb)
	}
	if n := len(ModuleOf(base, named, more, other, base, more).Bindings()); n != 4 {
		t.Fatalf("%d bindings, want 4", n)
	}
	if only(t, base).Key != KeyOf[Subcontext[int]]() {
		t.Fatal("a derived definition changed the one it was derived from")
	}
	// grown one key at a time, then two siblings: what is derived from the first later must not
	// see what the second was given
	grown := base
	for _, k := range []Key{str("a"), str("b"), str("c")} {
		grown = grown.LocalDependency(k)
	}
	first, second := grown.LocalDependency(str("first")), grown.LocalDependency(str("second"))
	_ = second
	if _, locals, _ := only(t, first.Named("later")).Subcontext(); keysString(locals, " ") != "string@a string@b string@c string@first" {
		t.Fatalf("local dependencies leaked between siblings: %v", locals)
	}

	wantDefErr(t, "extractor of another type", MakeSubcontext[int](inner).ExtractWith(func() string { return "" }), "ExtractWith: ")
	wantDefErr(t, "extractor that is no function", MakeSubcontext[int](inner).ExtractWith(42), "ExtractWith: ")
	wantDefErr(t, "local dependency without a type", MakeSubcontext[int](inner).LocalDependency(Key{}), "local dependency: the key has no type")
	wantDefErr(t, "context as a local dependency", MakeSubcontext[int](inner).LocalDependency(KeyOf[context.Context]()), "local dependency: context.Context")
	wantDefErr(t, "a mistake in the module of a subcontext", MakeSubcontext[int](ModuleOf(Make[int]().From("no function"))), "must be a function")
	wantDefErr(t, "bad tag", MakeSubcontext[int](inner).Tagged(repoAxis.Is("x")), "not a choice")
	wantValid(t, "a later ExtractWith replaces a faulty one", MakeSubcontext[int](inner).ExtractWith(42).ExtractWith(func(i int) int { return i }))
	wantValid(t, "zero SubcontextDSL", SubcontextDSL[int]{})
	// an axis that only the module of a subcontext uses is an axis of the whole
	odd := DefineAxis("repo", "prod", "other")
	err := ModuleOf(Make[int]().Tagged(repoAxis.Is("prod")).FromValue(1),
		MakeSubcontext[int](ModuleOf(Make[int]().Tagged(odd.Is("other")).FromValue(2)))).Validate()
	if err == nil || !strings.Contains(err.Error(), `the axis "repo" is declared`) {
		t.Fatalf("err = %v", err)
	}
}
