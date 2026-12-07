package distage

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// ---- helpers ----

// nextLine returns the number of the line after the one it is called on.
func nextLine() int {
	_, _, line, _ := runtime.Caller(1)
	return line + 1
}

func only(t *testing.T, d Def) Binding {
	t.Helper()
	bs := ModuleOf(d).Bindings()
	if len(bs) != 1 {
		t.Fatalf("one binding expected, got %d:\n%s", len(bs), ModuleOf(d))
	}
	return bs[0]
}

// wantDefErr checks that the definition is faulty and that its error mentions the fragment.
func wantDefErr(t *testing.T, what string, d Def, fragment string) {
	t.Helper()
	err := ModuleOf(d).Validate()
	if err == nil {
		t.Errorf("%s: accepted", what)
		return
	}
	var de *DefinitionError
	if !errors.As(err, &de) {
		t.Errorf("%s: %T is not a DefinitionError", what, err)
	}
	if !strings.Contains(err.Error(), fragment) {
		t.Errorf("%s: error %q does not mention %q", what, err, fragment)
	}
}

func wantValid(t *testing.T, what string, d Def) {
	t.Helper()
	if err := ModuleOf(d).Validate(); err != nil {
		t.Errorf("%s: %v", what, err)
	}
}

func tagString(b Binding) string { return choicesString(b.Tags) }

var (
	repoAxis  = DefineAxis("repo", "prod", "dummy")
	worldAxis = DefineAxis("world", "real", "mock")
)

type Mode string

const (
	Fast Mode = "fast"
	Slow Mode = "slow"
)

var modeAxis = DefineAxis("mode", Fast, Slow)

// ---- axes ----

func TestAxes(t *testing.T) {
	if repoAxis.Name() != "repo" || !reflect.DeepEqual(repoAxis.Choices(), []string{"prod", "dummy"}) {
		t.Fatalf("axis = %s %v", repoAxis.Name(), repoAxis.Choices())
	}
	if !reflect.DeepEqual(modeAxis.Choices(), []Mode{Fast, Slow}) {
		t.Fatalf("typed choices = %v", modeAxis.Choices())
	}
	c := modeAxis.Is(Slow)
	if c.Axis() != "mode" || c.Value() != "slow" || c.String() != "mode:slow" {
		t.Fatalf("choice = %v", c)
	}
	var zero Axis[string]
	if zero.Name() != "" || zero.Choices() != nil {
		t.Fatal("the zero axis must be empty")
	}

	wantValid(t, "tagged", Make[int]().Tagged(repoAxis.Is("prod"), modeAxis.Is(Fast)).FromValue(1))
	// the same choice twice is the same condition
	twice := only(t, Make[int]().Tagged(repoAxis.Is("prod")).Tagged(repoAxis.Is("prod")).FromValue(1))
	if twice.Err != nil || tagString(twice) != "repo:prod" {
		t.Fatalf("repeated choice: %v / %s", twice.Err, tagString(twice))
	}
	wantDefErr(t, "unknown choice", Make[int]().Tagged(repoAxis.Is("prd")).FromValue(1), `"prd" is not a choice of the axis "repo" (choices: prod, dummy)`)
	wantDefErr(t, "two choices of an axis", Make[int]().Tagged(repoAxis.Is("prod"), repoAxis.Is("dummy")).FromValue(1), `two choices of the axis "repo"`)
	wantDefErr(t, "zero choice", Make[int]().Tagged(Choice{}).FromValue(1), "zero Choice")
}

func TestFaultyAxisDeclarationsAreReportedOncePerAxis(t *testing.T) {
	at := nextLine()
	dup := DefineAxis("dup", "a", "a")
	m := ModuleOf(
		Make[int]().Named("1").Tagged(dup.Is("a")).FromValue(1),
		Make[int]().Named("2").Tagged(dup.Is("a")).FromValue(2),
		Make[int]().Named("3").Tagged(dup.Is("zzz")).FromValue(3), // not judged against a faulty declaration
	)
	errs := flatten(m.Validate())
	if len(errs) != 1 {
		t.Fatalf("one error expected, got %d: %v", len(errs), errs)
	}
	var de *DefinitionError
	if !errors.As(errs[0], &de) || de.Key.Type != nil || de.Origin.Line != at || !strings.Contains(de.Error(), `lists the choice "a" twice`) {
		t.Fatalf("error = %v (origin %v, want line %d)", errs[0], de.Origin, at)
	}
	for name, a := range map[string]Axis[string]{
		"an axis needs a name": DefineAxis[string]("", "a"),
		"has no choices":       DefineAxis[string]("empty"),
		"has an empty choice":  DefineAxis("blank", "a", ""),
		"must not contain":     DefineAxis("a:b", "x"),
	} {
		wantDefErr(t, name, Make[int]().Tagged(a.Is("a")).FromValue(1), name)
	}
}

func TestAxesAreIdentifiedByName(t *testing.T) {
	// declared independently with the same choices, in another order: the same axis
	same := DefineAxis("repo", "dummy", "prod")
	wantValid(t, "same axis declared twice", ModuleOf(
		Make[int]().Named("a").Tagged(repoAxis.Is("prod")).FromValue(1),
		Make[int]().Named("b").Tagged(same.Is("dummy")).FromValue(2),
	))
	at := nextLine()
	other := DefineAxis("repo", "prod", "dummy", "staging")
	err := ModuleOf(
		Make[int]().Named("a").Tagged(repoAxis.Is("prod")).FromValue(1),
		Make[int]().Named("b").Tagged(other.Is("staging")).FromValue(2),
	).Validate()
	var de *DefinitionError
	if !errors.As(err, &de) || de.Origin.Line != at || !strings.Contains(err.Error(), `the axis "repo" is declared with the choices [prod, dummy, staging] here and with [prod, dummy] at`) {
		t.Fatalf("err = %v", err)
	}
}

func TestActivation(t *testing.T) {
	a := Activate(repoAxis.Is("prod"), worldAxis.Is("mock"))
	b := a.With(repoAxis.Is("dummy"), modeAxis.Is(Fast))
	if a.String() != "repo:prod, world:mock" || b.String() != "mode:fast, repo:dummy, world:mock" {
		t.Fatalf("a = %s, b = %s", a, b)
	}
	if Activate().String() != "(empty)" || len(a.Choices()) != 2 {
		t.Fatal("empty activation or Choices")
	}
	// Choices returns a copy
	a.Choices()[0] = Choice{}
	if a.String() != "repo:prod, world:mock" {
		t.Fatal("Choices exposed the activation")
	}
}

// ---- single bindings ----

func TestMake(t *testing.T) {
	b := only(t, Make[Repository]().From(NewPgRepo))
	if b.Key != KeyOf[Repository]() || b.Kind != MakeBinding || b.Err != nil || b.Provider.Out() != reflect.TypeFor[*pgRepo]() {
		t.Fatalf("binding = %v", b)
	}
	if !reflect.DeepEqual(b.Provider.Dependencies(), keys(KeyOf[DSN]())) {
		t.Fatalf("dependencies = %v", b.Provider.Dependencies())
	}
	// the order of Named, Tagged and the implementation does not matter
	x := only(t, Make[Repository]().Named("main").Tagged(repoAxis.Is("prod")).From(NewPgRepo))
	y := only(t, Make[Repository]().From(NewPgRepo).Tagged(repoAxis.Is("prod")).Named("main"))
	for _, b := range []Binding{x, y} {
		if b.Key != NamedKey[Repository]("main") || tagString(b) != "repo:prod" || b.Err != nil {
			t.Fatalf("binding = %v", b)
		}
	}

	v := only(t, Make[Repository]().FromValue(&pgRepo{dsn: "v"}))
	if v.Provider.Out() != reflect.TypeFor[Repository]() || call(t, v.Provider, nil).(Repository).Get(1) != "v/1" {
		t.Fatalf("value binding = %v", v)
	}
	u := only(t, Make[Repository]().Using(NamedKey[*pgRepo]("pg")))
	if !reflect.DeepEqual(u.Provider.Dependencies(), keys(NamedKey[*pgRepo]("pg"))) {
		t.Fatalf("reference = %v", u)
	}
	f := only(t, Make[*Service]().From(Fn2(NewService)))
	if f.Err != nil || len(f.Provider.Dependencies()) != 2 {
		t.Fatalf("functoid binding = %v", f)
	}

	wantDefErr(t, "no implementation", Make[int](), "no implementation")
	wantDefErr(t, "zero MakeDSL", MakeDSL[int]{}, "no implementation")
	wantDefErr(t, "zero BoundDSL", BoundDSL[int]{}, "no implementation")
	wantDefErr(t, "not a function", Make[int]().From(42), "FromValue binds a value")
	wantDefErr(t, "result not assignable", Make[Repository]().From(NewService), "not assignable to distage.Repository")
	wantDefErr(t, "functoid not assignable", Make[Repository]().From(Fn2(NewService)), "not assignable to distage.Repository")
	wantDefErr(t, "reference not assignable", Make[Repository]().Using(KeyOf[*Logger]()), "not assignable")
	wantDefErr(t, "context as a component", Make[context.Context]().FromValue(context.Background()), "context.Context is not a component")
	// the first mistake is the one reported; later steps do not hide it
	wantDefErr(t, "annotation of a faulty binding", Make[int]().From(42).AnnotateArg(0, "x"), "FromValue binds a value")
}

func TestResourceBindings(t *testing.T) {
	open := func(DSN) (*pgRepo, func(), error) { return &pgRepo{}, func() {}, nil }
	lc := Lifecycle[*pgRepo]{Acquire: func(context.Context) (*pgRepo, error) { return &pgRepo{}, nil }}
	for name, d := range map[string]Def{
		"constructor with a cleanup": Make[Repository]().FromResource(open),
		"lifecycle value":            Make[Repository]().FromResource(lc),
		"resource functoid":          Make[Repository]().FromResource(Resource[*pgRepo](open)),
		"resource functoid in From":  Make[Repository]().From(Resource[*pgRepo](open)),
	} {
		if b := only(t, d); b.Err != nil || !b.Provider.Resource() {
			t.Errorf("%s: %v", name, b)
		}
	}
	wantDefErr(t, "resource constructor in From", Make[Repository]().From(open), "FromResource")
	wantDefErr(t, "lifecycle in From", Make[Repository]().From(lc), "FromResource")
	wantDefErr(t, "plain constructor in FromResource", Make[Repository]().FromResource(NewPgRepo), "bind it with From")
	wantDefErr(t, "plain functoid in FromResource", Make[Repository]().FromResource(FnE1(NewPgRepo)), "bind it with From")
	wantDefErr(t, "resource of another type", Make[*Logger]().FromResource(open), "not assignable")
}

func TestBoundBindingsAdjustTheirProvider(t *testing.T) {
	type Replication struct{ primary, replica *pgRepo }
	ctor := func(primary, replica *pgRepo) *Replication { return &Replication{primary, replica} }
	b := only(t, Make[*Replication]().From(ctor).AnnotateArg(0, "primary").AnnotateArg(1, "replica").AddDependency(KeyOf[*Logger]()))
	want := keys(NamedKey[*pgRepo]("primary"), NamedKey[*pgRepo]("replica"), KeyOf[*Logger]())
	if b.Err != nil || !reflect.DeepEqual(b.Provider.Dependencies(), want) || !b.Provider.Params()[2].Unused() {
		t.Fatalf("binding = %v", b)
	}
	wantDefErr(t, "position out of range", Make[*Replication]().From(ctor).AnnotateArg(5, "x"), "no parameter 5")
	wantDefErr(t, "context as a dependency", Make[*Replication]().From(ctor).AddDependency(KeyOf[context.Context]()), "context.Context")
}

func TestAliases(t *testing.T) {
	atMake := nextLine()
	d := Make[*pgRepo]().FromValue(&pgRepo{}).
		Aliased(KeyOf[Repository]()).
		Tagged(repoAxis.Is("prod")). // after the alias: it is conditional all the same
		Aliased(NamedKey[Repository]("second"))
	bs := ModuleOf(d).Bindings()
	if len(bs) != 3 {
		t.Fatalf("a binding and two aliases expected:\n%s", ModuleOf(d))
	}
	if bs[0].Key != KeyOf[*pgRepo]() || bs[0].Origin.Line != atMake {
		t.Fatalf("main = %v", bs[0])
	}
	for i, key := range []Key{KeyOf[Repository](), NamedKey[Repository]("second")} {
		a := bs[i+1]
		if a.Key != key || a.Kind != MakeBinding || a.Err != nil || tagString(a) != "repo:prod" ||
			!reflect.DeepEqual(a.Provider.Dependencies(), keys(KeyOf[*pgRepo]())) || a.Origin.Line != atMake+1+2*i {
			t.Fatalf("alias %d = %v", i, a)
		}
	}
	// renaming the binding redirects its aliases
	renamed := ModuleOf(d.Named("pg")).Bindings()
	if !reflect.DeepEqual(renamed[1].Provider.Dependencies(), keys(NamedKey[*pgRepo]("pg"))) {
		t.Fatalf("alias of a renamed binding = %v", renamed[1])
	}
	wantDefErr(t, "alias of another type", Make[*pgRepo]().FromValue(nil).Aliased(KeyOf[*Logger]()), "not assignable")
	wantDefErr(t, "alias equal to the key", Make[*pgRepo]().FromValue(nil).Aliased(KeyOf[*pgRepo]()), "must differ")
	wantDefErr(t, "alias without a type", Make[*pgRepo]().FromValue(nil).Aliased(Key{}), "no type")
}

// ---- sets ----

type Plugin interface{ Name() string }
type namedPlugin string

func (p namedPlugin) Name() string { return string(p) }

func NewAuditPlugin(l *Logger) Plugin { return namedPlugin("audit") }

func TestSets(t *testing.T) {
	atDecl := nextLine()
	s := Many[Plugin]().
		Add(NewAuditPlugin).Tagged(repoAxis.Is("prod")).
		AddValue(namedPlugin("metrics")).
		Ref(NamedKey[namedPlugin]("extra")).Tagged(worldAxis.Is("mock")).Tagged(modeAxis.Is(Fast))
	bs := ModuleOf(s).Bindings()
	if len(bs) != 4 {
		t.Fatalf("a declaration and three elements expected:\n%s", ModuleOf(s))
	}
	key := KeyOf[[]Plugin]()
	if bs[0].Kind != SetBinding || bs[0].Key != key || bs[0].Provider != nil || bs[0].Origin.Line != atDecl || len(bs[0].Tags) != 0 {
		t.Fatalf("declaration = %v", bs[0])
	}
	wantTags := []string{"repo:prod", "", "mode:fast, world:mock"}
	wantDeps := [][]Key{keys(KeyOf[*Logger]()), nil, keys(NamedKey[namedPlugin]("extra"))}
	for i, e := range bs[1:] {
		if e.Kind != ElementBinding || e.Key != key || e.Err != nil || tagString(e) != wantTags[i] ||
			!reflect.DeepEqual(e.Provider.Dependencies(), wantDeps[i]) || e.Origin.Line != atDecl+1+i {
			t.Fatalf("element %d = %v", i, e)
		}
	}
	// a name applies to the set and to every element
	for _, b := range ModuleOf(s.Named("main")).Bindings() {
		if b.Key != NamedKey[[]Plugin]("main") {
			t.Fatalf("after Named: %v", b)
		}
	}
	if b := only(t, Many[Plugin]()); b.Kind != SetBinding || b.Err != nil {
		t.Fatalf("empty set = %v", b)
	}
	wantDefErr(t, "element of another type", Many[Plugin]().Add(NewService), "not assignable to distage.Plugin")
	wantDefErr(t, "reference of another type", Many[Plugin]().Ref(KeyOf[*Logger]()), "not assignable")
	wantDefErr(t, "Tagged before Add", Many[Plugin]().Tagged(repoAxis.Is("prod")), "Tagged before Add")
	wantDefErr(t, "bad tag on an element", Many[Plugin]().AddValue(namedPlugin("x")).Tagged(repoAxis.Is("nope")), "not a choice")
	if b := only(t, SetDSL[Plugin]{}); b.Kind != SetBinding || b.Key != key {
		t.Fatalf("zero SetDSL = %v", b)
	}
}

// ---- modifications ----

func TestModify(t *testing.T) {
	by := func(l *Logger, d DSN) *Logger { return &Logger{prefix: l.prefix + string(d)} }
	for name, d := range map[string]ModifyDSL[*Logger]{
		"named first": Modify[*Logger]().Named("main").By(by),
		"named last":  Modify[*Logger]().By(by).Named("main"),
		"typed":       Modify[*Logger]().By(Fn2(by)).Named("main"),
	} {
		b := only(t, d.Tagged(repoAxis.Is("prod")))
		key := NamedKey[*Logger]("main")
		if b.Kind != ModifyBinding || b.Key != key || b.Err != nil || tagString(b) != "repo:prod" {
			t.Fatalf("%s: %v", name, b)
		}
		// the first parameter is the component under its key; the rest are dependencies
		if !reflect.DeepEqual(b.Provider.Dependencies(), keys(key, KeyOf[DSN]())) {
			t.Fatalf("%s: dependencies = %v", name, b.Provider.Dependencies())
		}
		got := call(t, b.Provider, map[Key]any{key: &Logger{prefix: "a"}, KeyOf[DSN](): DSN("b")}).(*Logger)
		if got.prefix != "ab" {
			t.Fatalf("%s: modified to %+v", name, got)
		}
	}
	// a wider first parameter and a fallible function are fine
	wantValid(t, "interface parameter", Modify[*pgRepo]().By(func(r Repository) (*pgRepo, error) { return r.(*pgRepo), nil }))

	wantDefErr(t, "no function", Modify[*Logger](), "use By")
	wantDefErr(t, "zero ModifyDSL", ModifyDSL[*Logger]{}, "use By")
	wantDefErr(t, "no parameter", Modify[*Logger]().By(func() *Logger { return nil }), "no parameter to receive")
	wantDefErr(t, "first parameter of another type", Modify[*Logger]().By(func(d DSN, l *Logger) *Logger { return l }), "cannot receive")
	wantDefErr(t, "first parameter is the context", Modify[*Logger]().By(func(ctx context.Context, l *Logger) *Logger { return l }), "must receive")
	wantDefErr(t, "result of another type", Modify[*Logger]().By(func(l *Logger) DSN { return "" }), "not assignable")
	wantDefErr(t, "not a function", Modify[*Logger]().By(5), "must be a function")
	// a later By replaces an earlier one, faulty or not
	wantValid(t, "By after a faulty By", Modify[*Logger]().By(5).By(func(l *Logger) *Logger { return l }))
	wantDefErr(t, "faulty By after By", Modify[*Logger]().By(func(l *Logger) *Logger { return l }).By(5), "must be a function")
}

// ---- origins ----

func TestOriginsPointAtTheDefinition(t *testing.T) {
	line := nextLine()
	m := ModuleOf(
		Make[int]().FromValue(1),
		Make[int]().Named("chain").
			Tagged(repoAxis.Is("prod")).
			FromValue(2),
		Modify[int]().By(func(i int) int { return i }),
		nil,
	)
	want := []int{line + 1, line + 2, line + 5, line}
	for i, b := range m.Bindings() {
		if b.Origin.Line != want[i] || !strings.HasSuffix(b.Origin.File, "module_test.go") {
			t.Errorf("binding %d: origin %v, want line %d", i, b.Origin, want[i])
		}
	}
	if o := m.Bindings()[0].Origin.String(); !strings.HasSuffix(o, fmt.Sprintf("module_test.go:%d", line+1)) || strings.Count(o, "/") != 1 {
		t.Errorf("rendered origin = %q", o)
	}
	if (Origin{}).String() != "unknown position" {
		t.Error("the zero origin")
	}
	wantDefErr(t, "nil definition", m, "argument 3 of ModuleOf is nil")
}

// ---- value semantics of the DSL ----

func TestDefinitionsAreValues(t *testing.T) {
	axes := make([]Axis[string], 6)
	for i := range axes {
		axes[i] = DefineAxis(fmt.Sprintf("ax%d", i), "on", "off")
	}
	// Grown one step at a time: a slice that is appended to in place has spare capacity by now, and
	// two values derived from the same one would share it.
	base := Make[int]()
	set := Many[int]().AddValue(0)
	mod := Modify[int]().By(func(i int) int { return i })
	bound := Make[int]().FromValue(1)
	grown := Many[int]()
	for i := 0; i < 3; i++ {
		c := axes[i].Is("on")
		base, set, mod, bound = base.Tagged(c), set.Tagged(c), mod.Tagged(c), bound.Tagged(c).Aliased(NamedKey[int](fmt.Sprint(i)))
		grown = grown.AddValue(i)
	}
	before := ModuleOf(base, set, mod, bound, grown).String()

	on, off := axes[3].Is("on"), axes[4].Is("off")
	x := []Def{base.Tagged(on), set.Tagged(on), mod.Tagged(on), bound.Tagged(on)}
	xAlias, xGrown := bound.Aliased(NamedKey[int]("x")), grown.Add(func() int { return 100 })
	xBefore := ModuleOf(append(x, xAlias, xGrown)...).String()
	// the siblings: derived from the same values, after x
	_ = []Def{base.Tagged(off), set.Tagged(off), mod.Tagged(off), bound.Tagged(off), bound.Aliased(NamedKey[int]("y")), grown.Add(func() int { return 200 })}

	if got := ModuleOf(base, set, mod, bound, grown).String(); got != before {
		t.Fatalf("a derived definition changed the one it was derived from:\n%s\n---\n%s", before, got)
	}
	if got := ModuleOf(append(x, xAlias, xGrown)...).String(); got != xBefore {
		t.Fatalf("a definition changed its sibling:\n%s\n---\n%s", xBefore, got)
	}
	// what is derived from x now must see what x was given, not what its siblings were given
	later := ModuleOf(
		x[0].(MakeDSL[int]).Named("later"), x[1].(SetDSL[int]).Named("later"), x[2].(ModifyDSL[int]).Named("later"),
		x[3].(BoundDSL[int]).Named("later"), xAlias.Named("later"), xGrown.Named("later"),
	)
	text := later.String()
	if strings.Contains(text, "ax4:off") || strings.Count(text, "ax3:on") != 7 { // four definitions and three aliases
		t.Fatalf("conditions leaked between siblings:\n%s", text)
	}
	if !strings.Contains(text, "make int@x ") || strings.Contains(text, "make int@y ") {
		t.Fatalf("aliases leaked between siblings:\n%s", text)
	}
	// func1 is the modification, func2 the element of x, func3 the element of its sibling
	if !strings.Contains(text, "TestDefinitionsAreValues.func2()") || strings.Contains(text, "TestDefinitionsAreValues.func3()") {
		t.Fatalf("set elements leaked between siblings:\n%s", text)
	}

	// every value of the DSL is a definition of its own, and stays the same definition
	a := Make[int]().FromValue(1)
	b := a.Named("b")
	if n := len(ModuleOf(a, a, b, b).Bindings()); n != 2 {
		t.Fatalf("%d bindings, want 2", n)
	}
	// growing a set keeps its declaration and the elements it had
	s1 := Many[int]().AddValue(1)
	s2, s3 := s1.AddValue(2), s1.AddValue(3)
	if got := len(ModuleOf(s1, s2, s3).Bindings()); got != 4 {
		t.Fatalf("declaration and three elements expected, got %d bindings:\n%s", got, ModuleOf(s1, s2, s3))
	}
	// tagging the last element makes it another element, the earlier ones stay
	s4 := s2.Tagged(repoAxis.Is("prod"))
	if got := len(ModuleOf(s2, s4).Bindings()); got != 4 {
		t.Fatalf("declaration, one shared and two distinct elements expected, got %d:\n%s", got, ModuleOf(s2, s4))
	}
}

// ---- modules ----

func ids(m Module) []*Binding { return append([]*Binding(nil), m.bs...) }

func sameIDs(a, b []*Binding) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// sameBindings: the same definitions in the same order.
func sameBindings(a, b Module) bool { return sameIDs(a.bs, b.bs) }

func TestModuleOf(t *testing.T) {
	a := Make[int]().Named("a").FromValue(1)
	b := Make[int]().Named("b").FromValue(2)
	c := Make[int]().Named("c").FromValue(3)
	base := ModuleOf(a)
	left, right := ModuleOf(base, b), ModuleOf(c, base)
	diamond := ModuleOf(left, right, a)
	var names []string
	for _, x := range diamond.Bindings() {
		names = append(names, x.Key.Name)
	}
	// each definition once, at its first position
	if strings.Join(names, "") != "abc" {
		t.Fatalf("diamond = %v", names)
	}
	if !sameBindings(ModuleOf(diamond, diamond), diamond) || !sameBindings(ModuleOf(), Module{}) {
		t.Fatal("inclusion must be idempotent")
	}
	// two definitions that look the same are two bindings: Go cannot compare their functions
	mk := func() Module { return ModuleOf(Make[int]().Named("a").FromValue(1)) }
	if n := len(ModuleOf(mk(), mk()).Bindings()); n != 2 {
		t.Fatalf("%d bindings, want 2", n)
	}
	// Bindings returns copies
	tagged := ModuleOf(Make[int]().Tagged(repoAxis.Is("prod")).FromValue(1))
	view := tagged.Bindings()
	view[0].Key, view[0].Tags[0] = Key{}, worldAxis.Is("mock")
	if got := tagged.Bindings()[0]; got.Key != KeyOf[int]() || tagString(got) != "repo:prod" {
		t.Fatalf("Bindings exposed the module: %v", got)
	}
	if s := diamond.String(); strings.Count(s, "\n") != 2 || !strings.HasPrefix(s, "make int@a := value() int (") {
		t.Fatalf("String() = %q", s)
	}
}

func TestOverriddenBy(t *testing.T) {
	prod := Make[int]().Named("k").Tagged(repoAxis.Is("prod")).FromValue(1)
	dummy := Make[int]().Named("k").Tagged(repoAxis.Is("dummy")).FromValue(2)
	other := Make[int]().Named("other").FromValue(3)
	mod := Modify[int]().Named("k").By(func(i int) int { return i + 1 })
	set := Many[int]().Named("s").AddValue(1)
	base := ModuleOf(prod, dummy, other, mod, set)

	test := Make[int]().Named("k").FromValue(10)
	mod2 := Modify[int]().Named("k").By(func(i int) int { return i * 2 })
	set2 := Many[int]().Named("s").AddValue(2)
	over := ModuleOf(test, mod2, set2)

	got := base.OverriddenBy(over)
	var lines []string
	for _, b := range got.Bindings() {
		line := b.Kind.String() + " " + b.Key.Name
		if len(b.Tags) > 0 {
			line += " " + tagString(b)
		}
		lines = append(lines, line)
	}
	// every tagged variant of k is replaced; the modifications and the elements of both stay, in order;
	// the declaration of the set is replaced by the overriding one
	want := "make other|modify k|element s|make k|modify k|set s|element s"
	if strings.Join(lines, "|") != want {
		t.Fatalf("overridden:\n got %s\nwant %s", strings.Join(lines, "|"), want)
	}
	if !sameBindings(got.OverriddenBy(over), got) {
		t.Fatal("overriding twice by the same module must change nothing")
	}
	if !sameBindings(base.OverriddenBy(Module{}), base) || !sameBindings(Module{}.OverriddenBy(base), base) {
		t.Fatal("the empty module must be neutral")
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("the result is well-formed: %v", err)
	}

	// a faulty definition is never dropped by an override
	faulty := ModuleOf(Make[int]().Named("k").From(42), nil)
	if err := faulty.OverriddenBy(over).Validate(); err == nil || len(flatten(err)) != 2 {
		t.Fatalf("errors lost by an override: %v", err)
	}
	// a single component overriding a set leaves the elements behind, which is reported
	single := ModuleOf(Make[[]int]().Named("s").FromValue(nil))
	wantDefErr(t, "set overridden by a single component", base.OverriddenBy(single), "bound as a single component here and as a set at")
}

func TestValidateReportsKindConflicts(t *testing.T) {
	atSingle := nextLine()
	single := Make[[]Plugin]().FromValue(nil)
	set := Many[Plugin]().AddValue(namedPlugin("a"))
	atModify := nextLine()
	modify := Modify[[]Plugin]().By(func(ps []Plugin) []Plugin { return ps })

	errs := flatten(ModuleOf(set, single, modify, set).Validate())
	if len(errs) != 2 {
		t.Fatalf("two errors expected: %v", errs)
	}
	var a, b *DefinitionError
	if !errors.As(errs[0], &a) || !errors.As(errs[1], &b) {
		t.Fatalf("errors = %v", errs)
	}
	if a.Key != KeyOf[[]Plugin]() || a.Origin.Line != atSingle || !strings.Contains(a.Error(), "bound as a single component here and as a set at") {
		t.Errorf("first error = %v", a)
	}
	if b.Origin.Line != atModify || !strings.Contains(b.Error(), "a set cannot be modified") {
		t.Errorf("second error = %v", b)
	}
	if err := ModuleOf(set, Modify[Plugin]().By(func(p Plugin) Plugin { return p })).Validate(); err != nil {
		t.Errorf("modifying another key: %v", err)
	}
	// several mistakes of one binding are several errors
	both := flatten(ModuleOf(Make[int]().Tagged(repoAxis.Is("x")).From(42)).Validate())
	if len(both) != 2 {
		t.Errorf("two errors expected for one binding: %v", both)
	}
}

// ---- the gate of the milestone: composition does not change its operands ----

func TestCompositionDoesNotMutateItsOperands(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	axes := []Axis[string]{DefineAxis("p", "0", "1", "2"), DefineAxis("q", "0", "1"), DefineAxis("r", "0", "1")}
	tags := func() []Choice {
		var out []Choice
		for _, a := range axes {
			if r.Intn(3) == 0 {
				cs := a.Choices()
				out = append(out, a.Is(cs[r.Intn(len(cs))]))
			}
		}
		return out
	}
	name := func() string { return fmt.Sprintf("k%d", r.Intn(6)) }
	definition := func() Def {
		switch r.Intn(6) {
		case 0, 1:
			return Make[int]().Named(name()).Tagged(tags()...).FromValue(r.Int())
		case 2:
			return Modify[int]().Named(name()).Tagged(tags()...).By(func(i int) int { return i })
		case 3:
			return Many[int]().Named(name() + "s").AddValue(1).Tagged(tags()...).AddValue(2)
		case 4:
			return Make[int]().Named(name()).From("faulty")
		default:
			return Make[int]().Named(name()).FromValue(1).Aliased(NamedKey[int](name() + "alias"))
		}
	}

	type known struct {
		m    Module
		ids  []*Binding
		text string
	}
	var pool []known
	remember := func(m Module) {
		if len(m.bs) <= 150 { // unions of unions grow without bound otherwise
			pool = append(pool, known{m, ids(m), m.String()})
		}
	}
	steps := 0
	check := func(what string) {
		t.Helper()
		steps++
		for i, k := range pool {
			// which definitions, in which order: after every step; their content: now and then
			if !sameIDs(k.m.bs, k.ids) || (steps%50 == 0 && k.m.String() != k.text) {
				t.Fatalf("after %s, module %d changed:\nwas\n%s\nis\n%s", what, i, k.text, k.m)
			}
		}
	}
	pick := func() Module { return pool[r.Intn(len(pool))].m }
	has := func(m Module, b *Binding) bool {
		for _, x := range m.bs {
			if x == b {
				return true
			}
		}
		return false
	}

	remember(Module{})
	for step := 0; step < 3000; step++ {
		switch r.Intn(4) {
		case 0: // a fresh module of a few definitions
			var defs []Def
			for i := r.Intn(4); i >= 0; i-- {
				defs = append(defs, definition())
			}
			remember(ModuleOf(defs...))
			check("ModuleOf of definitions")
		case 1, 2: // union
			a, b, c := pick(), pick(), pick()
			u := ModuleOf(a, b)
			for _, x := range append(ids(a), ids(b)...) {
				if !has(u, x) {
					t.Fatalf("step %d: the union lost a binding", step)
				}
			}
			if len(u.bs) > len(a.bs)+len(b.bs) || !sameBindings(ModuleOf(u, a, b), u) {
				t.Fatalf("step %d: the union is not the set of its operands' bindings", step)
			}
			if !sameIDs(u.bs[:len(a.bs)], a.bs) {
				t.Fatalf("step %d: the union does not start with its first operand", step)
			}
			if !sameBindings(ModuleOf(ModuleOf(a, b), c), ModuleOf(a, ModuleOf(b, c))) {
				t.Fatalf("step %d: inclusion is not associative", step)
			}
			remember(u)
			check("ModuleOf of modules")
		default: // override
			a, o := pick(), pick()
			v := a.OverriddenBy(o)
			replaced := map[Key]bool{}
			for _, x := range o.bs {
				if x.Kind == MakeBinding || x.Kind == SetBinding {
					replaced[x.Key] = true
				}
			}
			for _, x := range o.bs {
				if !has(v, x) {
					t.Fatalf("step %d: the override lost a binding of the overriding module", step)
				}
			}
			for _, x := range a.bs {
				dropped := x.Err == nil && (x.Kind == MakeBinding || x.Kind == SetBinding) && replaced[x.Key] && !has(o, x)
				if has(v, x) == dropped {
					t.Fatalf("step %d: %v: kept=%v, should be dropped=%v", step, x, has(v, x), dropped)
				}
			}
			if len(v.bs) > len(a.bs)+len(o.bs) || !sameBindings(v.OverriddenBy(o), v) {
				t.Fatalf("step %d: override is not idempotent or invents bindings", step)
			}
			remember(v)
			check("OverriddenBy")
		}
		if len(pool) > 60 {
			pool = append(pool[:1], pool[len(pool)-40:]...)
		}
	}
}

// Keys are printed as reflect prints types, except that the type arguments of a generic type are
// qualified by a package name and not by a whole import path.
func TestKeyNames(t *testing.T) {
	for want, key := range map[string]Key{
		"int":                              KeyOf[int](),
		"*distage.Logger@main":             NamedKey[*Logger]("main"),
		"[]distage.Repository":             KeyOf[[]Repository](),
		"distage.Subcontext[*gore.Logger]": KeyOf[Subcontext[*Logger]](),
		"distage.Pair[map[string]gore.Repository,func(*gore.Logger) error]@p": NamedKey[Pair[map[string]Repository, func(*Logger) error]]("p"),
		"<nil>": {},
	} {
		if got := key.String(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Annotations travel with a definition, are ignored by planning and are not shared between the
// steps of the DSL or with the caller of Bindings.
func TestAnnotations(t *testing.T) {
	type mark struct{ id string }
	base := Make[int]().Annotated(mark{"a"})
	more := base.Annotated(mark{"b"})
	bound := more.FromValue(1).Annotated("c").Aliased(NamedKey[int]("alias"))
	m := ModuleOf(bound, Make[string]().FromValue("s"))

	bs := m.Bindings()
	if len(bs) != 3 || !reflect.DeepEqual(bs[0].Annotations, []any{mark{"a"}, mark{"b"}, "c"}) {
		t.Fatalf("bindings:\n%s\nannotations of the first: %v", m, bs[0].Annotations)
	}
	if bs[1].Key != NamedKey[int]("alias") || bs[1].Annotations != nil || bs[2].Annotations != nil {
		t.Fatalf("an alias or another binding carries annotations: %v, %v", bs[1].Annotations, bs[2].Annotations)
	}
	// every step is a value of its own
	if got := ModuleOf(base).Bindings()[0].Annotations; !reflect.DeepEqual(got, []any{mark{"a"}}) {
		t.Fatalf("a later step changed an earlier one: %v", got)
	}
	steps := []MakeDSL[int]{base}
	for i := 0; i < 5; i++ { // appending in place would only show with spare capacity
		steps = append(steps, steps[i].Annotated(i))
	}
	left, right := steps[5].Annotated("left"), steps[5].Annotated("right")
	// a binding is sealed when its step is made, so a leak shows only in what is derived later
	l, r := ModuleOf(left.FromValue(0)).Bindings()[0].Annotations, ModuleOf(right.FromValue(0)).Bindings()[0].Annotations
	if len(l) != 7 || l[6] != "left" || r[6] != "right" {
		t.Fatalf("annotations leaked between siblings: %v, %v", l, r)
	}
	// what Bindings returns is a copy
	bs[0].Annotations[0] = nil
	if got := m.Bindings()[0].Annotations[0]; got != (mark{"a"}) {
		t.Fatalf("a caller changed the module: %v", got)
	}
	// planning does not look at them
	loc := mustProduce(t, NewInjector(), m, Activate(), NamedKey[int]("alias"))
	if v, _ := GetNamed[int](loc, "alias"); v != 1 {
		t.Fatalf("alias = %d", v)
	}
	// an override replaces the definition, with its annotations
	over := m.OverriddenBy(ModuleOf(Make[int]().FromValue(2).Annotated("new")))
	for _, b := range over.Bindings() {
		if b.Key == KeyOf[int]() && !reflect.DeepEqual(b.Annotations, []any{"new"}) {
			t.Fatalf("annotations after the override: %v", b.Annotations)
		}
	}
	// composition keeps them
	if got := ModuleOf(ModuleOf(m), Make[bool]().FromValue(true)).Bindings()[0].Annotations; len(got) != 3 {
		t.Fatalf("annotations after composition: %v", got)
	}
	var zero MakeDSL[int]
	if got := ModuleOf(zero.Annotated("z")).Bindings()[0]; !reflect.DeepEqual(got.Annotations, []any{"z"}) || got.Err == nil {
		t.Fatalf("the zero definition: %+v", got)
	}
}

// Axes lists the axes a module is tagged with, erased to plain strings, including those of its
// subcontexts.
func TestModuleAxes(t *testing.T) {
	type sceneKind string
	scene := DefineAxis("scene", sceneKind("managed"), sceneKind("provided"))
	inner := ModuleOf(Make[string]().Tagged(scene.Is("managed")).FromValue("in"))
	m := ModuleOf(
		Make[int]().Tagged(worldAxis.Is("mock")).FromValue(1),
		MakeSubcontext[string](inner),
		Make[int]().Tagged(repoAxis.Is("dummy"), worldAxis.Is("real")).FromValue(2),
		Make[bool]().Tagged(DefineAxis[string]("", "x").Is("x")).FromValue(true), // faulty: reported by Validate, not listed
	)
	var got []string
	for _, a := range m.Axes() {
		got = append(got, a.Name()+"="+strings.Join(a.Choices(), "|"))
	}
	if want := []string{"world=real|mock", "scene=managed|provided", "repo=prod|dummy"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("axes = %v", got)
	}
	if axes := (Module{}).Axes(); len(axes) != 0 {
		t.Fatalf("axes of the empty module: %v", axes)
	}
	// a choice made from the erased axis is the choice of the typed one
	world := m.Axes()[0]
	ok := ModuleOf(Make[int]().Tagged(worldAxis.Is("mock")).FromValue(1), Make[int]().Tagged(worldAxis.Is("real")).FromValue(2))
	loc := mustProduce(t, NewInjector(), ok, Activate(world.Is("mock")), KeyOf[int]())
	if v, _ := Get[int](loc); v != 1 {
		t.Fatalf("v = %d", v)
	}
	// and a value that is not a choice is reported when it is used
	if _, err := NewInjector().Plan(ok, Activate(world.Is("virtual")), KeyOf[int]()); err == nil || !strings.Contains(err.Error(), `"virtual" is not a choice of the axis "world"`) {
		t.Fatalf("err = %v", err)
	}
}
