package distage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/7mind/gore/internal/gen"
)

// ---- fixtures ----

type Repository interface{ Get(id int) string }

type pgRepo struct{ dsn string }

func (r *pgRepo) Get(id int) string { return fmt.Sprintf("%s/%d", r.dsn, id) }

type Logger struct{ prefix string }
type DSN string
type Service struct {
	repo Repository
	log  *Logger
}

func NewPgRepo(dsn DSN) (*pgRepo, error) {
	if dsn == "" {
		return nil, errors.New("empty dsn")
	}
	return &pgRepo{dsn: string(dsn)}, nil
}

func NewService(repo Repository, log *Logger) *Service { return &Service{repo: repo, log: log} }

// world is a lookup over a fixed set of instances.
func world(vals map[Key]any) func(Key) (any, bool) {
	return func(k Key) (any, bool) { v, ok := vals[k]; return v, ok }
}

func mustProvider[T any](t *testing.T, f Functoid[T]) *Provider {
	t.Helper()
	p, err := f.Provider()
	if err != nil {
		t.Fatalf("unexpected construction error: %v", err)
	}
	return p
}

func mustFail[T any](t *testing.T, what string, f Functoid[T], fragment string) {
	t.Helper()
	_, err := f.Provider()
	if err == nil {
		t.Errorf("%s: accepted", what)
	} else if !strings.Contains(err.Error(), fragment) {
		t.Errorf("%s: error %q does not mention %q", what, err, fragment)
	}
}

func call(t *testing.T, p *Provider, vals map[Key]any) any {
	t.Helper()
	v, _, err := p.invoke(context.Background(), world(vals))
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	return v
}

func keys(ks ...Key) []Key { return ks }

// ---- extraction ----

func TestOfExtractsDependenciesWithoutCallingTheConstructor(t *testing.T) {
	called := false
	ctor := func(repo Repository, log *Logger) *Service { called = true; return NewService(repo, log) }
	p := mustProvider(t, Of[*Service](ctor))
	if called {
		t.Fatal("extraction called the constructor")
	}
	if got, want := p.Dependencies(), keys(KeyOf[Repository](), KeyOf[*Logger]()); !reflect.DeepEqual(got, want) {
		t.Fatalf("dependencies = %v, want %v", got, want)
	}
	if p.Out() != reflect.TypeFor[*Service]() || p.Resource() {
		t.Fatalf("out = %v, resource = %v", p.Out(), p.Resource())
	}
	lg := &Logger{prefix: "x"}
	s := call(t, p, map[Key]any{KeyOf[Repository](): &pgRepo{dsn: "d"}, KeyOf[*Logger](): lg}).(*Service)
	if s.log != lg || s.repo.Get(1) != "d/1" {
		t.Fatalf("service = %+v", s)
	}
	if !strings.Contains(p.String(), "(distage.Repository, *distage.Logger) *distage.Service") {
		t.Fatalf("String() = %q", p.String())
	}
	if !strings.HasSuffix(mustProvider(t, Of[*Service](NewService)).Name(), ".NewService") {
		t.Fatalf("Name() = %q", mustProvider(t, Of[*Service](NewService)).Name())
	}
}

func TestInterfaceBindingIsExplicitAndChecked(t *testing.T) {
	// a concrete result assignable to the interface is accepted, checked without a call
	mustProvider(t, Of[Repository](NewPgRepo))
	mustFail(t, "result not assignable", Of[Repository](NewService), "not assignable")
	// typed adapters are exact: FnE1(NewPgRepo) is a Functoid[*pgRepo], the compiler would refuse it as a Functoid[Repository]
	var _ Functoid[*pgRepo] = FnE1(NewPgRepo)
}

func TestMalformedConstructorsAreRejectedAtExtraction(t *testing.T) {
	var nilFn func() *Logger
	cases := map[string]struct {
		fn       any
		fragment string
	}{
		"nil":                 {nil, "nil"},
		"typed nil function":  {nilFn, "nil"},
		"not a function":      {42, "must be a function"},
		"variadic":            {func(xs ...int) *Logger { return nil }, "variadic"},
		"no result":           {func() {}, "no value"},
		"only an error":       {func() error { return nil }, "no value"},
		"three results":       {func() (*Logger, int, error) { return nil, 0, nil }, "unsupported results"},
		"second not an error": {func() (*Logger, int) { return nil, 0 }, "unsupported results"},
		"resource shape":      {func() (*Logger, func(), error) { return nil, nil, nil }, "FromResource"},
		"lifecycle result":    {func() Lifecycle[*Logger] { return Lifecycle[*Logger]{} }, "FromResource"},
		"error as the value":  {func() (error, error) { return nil, nil }, "only an error"},
		"tagged unexported field": {func(p struct {
			x int `di:"x"`
		}) *Logger {
			return nil
		}, "not exported"},
	}
	for name, c := range cases {
		mustFail(t, name, Of[*Logger](c.fn), c.fragment)
	}
	mustFail(t, "typed nil adapter", Fn0(nilFn), "nil")
	mustFail(t, "zero functoid", Functoid[int]{}, "zero Functoid")
}

func TestConstructorErrorPropagates(t *testing.T) {
	for name, f := range map[string]Functoid[Repository]{
		"reflective": Of[Repository](NewPgRepo),
		"typed":      Map(FnE1(NewPgRepo), func(r *pgRepo) Repository { return r }),
	} {
		_, _, err := mustProvider(t, f).invoke(context.Background(), world(map[Key]any{KeyOf[DSN](): DSN("")}))
		if err == nil || err.Error() != "empty dsn" {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	_, _, err := mustProvider(t, Of[*Service](NewService)).invoke(context.Background(), world(nil))
	if err == nil || !strings.Contains(err.Error(), "no instance of distage.Repository") {
		t.Fatalf("missing instance: %v", err)
	}
}

// A nil interface value loses its static type when it is stored as `any`. Both the reflective and
// the typed path must hand the constructor a nil of the parameter's interface type, and must keep a
// typed nil pointer inside an interface as what it is.
func TestNilInterfaceAndTypedNil(t *testing.T) {
	var seen Repository = &pgRepo{}
	ctor := func(r Repository, l *Logger) string {
		seen = r
		return fmt.Sprintf("%v/%v", r == nil, l == nil)
	}
	for name, f := range map[string]Functoid[string]{"reflective": Of[string](ctor), "typed": Fn2(ctor)} {
		p := mustProvider(t, f)
		if v := call(t, p, map[Key]any{KeyOf[Repository](): nil, KeyOf[*Logger](): (*Logger)(nil)}); v != "true/true" || seen != nil {
			t.Fatalf("%s: nil interface: %v, seen %v", name, v, seen)
		}
		if v := call(t, p, map[Key]any{KeyOf[Repository](): (*pgRepo)(nil), KeyOf[*Logger](): &Logger{}}); v != "false/false" {
			t.Fatalf("%s: typed nil: %v", name, v)
		}
	}
}

func TestTypedAdaptersInferTheirTypeParameters(t *testing.T) {
	p := mustProvider(t, Fn2(NewService))
	if !reflect.DeepEqual(p.Dependencies(), keys(KeyOf[Repository](), KeyOf[*Logger]())) || p.Out() != reflect.TypeFor[*Service]() {
		t.Fatalf("Fn2: %v -> %v", p.Dependencies(), p.Out())
	}
	if !strings.HasSuffix(p.Name(), ".NewService") {
		t.Fatalf("name = %q", p.Name())
	}
	if v := call(t, mustProvider(t, Fn0(func() int { return 7 })), nil); v != 7 {
		t.Fatalf("Fn0: %v", v)
	}
	ten := Fn10(func(a, b, c, d, e, f, g, h, i, j int) int { return a + b + c + d + e + f + g + h + i + j })
	if v := call(t, mustProvider(t, ten), map[Key]any{KeyOf[int](): 3}); v != 30 {
		t.Fatalf("Fn10: %v", v)
	}
	if len(mustProvider(t, ten).Params()) != 10 || len(mustProvider(t, ten).Dependencies()) != 1 {
		t.Fatal("Fn10: ten positions, one dependency expected")
	}
}

// The generated file must be what the generator produces now.
func TestGeneratedAdaptersAreCurrent(t *testing.T) {
	want, err := gen.Adapters()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("functoid_arity_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("functoid_arity_gen.go is stale: run `go generate ./...`")
	}
}

// ---- names ----

func TestRepeatedTypesAndNames(t *testing.T) {
	type Replication struct{ primary, replica *pgRepo }
	ctor := func(primary, replica *pgRepo) *Replication { return &Replication{primary, replica} }

	base := Of[*Replication](ctor)
	p := mustProvider(t, base)
	if len(p.Params()) != 2 || len(p.Dependencies()) != 1 {
		t.Fatalf("two positions and one dependency expected: %v / %v", p.Params(), p.Dependencies())
	}
	mustFail(t, "ambiguous type", AnnotateType[*pgRepo](base, "primary"), "2 unnamed parameters")
	mustFail(t, "absent type", AnnotateType[*Logger](base, "x"), "0 unnamed parameters")
	mustFail(t, "position out of range", AnnotateArg(base, 2, "x"), "no parameter 2")
	mustFail(t, "negative position", base.AnnotateArg(-1, "x"), "no parameter -1")
	mustFail(t, "empty name", AnnotateArg(base, 0, ""), "must not be empty")

	named := base.AnnotateArg(0, "primary").AnnotateArg(1, "replica")
	pn := mustProvider(t, named)
	want := keys(NamedKey[*pgRepo]("primary"), NamedKey[*pgRepo]("replica"))
	if !reflect.DeepEqual(pn.Dependencies(), want) {
		t.Fatalf("dependencies = %v", pn.Dependencies())
	}
	a, b := &pgRepo{dsn: "a"}, &pgRepo{dsn: "b"}
	r := call(t, pn, map[Key]any{want[0]: a, want[1]: b}).(*Replication)
	if r.primary != a || r.replica != b {
		t.Fatalf("arguments swapped: %+v", r)
	}
	if p.Params()[0].Key.Name != "" {
		t.Fatal("annotation mutated its operand")
	}

	// once one of two parameters is named, the type identifies the other
	one := mustProvider(t, AnnotateType[*pgRepo](base.AnnotateArg(0, "primary"), "replica"))
	if !reflect.DeepEqual(one.Dependencies(), want) {
		t.Fatalf("dependencies = %v", one.Dependencies())
	}
	if k := NamedKey[*pgRepo]("primary"); k.String() != "*distage.pgRepo@primary" || KeyOf[int]().Named("n") != NamedKey[int]("n") {
		t.Fatalf("key rendering: %s", k)
	}
}

// ---- combinators ----

func TestCombinatorsPreserveDependenciesAndPositions(t *testing.T) {
	fa := Fn2(func(d DSN, l *Logger) string { return string(d) + ":" + l.prefix })
	fb := Fn2(func(l *Logger, n int) string { return fmt.Sprintf("%s#%d", l.prefix, n) })
	calls := 0
	z := Map2(fa.AddDependency(KeyOf[float64]()), fb, func(a, b string) string { calls++; return a + "|" + b })
	p := mustProvider(t, z)

	var got []string
	for _, prm := range p.Params() {
		got = append(got, prm.Key.String())
	}
	if strings.Join(got, ",") != "distage.DSN,*distage.Logger,float64,*distage.Logger,int" {
		t.Fatalf("params = %v", got)
	}
	if len(p.Dependencies()) != 4 || !p.Params()[2].Unused() {
		t.Fatalf("dependencies = %v", p.Dependencies())
	}
	lookups := map[Key]int{}
	w := world(map[Key]any{KeyOf[DSN](): DSN("d"), KeyOf[*Logger](): &Logger{prefix: "L"}, KeyOf[int](): 7, KeyOf[float64](): 1.5})
	v, _, err := p.invoke(context.Background(), func(k Key) (any, bool) { lookups[k]++; return w(k) })
	if err != nil || v != "d:L|L#7" || calls != 1 {
		t.Fatalf("v=%v err=%v calls=%d", v, err, calls)
	}
	if lookups[KeyOf[float64]()] != 0 {
		t.Fatal("an added dependency was fetched: it must only be declared")
	}

	// a functoid zipped with itself: one dependency, two computations
	n := 0
	counted := Fn1(func(l *Logger) int { n++; return n })
	zz := mustProvider(t, Zip(counted, counted))
	pair, _, err := zz.invoke(context.Background(), w)
	if err != nil || len(zz.Dependencies()) != 1 || pair.(Pair[int, int]) != (Pair[int, int]{1, 2}) {
		t.Fatalf("pair=%v deps=%v err=%v", pair, zz.Dependencies(), err)
	}

	// Ap and FlatAp: the side that produces the function contributes its dependencies statically
	mk := Fn1(func(n int) func(string) string { return func(s string) string { return strings.Repeat(s, n) } })
	for name, f := range map[string]Functoid[string]{"Ap": Ap(mk, Pure("ab")), "FlatAp": FlatAp(Pure("ab"), mk)} {
		pp := mustProvider(t, f)
		if v := call(t, pp, map[Key]any{KeyOf[int](): 2}); v != "abab" || !reflect.DeepEqual(pp.Dependencies(), keys(KeyOf[int]())) {
			t.Fatalf("%s: v=%v deps=%v", name, v, pp.Dependencies())
		}
	}

	// an error of the inner computation short-circuits Map
	failing := Map(Of[Repository](NewPgRepo), func(r Repository) string { t.Fatal("mapped over a failure"); return "" })
	if _, _, err := mustProvider(t, failing).invoke(context.Background(), world(map[Key]any{KeyOf[DSN](): DSN("")})); err == nil {
		t.Fatal("error lost by Map")
	}
	// a construction error survives composition
	mustFail(t, "Map over a bad functoid", Map(Of[int]("not a function"), func(i int) int { return i }), "must be a function")
	mustFail(t, "Map2 over a bad functoid", Map2(Pure(1), Of[int](nil), func(a, b int) int { return a }), "nil")
	mustFail(t, "nil mapping function", Map[int, int](Pure(1), nil), "nil")
	mustFail(t, "AddDependency on a context", Pure(1).AddDependency(KeyOf[context.Context]()), "context.Context")

	// Identity and IdentityKey summon components
	if id := mustProvider(t, Identity[*Logger]()); !reflect.DeepEqual(id.Dependencies(), keys(KeyOf[*Logger]())) {
		t.Fatal(id.Dependencies())
	}
	ref := mustProvider(t, IdentityKey[Repository](NamedKey[*pgRepo]("main")))
	repo := &pgRepo{dsn: "m"}
	if v := call(t, ref, map[Key]any{NamedKey[*pgRepo]("main"): repo}); v != any(repo) {
		t.Fatalf("reference returned %v", v)
	}
	mustFail(t, "reference to an unrelated type", IdentityKey[Repository](KeyOf[*Logger]()), "not assignable")
}

// ---- parameter objects ----

type ReplicationParams struct {
	Primary *pgRepo `di:"primary"`
	Replica *pgRepo `di:"replica"`
	Log     *Logger
	Skipped int `di:"-"`
	private int
}

func TestStructTagsNameDependencies(t *testing.T) {
	want := keys(NamedKey[*pgRepo]("primary"), NamedKey[*pgRepo]("replica"), KeyOf[*Logger]())
	a, b := &pgRepo{dsn: "a"}, &pgRepo{dsn: "b"}
	vals := map[Key]any{want[0]: a, want[1]: b, want[2]: (*Logger)(nil)}

	p := mustProvider(t, StructOf[ReplicationParams]())
	if !reflect.DeepEqual(p.Dependencies(), want) {
		t.Fatalf("dependencies = %v", p.Dependencies())
	}
	if rp := call(t, p, vals).(ReplicationParams); rp.Primary != a || rp.Replica != b || rp.Log != nil || rp.Skipped != 0 {
		t.Fatalf("struct = %+v", rp)
	}
	if rp := call(t, mustProvider(t, StructOf[*ReplicationParams]()), vals).(*ReplicationParams); rp.Replica != b {
		t.Fatalf("pointer = %+v", rp)
	}
	mustFail(t, "not a struct", StructOf[int](), "neither a struct")

	// a tagged struct as the parameter of an ordinary constructor is filled field by field,
	// on the reflective path and on the typed one
	ctor := func(p ReplicationParams, n int) string {
		return fmt.Sprintf("%s>%s#%d", p.Primary.dsn, p.Replica.dsn, n)
	}
	vals[KeyOf[int]()] = 5
	for name, f := range map[string]Functoid[string]{"reflective": Of[string](ctor), "typed": Fn2(ctor)} {
		pp := mustProvider(t, f)
		if !reflect.DeepEqual(pp.Dependencies(), append(append([]Key(nil), want...), KeyOf[int]())) {
			t.Fatalf("%s: dependencies = %v", name, pp.Dependencies())
		}
		if v := call(t, pp, vals); v != "a>b#5" {
			t.Fatalf("%s: %v", name, v)
		}
	}
	// a struct without tags is one component
	plain := mustProvider(t, Of[string](func(p struct{ A, B int }) string { return "" }))
	if len(plain.Dependencies()) != 1 {
		t.Fatalf("an untagged struct was expanded: %v", plain.Dependencies())
	}
}

// ---- context ----

type ctxKey struct{}

func TestContextParameterReceivesTheProvisioningContext(t *testing.T) {
	ctor := func(ctx context.Context, l *Logger) string { return ctx.Value(ctxKey{}).(string) + l.prefix }
	ctx := context.WithValue(context.Background(), ctxKey{}, "c-")
	for name, f := range map[string]Functoid[string]{"reflective": Of[string](ctor), "typed": Fn2(ctor)} {
		p := mustProvider(t, f)
		if !reflect.DeepEqual(p.Dependencies(), keys(KeyOf[*Logger]())) || !p.Params()[0].Context() {
			t.Fatalf("%s: the context is not a dependency: %v", name, p.Dependencies())
		}
		v, _, err := p.invoke(ctx, world(map[Key]any{KeyOf[*Logger](): &Logger{prefix: "L"}}))
		if err != nil || v != "c-L" {
			t.Fatalf("%s: v=%v err=%v", name, v, err)
		}
		mustFail(t, name+": naming the context", AnnotateArg(f, 0, "x"), "is the context")
	}
}

// ---- resources ----

type closeLog struct{ events []string }

type CloseFunc func()

func TestResourceShapes(t *testing.T) {
	log := &closeLog{}
	open := func(name string) *pgRepo { log.events = append(log.events, "open "+name); return &pgRepo{dsn: name} }
	closed := func(name string) { log.events = append(log.events, "close "+name) }

	shapes := map[string]any{
		"func()": func(d DSN) (*pgRepo, func()) { return open("a"), func() { closed("a") } },
		"func() error": func(d DSN) (*pgRepo, func() error, error) {
			return open("b"), func() error { closed("b"); return nil }, nil
		},
		"func(ctx) error": func(d DSN) (*pgRepo, func(context.Context) error, error) {
			return open("c"), func(context.Context) error { closed("c"); return nil }, nil
		},
		"defined func type": func(d DSN) (*pgRepo, CloseFunc) { return open("d"), func() { closed("d") } },
		"lifecycle result": func(d DSN) Lifecycle[*pgRepo] {
			return Lifecycle[*pgRepo]{Acquire: func(context.Context) (*pgRepo, error) { return open("e"), nil }, Release: func(_ context.Context, r *pgRepo) error { closed(r.dsn); return nil }}
		},
		"lifecycle, fallible": func(d DSN) (Lifecycle[*pgRepo], error) {
			return Lifecycle[*pgRepo]{Acquire: func(context.Context) (*pgRepo, error) { return open("f"), nil }, Release: func(_ context.Context, r *pgRepo) error { closed(r.dsn); return nil }}, nil
		},
	}
	for name, ctor := range shapes {
		log.events = nil
		p := mustProvider(t, Resource[Repository](ctor))
		if !p.Resource() || p.Out() != reflect.TypeFor[*pgRepo]() || !reflect.DeepEqual(p.Dependencies(), keys(KeyOf[DSN]())) {
			t.Fatalf("%s: resource=%v out=%v deps=%v", name, p.Resource(), p.Out(), p.Dependencies())
		}
		v, rel, err := p.invoke(context.Background(), world(map[Key]any{KeyOf[DSN](): DSN("x")}))
		if err != nil || rel == nil || v.(*pgRepo) == nil {
			t.Fatalf("%s: v=%v rel=%v err=%v", name, v, rel != nil, err)
		}
		if len(log.events) != 1 {
			t.Fatalf("%s: released before being asked: %v", name, log.events)
		}
		if err := rel(context.Background()); err != nil || len(log.events) != 2 || !strings.HasPrefix(log.events[1], "close ") {
			t.Fatalf("%s: events %v err %v", name, log.events, err)
		}
	}

	// a Lifecycle value needs no constructor
	lc := Lifecycle[int]{Acquire: func(context.Context) (int, error) { return 5, nil }}
	p := mustProvider(t, Resource[int](lc))
	if v, rel, err := p.invoke(context.Background(), world(nil)); v != 5 || rel != nil || err != nil {
		t.Fatalf("lifecycle without release: v=%v rel=%v err=%v", v, rel != nil, err)
	}
	// failures: nothing to release
	boom := errors.New("boom")
	failing := map[string]any{
		"constructor fails": func() (*pgRepo, func(), error) {
			return nil, func() { t.Fatal("cleanup of a failed acquisition ran") }, boom
		},
		"acquire fails":   Lifecycle[*pgRepo]{Acquire: func(context.Context) (*pgRepo, error) { return nil, boom }},
		"acquire missing": Lifecycle[*pgRepo]{},
	}
	for name, ctor := range failing {
		if _, rel, err := mustProvider(t, Resource[*pgRepo](ctor)).invoke(context.Background(), world(nil)); err == nil || rel != nil {
			t.Fatalf("%s: rel=%v err=%v", name, rel != nil, err)
		}
	}
	// a nil cleanup is no cleanup
	if _, rel, err := mustProvider(t, Resource[int](func() (int, func()) { return 1, nil })).invoke(context.Background(), world(nil)); rel != nil || err != nil {
		t.Fatalf("nil cleanup: rel=%v err=%v", rel != nil, err)
	}
	mustFail(t, "a plain constructor as a resource", Resource[*Service](NewService), "no cleanup")
	mustFail(t, "resource of an unrelated type", Resource[*Logger](shapes["func()"]), "not assignable")
}

func TestCompositionKeepsAndOrdersReleases(t *testing.T) {
	var events []string
	res := func(name string, fail bool) Functoid[string] {
		return Resource[string](func() (string, func(), error) {
			if fail {
				return "", nil, errors.New(name + " failed")
			}
			events = append(events, "open "+name)
			return name, func() { events = append(events, "close "+name) }, nil
		})
	}
	// Map keeps the release of what it maps over
	v, rel, err := mustProvider(t, Map(res("a", false), strings.ToUpper)).invoke(context.Background(), world(nil))
	if err != nil || v != "A" || rel == nil {
		t.Fatalf("v=%v rel=%v err=%v", v, rel != nil, err)
	}
	_ = rel(context.Background())
	// Map2 releases the second acquisition first
	_, rel, _ = mustProvider(t, Map2(res("b", false), res("c", false), func(x, y string) string { return x + y })).invoke(context.Background(), world(nil))
	_ = rel(context.Background())
	// if the second acquisition fails, the first is released at once
	if _, rel, err = mustProvider(t, Zip(res("d", false), res("e", true))).invoke(context.Background(), world(nil)); err == nil || rel != nil {
		t.Fatalf("rel=%v err=%v", rel != nil, err)
	}
	// a panic in the mapping function releases what was acquired, then continues
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic was swallowed")
			}
		}()
		_, _, _ = mustProvider(t, Map(res("f", false), func(string) int { panic("mapping failed") })).invoke(context.Background(), world(nil))
	}()
	want := "open a,close a,open b,open c,close c,close b,open d,close d,open f,close f"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("events:\n got %s\nwant %s", got, want)
	}
}

// ---- assisted injection ----

type Widget struct {
	repo Repository
	size int
	name string
}
type WidgetFactory func(size int, name string) *Widget

func NewWidget(repo Repository, size int, log *Logger, name string) *Widget {
	return &Widget{repo: repo, size: size, name: log.prefix + name}
}

func TestFactory(t *testing.T) {
	p := mustProvider(t, Factory[WidgetFactory](NewWidget))
	// only the parameters the caller does not supply are dependencies of the factory
	if !reflect.DeepEqual(p.Dependencies(), keys(KeyOf[Repository](), KeyOf[*Logger]())) || p.Out() != reflect.TypeFor[WidgetFactory]() {
		t.Fatalf("deps=%v out=%v", p.Dependencies(), p.Out())
	}
	repo := &pgRepo{dsn: "d"}
	mk := call(t, p, map[Key]any{KeyOf[Repository](): repo, KeyOf[*Logger](): &Logger{prefix: "w-"}}).(WidgetFactory)
	w1, w2 := mk(1, "a"), mk(2, "b")
	if w1 == w2 || w1.size != 1 || w2.name != "w-b" || w1.repo != Repository(repo) {
		t.Fatalf("w1=%+v w2=%+v", w1, w2)
	}
	// a nil interface dependency reaches the constructor as a nil of the parameter's type
	mkNil := call(t, p, map[Key]any{KeyOf[Repository](): nil, KeyOf[*Logger](): &Logger{}}).(WidgetFactory)
	if mkNil(1, "x").repo != nil {
		t.Fatal("nil dependency arrived as a non-nil interface")
	}

	// a constructor that can fail behind a factory type that can report it
	type RepoFactory func(DSN) (Repository, error)
	rp := mustProvider(t, Factory[RepoFactory](NewPgRepo))
	rf := call(t, rp, nil).(RepoFactory)
	if _, err := rf(""); err == nil {
		t.Fatal("constructor error lost by the factory")
	}
	if r, err := rf("x"); err != nil || r.Get(1) != "x/1" {
		t.Fatalf("r=%v err=%v", r, err)
	}

	// repeated types need explicit positions: parameter i of the factory feeds constructor parameter assistedAt[i]
	type Range struct{ lo, hi int }
	type RangeFactory func(hi, lo int) *Range
	newRange := func(lo int, l *Logger, hi int) *Range { return &Range{lo, hi} }
	mustFail(t, "repeated type without positions", Factory[RangeFactory](newRange), "more than once")
	rng := mustProvider(t, Factory[RangeFactory](newRange, 2, 0))
	if !reflect.DeepEqual(rng.Dependencies(), keys(KeyOf[*Logger]())) {
		t.Fatalf("deps = %v", rng.Dependencies())
	}
	if r := call(t, rng, map[Key]any{KeyOf[*Logger](): &Logger{}}).(RangeFactory)(9, 1); r.lo != 1 || r.hi != 9 {
		t.Fatalf("range = %+v", r)
	}

	// a context comes from the caller of the factory, not from provisioning
	type CtxFactory func(ctx context.Context, n int) string
	cf := mustProvider(t, Factory[CtxFactory](func(ctx context.Context, n int, l *Logger) string { return ctx.Value(ctxKey{}).(string) + l.prefix }))
	if got := call(t, cf, map[Key]any{KeyOf[*Logger](): &Logger{prefix: "!"}}).(CtxFactory)(context.WithValue(context.Background(), ctxKey{}, "ctx"), 1); got != "ctx!" {
		t.Fatalf("got %q", got)
	}

	for name, c := range map[string]struct {
		f        interface{ erased() (*Provider, error) }
		fragment string
	}{
		"fallible constructor, infallible factory":  {Factory[func(DSN) Repository](NewPgRepo), "cannot report"},
		"repeated assisted type in the constructor": {Factory[func(int) string](func(a, b int) string { return "" }), "more than once"},
		"factory parameter not consumed":            {Factory[func(float64) *Service](NewService), "no parameter of type float64"},
		"not a function type":                       {Factory[int](NewService), "not a function type"},
		"result not assignable":                     {Factory[func() *Logger](NewService), "not assignable"},
		"context not supplied":                      {Factory[func() string](func(ctx context.Context) string { return "" }), "context.Context"},
		"wrong number of positions":                 {Factory[RangeFactory](newRange, 0), "positions given"},
		"position out of range":                     {Factory[RangeFactory](newRange, 0, 7), "no parameter 7"},
		"position used twice":                       {Factory[RangeFactory](newRange, 0, 0), "fed twice"},
		"position of another type":                  {Factory[RangeFactory](newRange, 0, 1), "not assignable"},
		"factory without a result":                  {Factory[func(int)](func(int) string { return "" }), "must return"},
		"constructor is not a function":             {Factory[func() int](5), "must be a function"},
	} {
		if _, err := c.f.erased(); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), c.fragment) {
			t.Errorf("%s: error %q does not mention %q", name, err, c.fragment)
		}
	}
}

// ---- cost of a call ----

var sink any

func benchInvoke(b *testing.B, f Functoid[*Service]) {
	p, err := f.Provider()
	if err != nil {
		b.Fatal(err)
	}
	w := world(map[Key]any{KeyOf[Repository](): &pgRepo{}, KeyOf[*Logger](): &Logger{}})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, _, err := p.invoke(ctx, w)
		if err != nil {
			b.Fatal(err)
		}
		sink = v
	}
}

func BenchmarkInvokeReflective(b *testing.B) { benchInvoke(b, Of[*Service](NewService)) }
func BenchmarkInvokeTyped(b *testing.B)      { benchInvoke(b, Fn2(NewService)) }
func BenchmarkInvokeDirect(b *testing.B) {
	repo, lg := Repository(&pgRepo{}), &Logger{}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		sink = NewService(repo, lg)
	}
}
