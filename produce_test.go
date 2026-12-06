package distage

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/7mind/gore/internal/conformance"
)

// ---- helpers ----

// journal records what constructors and release functions did, in order.
type journal struct {
	mu     sync.Mutex
	events []string
}

func (j *journal) add(format string, args ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = append(j.events, fmt.Sprintf(format, args...))
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return strings.Join(j.events, ",")
}

func (j *journal) reset() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = nil
}

// res binds the named string key to a resource that records its acquisition and its release and
// depends on the given named string keys.
func res(j *journal, name string, deps ...string) BoundDSL[string] {
	ks := make([]Key, len(deps))
	for i, d := range deps {
		ks[i] = str(d)
	}
	return Make[string]().Named(name).FromResource(Resource[string](func() (string, func(), error) {
		j.add("open %s", name)
		return name, func() { j.add("close %s", name) }, nil
	}).AddDependency(ks...))
}

func mustProduce(t *testing.T, inj *Injector, m Module, a Activation, roots ...Key) *Locator {
	t.Helper()
	plan, err := inj.Plan(m, a, roots...)
	if err != nil {
		t.Fatalf("planning failed: %v", err)
	}
	loc, err := inj.Produce(context.Background(), plan)
	if err != nil {
		t.Fatalf("provisioning failed: %v", err)
	}
	return loc
}

func mustGet[T any](t *testing.T, l *Locator) T {
	t.Helper()
	v, err := Get[T](l)
	if err != nil {
		t.Fatalf("Get[%s]: %v", reflect.TypeFor[T](), err)
	}
	return v
}

var bg = context.Background()

// ---- producing and reading ----

func TestProduce(t *testing.T) {
	made := 0
	m := ModuleOf(
		Make[Repository]().Tagged(repoAxis.Is("prod")).From(func(d DSN) (*pgRepo, error) { made++; return NewPgRepo(d) }),
		Make[DSN]().FromValue("pg"),
		Make[*Logger]().Named("root").FromValue(&Logger{prefix: "log"}),
		Make[*Service]().From(Of[*Service](NewService).AnnotateArg(1, "root")),
		Make[int]().From(func() int { t.Error("a component that no root needs was made"); return 0 }),
	)
	inj := NewInjector()
	loc := mustProduce(t, inj, m, Activate(repoAxis.Is("prod")), KeyOf[*Service]())
	svc := mustGet[*Service](t, loc)
	repo := mustGet[Repository](t, loc)
	if svc.repo != repo || svc.repo.Get(7) != "pg/7" || svc.log.prefix != "log" || made != 1 {
		t.Fatalf("service = %+v, repository made %d times", svc, made)
	}
	if lg, err := GetNamed[*Logger](loc, "root"); err != nil || lg != svc.log {
		t.Fatalf("named component: %v %v", lg, err)
	}
	if v, ok := loc.Lookup(KeyOf[DSN]()); !ok || v != DSN("pg") {
		t.Fatalf("Lookup = %v %v", v, ok)
	}
	want := keys(KeyOf[DSN](), KeyOf[Repository](), NamedKey[*Logger]("root"), KeyOf[*Service]())
	if !reflect.DeepEqual(loc.Keys(), want) || loc.Parent() != nil || len(loc.Plan().Steps()) != 4 {
		t.Fatalf("keys = %v", loc.Keys())
	}
	// what no root needed does not exist
	if _, err := Get[int](loc); !errors.Is(err, ErrNoInstance) || !strings.Contains(err.Error(), "int") {
		t.Fatalf("err = %v", err)
	}
	if _, err := Get[*Logger](loc); !errors.Is(err, ErrNoInstance) {
		t.Fatalf("the unnamed key is another key: %v", err)
	}

	// every execution of a plan makes its own components
	again, err := inj.Produce(bg, loc.Plan())
	if err != nil || mustGet[*Service](t, again) == svc || made != 2 {
		t.Fatalf("second execution: err %v, repository made %d times", err, made)
	}
	if err := loc.Close(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := Get[*Service](loc); !errors.Is(err, ErrClosed) {
		t.Fatalf("Get after Close: %v", err)
	}
	if _, ok := loc.Lookup(KeyOf[DSN]()); ok {
		t.Fatal("Lookup after Close")
	}
	if mustGet[*Service](t, again).repo.Get(1) != "pg/1" {
		t.Fatal("closing one locator affected another")
	}

	var none *Locator
	if _, err := Get[int](none); err == nil || none.Close(bg) != nil || none.Keys() != nil || none.Plan() != nil || none.Parent() != nil {
		t.Fatal("a nil locator must be harmless")
	}
	if _, err := inj.Produce(bg, nil); err == nil {
		t.Fatal("a nil plan was accepted")
	}
}

func TestNilComponents(t *testing.T) {
	m := ModuleOf(
		Make[Repository]().FromValue(nil),
		Make[*Logger]().FromValue(nil),
		Many[Repository]().AddValue(nil).Add(func() Repository { return &pgRepo{dsn: "x"} }).Add(func() *pgRepo { return nil }),
		Make[string]().From(func(r Repository, l *Logger, all []Repository) string {
			return fmt.Sprint(r == nil, l == nil, len(all), all[0] == nil, all[1] != nil, all[2] != nil)
		}),
	)
	loc := mustProduce(t, NewInjector(), m, Activate(), KeyOf[string]())
	// a nil interface stays nil; a nil pointer inside an interface stays what it is
	if got := mustGet[string](t, loc); got != "true true 3 true true true" {
		t.Fatalf("got %s", got)
	}
	if r, err := Get[Repository](loc); err != nil || r != nil {
		t.Fatalf("nil interface component: %v %v", r, err)
	}
	if l, err := Get[*Logger](loc); err != nil || l != nil {
		t.Fatalf("nil pointer component: %v %v", l, err)
	}
}

func TestSetsAndModificationsAreProduced(t *testing.T) {
	prod := repoAxis.Is("prod")
	m := ModuleOf(
		Many[string]().Named("set").AddValue("a").AddValue("b").Tagged(prod).AddValue("c").Tagged(repoAxis.Is("dummy")).
			Add(Fn1(func(k string) string { return "<" + k + ">" }).AnnotateArg(0, "k")),
		Many[string]().Named("empty"),
		Make[string]().Named("k").FromValue("k"),
		Modify[string]().Named("k").By(func(s string) string { return s + "1" }),
		Modify[string]().Named("k").Tagged(prod).By(Fn2(func(s, e string) string { return s + e }).AnnotateArg(1, "extra")),
		Modify[string]().Named("k").Tagged(repoAxis.Is("dummy")).By(func(s string) string { return s + "X" }),
		Modify[string]().Named("k").By(func(s string) (string, error) { return s + "3", nil }),
		Make[string]().Named("extra").FromValue("2"),
	)
	loc := mustProduce(t, NewInjector(), m, Activate(prod), NamedKey[[]string]("set"), NamedKey[[]string]("empty"))
	set, err := GetNamed[[]string](loc, "set")
	// the elements in the order of their definition; the element sees the modified component
	if err != nil || strings.Join(set, " ") != "a b <k123>" {
		t.Fatalf("set = %v, %v", set, err)
	}
	if empty, err := GetNamed[[]string](loc, "empty"); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty set = %#v, %v", empty, err)
	}
	if k, _ := GetNamed[string](loc, "k"); k != "k123" {
		t.Fatalf("modified component = %s", k)
	}
}

// ---- releasing ----

func TestResourcesAreReleasedInReverseOrder(t *testing.T) {
	j := &journal{}
	m := ModuleOf(
		res(j, "a"), res(j, "b", "a"), res(j, "c"),
		Make[string]().Named("plain").FromValue("p"),
		Many[string]().Named("set").Add(Resource[string](func() (string, func() error) {
			j.add("open e")
			return "e", func() error { j.add("close e"); return nil }
		})),
		Make[string]().Named("root").From(Fn0(func() string { return "" }).AddDependency(str("c"), str("b"), NamedKey[[]string]("set"), str("plain"))),
		Modify[string]().Named("b").By(Resource[string](func(s string) (string, func(context.Context) error) {
			j.add("wrap b")
			return s + "'", func(context.Context) error { j.add("unwrap b"); return nil }
		})),
		res(j, "unused"),
	)
	loc := mustProduce(t, NewInjector(), m, Activate(), str("root"))
	if got := j.String(); got != "open a,open b,wrap b,open c,open e" {
		t.Fatalf("acquired: %s", got)
	}
	j.reset()
	if err := loc.Close(bg); err != nil {
		t.Fatal(err)
	}
	if got := j.String(); got != "close e,close c,unwrap b,close b,close a" {
		t.Fatalf("released: %s", got)
	}
	// closing again does nothing
	if err := loc.Close(bg); err != nil || j.String() != "close e,close c,unwrap b,close b,close a" {
		t.Fatalf("second Close: %v, %s", err, j)
	}
}

func TestEveryReleaseRunsAndFailuresAreReported(t *testing.T) {
	j := &journal{}
	boom := errors.New("boom")
	failing := func(name string, how func() error) BoundDSL[string] {
		return Make[string]().Named(name).FromResource(func() (string, func() error, error) {
			return name, func() error { j.add("close %s", name); return how() }, nil
		})
	}
	m := ModuleOf(
		res(j, "first"),
		failing("fails", func() error { return boom }),
		failing("panics", func() error { panic("bang") }),
		res(j, "last"),
		Make[int]().From(Fn0(func() int { return 0 }).AddDependency(str("first"), str("fails"), str("panics"), str("last"))),
	)
	loc := mustProduce(t, NewInjector(), m, Activate(), KeyOf[int]())
	j.reset()
	err := loc.Close(bg)
	if got := j.String(); got != "close last,close panics,close fails,close first" {
		t.Fatalf("released: %s", got)
	}
	errs := flatten(err)
	if len(errs) != 2 {
		t.Fatalf("two errors expected: %v", err)
	}
	var re *ReleaseError
	var pe *PanicError
	if !errors.As(errs[0], &re) || re.Key != str("panics") || !errors.As(errs[0], &pe) || pe.Value != "bang" || len(pe.Stack) == 0 {
		t.Errorf("first error = %v", errs[0])
	}
	if !errors.As(errs[1], &re) || re.Key != str("fails") || !errors.Is(err, boom) || !strings.Contains(err.Error(), "release of string@fails: boom") {
		t.Errorf("second error = %v", errs[1])
	}
}

// ---- failures ----

func TestAFailedConstructorReleasesWhatWasAcquired(t *testing.T) {
	j := &journal{}
	boom := errors.New("boom")
	build := func(failing Def) Module {
		return ModuleOf(res(j, "a"), res(j, "b", "a"), failing, res(j, "c", "fail"),
			Make[int]().From(Fn0(func() int { return 0 }).AddDependency(str("b"), str("c"))))
	}

	// an error
	at := nextLine()
	byError := Make[string]().Named("fail").From(func() (string, error) { j.add("try"); return "", boom })
	plan, err := NewInjector().Plan(build(byError), Activate(), KeyOf[int]())
	if err != nil {
		t.Fatal(err)
	}
	loc, err := NewInjector().Produce(bg, plan)
	var pe *ProvisioningError
	if loc != nil || !errors.As(err, &pe) {
		t.Fatalf("loc = %v, err = %v", loc, err)
	}
	if pe.Key != str("fail") || pe.Binding.Origin.Line != at || !errors.Is(err, boom) || pe.Cleanup != nil {
		t.Fatalf("error = %+v", pe)
	}
	if got := j.String(); got != "open a,open b,try,close b,close a" {
		t.Fatalf("events: %s", got)
	}
	if !strings.HasPrefix(err.Error(), "cannot make string@fail with gore.TestAFailedConstructorReleasesWhatWasAcquired.func") || !strings.HasSuffix(err.Error(), "): boom") {
		t.Errorf("message = %q", err)
	}

	// a panic becomes an error, after the cleanup
	j.reset()
	byPanic := Make[string]().Named("fail").From(func() string { panic(fmt.Sprintf("bad %d", 7)) })
	plan, _ = NewInjector().Plan(build(byPanic), Activate(), KeyOf[int]())
	_, err = NewInjector().Produce(bg, plan)
	var panicked *PanicError
	if !errors.As(err, &pe) || !errors.As(err, &panicked) || panicked.Value != "bad 7" || !strings.Contains(string(panicked.Stack), "produce_test.go") {
		t.Fatalf("err = %v", err)
	}
	if got := j.String(); got != "open a,open b,close b,close a" || !strings.Contains(err.Error(), "panic: bad 7") {
		t.Fatalf("events: %s, err: %v", got, err)
	}

	// a failing cleanup is reported next to the failure
	j.reset()
	leaky := Make[string]().Named("a").FromResource(func() (string, func() error) {
		return "a", func() error { j.add("close a"); return errors.New("leak") }
	})
	m := ModuleOf(leaky, res(j, "b", "a"), byError, res(j, "c", "fail"), Make[int]().From(Fn0(func() int { return 0 }).AddDependency(str("b"), str("c"))))
	plan, _ = NewInjector().Plan(m, Activate(), KeyOf[int]())
	_, err = NewInjector().Produce(bg, plan)
	var re *ReleaseError
	if !errors.As(err, &pe) || pe.Cleanup == nil || !errors.As(err, &re) || re.Key != str("a") || !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := j.String(); got != "open b,try,close b,close a" || !strings.Contains(err.Error(), "releasing what had been acquired also failed: release of string@a: leak") {
		t.Fatalf("events: %s, err: %v", got, err)
	}
}

func TestAConstructorThatEndsTheGoroutineLeaksNothing(t *testing.T) {
	j := &journal{}
	m := ModuleOf(res(j, "a"), res(j, "b", "a"),
		Make[int]().From(Fn0(func() int {
			// what t.FailNow does inside a constructor under test
			runtime.Goexit()
			return 0
		}).AddDependency(str("b"))))
	plan, err := NewInjector().Plan(m, Activate(), KeyOf[int]())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = NewInjector().Produce(bg, plan)
		t.Error("Produce returned although the goroutine was ended")
	}()
	<-done
	if got := j.String(); got != "open a,open b,close b,close a" {
		t.Fatalf("events: %s", got)
	}
}

// ---- the context ----

func TestContextOfProvisioning(t *testing.T) {
	j := &journal{}
	type ctxMark struct{}
	ctx, cancel := context.WithCancel(context.WithValue(bg, ctxMark{}, "mark"))
	defer cancel()

	// a constructor sees the context of the call
	seen := Make[string]().Named("seen").From(func(c context.Context) string { return c.Value(ctxMark{}).(string) })
	loc := mustProduceCtx(t, ctx, NewInjector(), ModuleOf(seen), str("seen"))
	if v, _ := GetNamed[string](loc, "seen"); v != "mark" {
		t.Fatalf("the constructor saw %q", v)
	}

	// cancellation between two steps stops provisioning; the cleanup gets a context that is not cancelled
	var cleanupErr error
	var hasDeadline bool
	watch := Make[string]().Named("watch").FromResource(func() (string, func(context.Context) error) {
		return "w", func(c context.Context) error {
			cleanupErr = c.Err()
			_, hasDeadline = c.Deadline()
			if c.Value(ctxMark{}) != "mark" {
				t.Error("the cleanup context lost the values of the context")
			}
			j.add("close watch")
			return nil
		}
	})
	stop := Make[string]().Named("stop").From(Fn0(func() string { cancel(); return "" }).AddDependency(str("watch")))
	m := ModuleOf(watch, stop, res(j, "after", "stop"), Make[int]().From(Fn0(func() int { return 0 }).AddDependency(str("after"))))
	for _, inj := range []*Injector{NewInjector(), NewInjector(CleanupTimeout(time.Minute))} {
		j.reset()
		var runCtx context.Context
		runCtx, cancel = context.WithCancel(context.WithValue(bg, ctxMark{}, "mark"))
		plan, err := inj.Plan(m, Activate(), KeyOf[int]())
		if err != nil {
			t.Fatal(err)
		}
		_, err = inj.Produce(runCtx, plan)
		cancel()
		var pe *ProvisioningError
		if !errors.As(err, &pe) || !errors.Is(err, context.Canceled) || pe.Key != str("after") || pe.Binding.Provider != nil {
			t.Fatalf("err = %v", err)
		}
		if got := j.String(); got != "close watch" || cleanupErr != nil || hasDeadline != (inj.cleanupTimeout > 0) {
			t.Fatalf("events: %s; cleanup context: err %v, deadline %v", got, cleanupErr, hasDeadline)
		}
		if !strings.HasPrefix(err.Error(), "cannot make string@after: context canceled") {
			t.Errorf("message = %q", err)
		}
	}

	// a context that is done already: nothing runs
	j.reset()
	done, cancelDone := context.WithCancel(bg)
	cancelDone()
	plan, _ := NewInjector().Plan(ModuleOf(res(j, "a")), Activate(), str("a"))
	if _, err := NewInjector().Produce(done, plan); !errors.Is(err, context.Canceled) || j.String() != "" {
		t.Fatalf("err = %v, events: %s", err, j)
	}
}

func mustProduceCtx(t *testing.T, ctx context.Context, inj *Injector, m Module, roots ...Key) *Locator {
	t.Helper()
	plan, err := inj.Plan(m, Activate(), roots...)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := inj.Produce(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// ---- parent locators ----

func TestInherit(t *testing.T) {
	j := &journal{}
	base := ModuleOf(res(j, "shared"), Make[*Logger]().FromValue(&Logger{prefix: "base"}))
	parent := mustProduce(t, NewInjector(), base, Activate(), str("shared"), KeyOf[*Logger]())

	app := ModuleOf(
		res(j, "own", "shared"),
		Make[string]().Named("root").From(Fn2(func(own string, l *Logger) string { return own + "/" + l.prefix }).AnnotateArg(0, "own")),
	)
	// without the parent the key is missing, and that is known at planning
	if is := planIssues(t, app, Activate(), str("root")); len(is) != 2 || is[0].Kind != MissingBinding {
		t.Fatalf("issues = %v", is)
	}
	inj := NewInjector(Inherit(parent))
	plan, err := inj.Plan(app, Activate(), str("root"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(plan.Imports(), keys(str("shared"), KeyOf[*Logger]())) {
		t.Fatalf("imports = %v", plan.Imports())
	}
	child, err := inj.Produce(bg, plan)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := GetNamed[string](child, "root"); v != "own/base" {
		t.Fatalf("root = %q", v)
	}
	// the child answers for what its parent has; it made only its own
	if v, err := GetNamed[string](child, "shared"); err != nil || v != "shared" {
		t.Fatalf("a component of the parent through the child: %q %v", v, err)
	}
	if !reflect.DeepEqual(child.Keys(), keys(str("own"), str("root"))) || child.Parent() != parent {
		t.Fatalf("keys of the child = %v", child.Keys())
	}
	// a second child of the same parent is independent of the first
	sibling, err := inj.Produce(bg, plan)
	if err != nil {
		t.Fatal(err)
	}
	j.reset()
	if err := child.Close(bg); err != nil || j.String() != "close own" {
		t.Fatalf("closing the child: %v, %s", err, j)
	}
	if v, err := GetNamed[string](sibling, "own"); err != nil || v != "own" {
		t.Fatalf("the sibling after the child was closed: %v", err)
	}
	// a binding of the module shadows the parent
	shadow := mustProduce(t, inj, ModuleOf(app, Make[string]().Named("shared").FromValue("local")), Activate(), str("shared"))
	if v, _ := GetNamed[string](shadow, "shared"); v != "local" || len(shadow.Plan().Imports()) != 0 {
		t.Fatalf("shadowed = %q", v)
	}
	// a grandchild sees both
	grand := mustProduce(t, NewInjector(Inherit(sibling)), ModuleOf(Make[int]().From(Fn2(func(a, b string) int { return len(a + b) }).AnnotateArg(0, "own").AnnotateArg(1, "shared"))), Activate(), KeyOf[int]())
	if n := mustGet[int](t, grand); n != len("ownshared") {
		t.Fatalf("grandchild = %d", n)
	}

	// a plan cannot be produced where its imports are not available
	if _, err := NewInjector().Produce(bg, plan); err == nil || !strings.Contains(err.Error(), "the plan imports string@shared, which the parent locator does not have") {
		t.Fatalf("err = %v", err)
	}
	// nor under a parent that is closed
	_ = sibling.Close(bg)
	_ = grand.Close(bg)
	if err := parent.Close(bg); err != nil {
		t.Fatal(err)
	}
	j.reset()
	if _, err := inj.Produce(bg, plan); !errors.Is(err, ErrClosed) || j.String() != "" {
		t.Fatalf("err = %v, events: %s", err, j)
	}
}

// ---- Run ----

func TestRun(t *testing.T) {
	j := &journal{}
	type mark struct{}
	ctx, cancel := context.WithCancel(context.WithValue(bg, mark{}, "m"))
	m := ModuleOf(
		res(j, "a"), res(j, "b", "a"),
		Make[*Logger]().FromValue(&Logger{prefix: "L"}),
		Make[string]().Named("watch").FromResource(func() (string, func(context.Context) error) {
			return "w", func(c context.Context) error { j.add("close watch, context done: %v", c.Err() != nil); return nil }
		}),
		Make[int]().From(func() int { t.Error("not a root"); return 0 }),
	)
	type params struct {
		B     string `di:"b"`
		Watch string `di:"watch"`
		Log   *Logger
	}
	boom := errors.New("boom")
	inj := NewInjector()

	// the parameters are the roots; the context is the context of the call
	err := inj.Run(ctx, m, Activate(), func(c context.Context, p params) error {
		j.add("run %s %s %s %v", p.B, p.Watch, p.Log.prefix, c.Value(mark{}))
		cancel() // the application ends; its components are released all the same
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := j.String(); got != "open a,open b,run b w L m,close watch, context done: false,close b,close a" {
		t.Fatalf("events: %s", got)
	}

	// a function without a result; a release that fails
	j.reset()
	leaky := ModuleOf(Make[string]().Named("x").FromResource(func() (string, func() error) { return "x", func() error { return boom } }))
	err = inj.Run(bg, leaky, Activate(), func(p struct {
		X string `di:"x"`
	}) {
		j.add("run %s", p.X)
	})
	var re *ReleaseError
	if !errors.As(err, &re) || j.String() != "run x" {
		t.Fatalf("err = %v, events: %s", err, j)
	}

	// a panic of the function passes through, after the components were released
	j.reset()
	func() {
		defer func() {
			if r := recover(); r != "stop" {
				t.Errorf("recovered %v", r)
			}
		}()
		_ = inj.Run(bg, m, Activate(), func(p params) { panic("stop") })
	}()
	if got := j.String(); !strings.HasSuffix(got, "close b,close a") {
		t.Fatalf("events after a panic: %s", got)
	}

	// failures before the function runs
	var pe *PlanningError
	if err := inj.Run(bg, m, Activate(), func(missing float64) {}); !errors.As(err, &pe) {
		t.Errorf("planning error expected: %v", err)
	}
	var pr *ProvisioningError
	failing := ModuleOf(Make[int]().From(func() (int, error) { return 0, boom }))
	if err := inj.Run(bg, failing, Activate(), func(int) { t.Error("ran") }); !errors.As(err, &pr) {
		t.Errorf("provisioning error expected: %v", err)
	}
	for name, fn := range map[string]any{
		"must return nothing or an error": func() int { return 0 },
		"must be a function":              42,
		"variadic":                        func(xs ...int) {},
		"is nil":                          nil,
	} {
		if err := inj.Run(bg, m, Activate(), fn); err == nil || !strings.Contains(err.Error(), name) || !strings.HasPrefix(err.Error(), "distage: Run: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// a nil injector runs like a new one
	var none *Injector
	if err := none.Run(bg, m, Activate(), func(l *Logger) error { return nil }); err != nil {
		t.Error(err)
	}
}

// ---- concurrency ----

func TestConcurrentUse(t *testing.T) {
	j := &journal{}
	m := ModuleOf(res(j, "a"), res(j, "b", "a"), Make[*Service]().From(NewService), Make[Repository]().FromValue(&pgRepo{}), Make[*Logger]().FromValue(&Logger{}))
	inj := NewInjector()
	plan, err := inj.Plan(m, Activate(), str("b"), KeyOf[*Service]())
	if err != nil {
		t.Fatal(err)
	}
	shared, err := inj.Produce(bg, plan)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				// one plan, many executions, at once
				loc, err := inj.Produce(bg, plan)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := Get[*Service](loc); err != nil {
					t.Error(err)
				}
				// many readers of one locator, at once
				if _, err := GetNamed[string](shared, "b"); err != nil {
					t.Error(err)
				}
				if err := loc.Close(bg); err != nil {
					t.Error(err)
				}
				// planning the same module at once
				if _, err := inj.Plan(m, Activate(), str("b")); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	// closing while others read: every Close but one does nothing
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = GetNamed[string](shared, "a")
			_ = shared.Close(bg)
		}()
	}
	wg.Wait()
	opened, closed := strings.Count(j.String(), "open "), strings.Count(j.String(), "close ")
	if opened != closed || opened != 2*(16*50+1) {
		t.Fatalf("%d acquisitions, %d releases", opened, closed)
	}
}

// ---- the gate: a failure injected at every operation ----

type failureMode int

const (
	noFailure failureMode = iota
	failWithError
	failWithPanic
)

// rig drives the providers of a generated module: it numbers their invocations, makes one of
// them fail, and records acquisitions and releases.
type rig struct {
	ops         int
	failAt      int
	mode        failureMode
	failRelease string // the id whose release fails
	events      []string
}

var errInjected = errors.New("injected failure")
var errInjectedRelease = errors.New("injected release failure")

func (r *rig) start(failAt int, mode failureMode, failRelease string) {
	r.ops, r.failAt, r.mode, r.failRelease, r.events = 0, failAt, mode, failRelease, nil
}

// op is called by every provider when it runs.
func (r *rig) op(id string) error {
	n := r.ops
	r.ops++
	if n == r.failAt {
		switch r.mode {
		case failWithError:
			return errInjected
		case failWithPanic:
			panic("injected panic")
		}
	}
	r.events = append(r.events, "acq "+id)
	return nil
}

func (r *rig) release(id string) func() error {
	return func() error {
		r.events = append(r.events, "rel "+id)
		if id == r.failRelease {
			return errInjectedRelease
		}
		return nil
	}
}

// holdsResource decides, from the id alone, whether a provider of the rig acquires something.
func holdsResource(id string) bool {
	sum := 0
	for _, c := range id {
		sum += int(c)
	}
	return sum%3 != 0
}

// rigModule builds the module of a conformance model whose providers are driven by the rig. The
// component of a key is the id of its binding followed by the ids of its modifications.
func rigModule(m *conformance.Model, r *rig) (Module, map[string]Axis[string], func(string) Key, map[*Binding]string) {
	ids := map[*Binding]string{}
	axes := map[string]Axis[string]{}
	for name, choices := range m.Axes {
		axes[name] = DefineAxis(name, choices...)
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
			tags[i] = axes[tag.Axis].Is(tag.Value)
		}
		deps := make([]Key, len(b.Deps))
		for i, d := range b.Deps {
			deps[i] = key(d)
		}
		var made, modified Functoid[string]
		if holdsResource(id) {
			made = Resource[string](func() (string, func() error, error) {
				if err := r.op(id); err != nil {
					return "", nil, err
				}
				return id, r.release(id), nil
			})
			modified = Resource[string](func(s string) (string, func() error, error) {
				if err := r.op(id); err != nil {
					return "", nil, err
				}
				return s + "+" + id, r.release(id), nil
			})
		} else {
			made = FnE0(func() (string, error) { return id, r.op(id) })
			modified = FnE1(func(s string) (string, error) { return s + "+" + id, r.op(id) })
		}
		var def Def
		at := 0
		switch b.Kind {
		case conformance.Plain:
			def = Make[string]().Named(b.Key).Tagged(tags...).From(made.AddDependency(deps...))
		case conformance.Mutator:
			def = Modify[string]().Named(b.Key).Tagged(tags...).By(modified.AddDependency(deps...))
		case conformance.SetElement:
			def, at = Many[string]().Named(b.Key).Add(made.AddDependency(deps...)).Tagged(tags...), 1
		}
		ids[def.defs()[at]] = id
		defs = append(defs, def)
	}
	return ModuleOf(defs...), axes, key, ids
}

func sameStrings(a, b []string) bool {
	return strings.Join(a, "\x00") == strings.Join(b, "\x00") && len(a) == len(b)
}

func reversed(xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[len(xs)-1-i] = x
	}
	return out
}

// split separates the acquisitions from the releases that must all come after them.
func splitEvents(t *testing.T, events []string) (acquired, released []string) {
	t.Helper()
	for _, e := range events {
		id := e[4:]
		switch {
		case strings.HasPrefix(e, "acq ") && len(released) == 0:
			acquired = append(acquired, id)
		case strings.HasPrefix(e, "rel "):
			released = append(released, id)
		default:
			t.Fatalf("an acquisition after a release: %v", events)
		}
	}
	return acquired, released
}

func resourcesOf(ids []string) []string {
	var out []string
	for _, id := range ids {
		if holdsResource(id) {
			out = append(out, id)
		}
	}
	return out
}

// TestFailureAtEveryOperation is the gate of provisioning. For random modules and every complete
// activation under which they can be planned, every invocation of a provider is made to fail in
// turn, by an error and by a panic. Each time everything that was acquired before the failure,
// and nothing else, must be released, in the reverse order of acquisition, and nothing may run
// after the failure. The same is checked for closing a locator, with a release that fails.
func TestFailureAtEveryOperation(t *testing.T) {
	gen := rand.New(rand.NewSource(5))
	inj := NewInjector()
	var plans, failures, withRelease int
	for i := 0; i < 400; i++ {
		model := conformance.Generate(gen, fmt.Sprintf("m%d", i), conformance.GenOptions{Sets: true, Mutators: true, MaxKeys: 7})
		r := &rig{}
		module, axes, key, ids := rigModule(model, r)
		roots := make([]Key, len(model.Roots))
		for i, root := range model.Roots {
			roots[i] = key(root)
		}
		for _, act := range model.Activations(false) {
			var choices []Choice
			for axis, value := range act {
				choices = append(choices, axes[axis].Is(value))
			}
			plan, err := inj.Plan(module, Activate(choices...), roots...)
			if err != nil {
				continue // not every generated module can be planned under every activation
			}
			plans++

			// no failure: what the plan says is what is made, in its order
			r.start(-1, noFailure, "")
			loc, err := inj.Produce(bg, plan)
			if err != nil {
				t.Fatalf("model %d under %s: %v", i, act, err)
			}
			all, released := splitEvents(t, r.events)
			if len(released) != 0 {
				t.Fatalf("model %d under %s: released before Close: %v", i, act, r.events)
			}
			var planned []string // the ids in the order of the plan
			for _, s := range plan.steps {
				var want []string
				for _, b := range append(append([]*Binding{s.binding}, s.modifications...), s.elements...) {
					if b != nil {
						want = append(want, ids[b])
					}
				}
				planned = append(planned, want...)
				// the component is what the plan says: the binding, then its modifications in
				// order; for a set, its elements in order
				v, _ := loc.find(s.key)
				switch s.kind {
				case SetStep:
					if got := v.([]string); strings.Join(got, "+") != strings.Join(want, "+") {
						t.Fatalf("model %d: set %s = %v, planned %v", i, s.key, got, want)
					}
				case MakeStep:
					if v.(string) != strings.Join(want, "+") {
						t.Fatalf("model %d: %s = %q, planned %v", i, s.key, v, want)
					}
				}
			}
			if !sameStrings(all, planned) {
				t.Fatalf("model %d under %s: ran %v, the plan lists %v", i, act, all, planned)
			}
			total := r.ops
			held := resourcesOf(all)
			failRelease := ""
			if len(held) > 0 {
				failRelease = held[gen.Intn(len(held))]
				withRelease++
			}
			r.failRelease = failRelease
			r.events = nil
			err = loc.Close(bg)
			if !sameStrings(r.events, prefixed("rel ", reversed(held))) {
				t.Fatalf("model %d under %s: Close released %v, acquired were %v", i, act, r.events, held)
			}
			if (failRelease != "") != errors.Is(err, errInjectedRelease) {
				t.Fatalf("model %d: the failure of a release was not reported: %v", i, err)
			}

			// a failure at every operation
			for failAt := 0; failAt < total; failAt++ {
				for _, mode := range []failureMode{failWithError, failWithPanic} {
					failures++
					r.start(failAt, mode, failRelease)
					loc, err := inj.Produce(bg, plan)
					var pe *ProvisioningError
					if loc != nil || !errors.As(err, &pe) {
						t.Fatalf("model %d under %s, failure at %d: loc %v, err %v", i, act, failAt, loc, err)
					}
					var panicked *PanicError
					if (mode == failWithError) != errors.Is(err, errInjected) || (mode == failWithPanic) != errors.As(pe.Err, &panicked) {
						t.Fatalf("model %d, failure at %d: wrong error %v", i, failAt, err)
					}
					acquired, released := splitEvents(t, r.events)
					if !sameStrings(acquired, all[:failAt]) {
						t.Fatalf("model %d under %s, failure at %d: ran %v, the first %d of %v expected", i, act, failAt, acquired, failAt, all)
					}
					want := reversed(resourcesOf(acquired))
					if !sameStrings(released, want) {
						t.Fatalf("model %d under %s, failure at %d: released %v, want %v", i, act, failAt, released, want)
					}
					if r.ops != failAt+1 {
						t.Fatalf("model %d, failure at %d: %d operations ran", i, failAt, r.ops)
					}
					failedRelease := false
					for _, id := range released {
						failedRelease = failedRelease || id == failRelease
					}
					if failedRelease != (pe.Cleanup != nil) || failedRelease != errors.Is(err, errInjectedRelease) {
						t.Fatalf("model %d, failure at %d: cleanup error %v, release of %s was to fail: %v", i, failAt, pe.Cleanup, failRelease, failedRelease)
					}
				}
			}
		}
	}
	t.Logf("%d plans, %d injected failures, %d plans with a failing release", plans, failures, withRelease)
	if plans < 300 || failures < 2000 {
		t.Fatalf("the test lost its subject: %d plans, %d failures", plans, failures)
	}
}

func prefixed(prefix string, xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = prefix + x
	}
	return out
}
