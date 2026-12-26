package distage_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/7mind/gore"
)

// ---- a small application for the examples ----

type Greeter interface{ Greet(name string) string }

type polite struct{ title string }

func (g polite) Greet(name string) string { return "Good day, " + g.title + " " + name }

type casual struct{}

func (casual) Greet(name string) string { return "Hi " + name }

func NewPolite(title string) Greeter { return polite{title: title} }
func NewCasual() Greeter             { return casual{} }

type Banner struct{ text string }

func NewBanner(g Greeter) *Banner { return &Banner{text: g.Greet("Ada")} }

var Style = distage.DefineAxis("style", "polite", "casual")

var Greetings = distage.ModuleOf(
	distage.Make[Greeter]().Tagged(Style.Is("polite")).From(distage.Fn1(NewPolite).AnnotateArg(0, "title")),
	distage.Make[Greeter]().Tagged(Style.Is("casual")).From(NewCasual),
	distage.Make[string]().Named("title").FromValue("Countess"),
	distage.Make[*Banner]().From(NewBanner),
)

var ctx = context.Background()

// A module describes every way to assemble the application; an activation picks one. Run plans the
// parameters of the function, constructs them, calls the function and releases everything.
func ExampleInjector_Run() {
	injector := distage.NewInjector()
	for _, style := range []string{"polite", "casual"} {
		err := injector.Run(ctx, Greetings, distage.Activate(Style.Is(style)), func(b *Banner) {
			fmt.Println(b.text)
		})
		if err != nil {
			fmt.Println(err)
		}
	}
	// Output:
	// Good day, Countess Ada
	// Hi Ada
}

// A plan is made from declarations alone and can be inspected before anything is constructed. Only
// what the roots need is in it.
func ExampleInjector_Plan() {
	plan, err := distage.NewInjector().Plan(Greetings, distage.Activate(Style.Is("casual")), distage.KeyOf[*Banner]())
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, step := range plan.Steps() {
		fmt.Printf("%s %s needs %v\n", step.Kind, step.Key, step.Dependencies)
	}
	// Output:
	// make distage_test.Greeter needs []
	// make *distage_test.Banner needs [distage_test.Greeter]
}

// Verification checks every activation at once and names one under which the module does not
// work.
func ExampleInjector_Verify() {
	// a second axis, and a title that exists only where things are formal
	Formality := distage.DefineAxis("formality", "formal", "plain")
	module := Greetings.OverriddenBy(distage.ModuleOf(
		distage.Make[string]().Named("title").Tagged(Formality.Is("formal")).FromValue("Countess"),
	))
	report := distage.NewInjector().Verify(module, distage.Roots(distage.KeyOf[*Banner]()))
	fmt.Println("ok:", report.OK())
	for _, f := range report.Failures {
		fmt.Println(f.Kind, "-", f.Key)
		fmt.Println("under:", f.Under)
		fmt.Println("for example:", f.Counterexample)
	}

	// a combination that the application does not support is excluded, not ignored
	report = distage.NewInjector().Verify(module, distage.Roots(distage.KeyOf[*Banner]()),
		distage.Exclude(Style.Is("polite"), Formality.Is("plain")))
	fmt.Println("ok:", report.OK())
	// Output:
	// ok: false
	// missing binding - string@title
	// under: formality:plain, style:polite
	// for example: formality:plain, style:polite
	// ok: true
}

// What a constructor acquires is released when the locator is closed, in the reverse order.
func ExampleMakeDSL_FromResource() {
	open := func(name string) func() (string, func(), error) {
		return func() (string, func(), error) {
			fmt.Println("open", name)
			return name, func() { fmt.Println("close", name) }, nil
		}
	}
	module := distage.ModuleOf(
		distage.Make[string]().Named("database").FromResource(open("database")),
		distage.Make[string]().Named("cache").FromResource(distage.Resource[string](open("cache")).AddDependency(distage.NamedKey[string]("database"))),
	)
	injector := distage.NewInjector()
	plan, err := injector.Plan(module, distage.Activate(), distage.NamedKey[string]("cache"))
	if err != nil {
		fmt.Println(err)
		return
	}
	locator, err := injector.Produce(ctx, plan)
	if err != nil {
		fmt.Println(err)
		return
	}
	cache, _ := distage.GetNamed[string](locator, "cache")
	fmt.Println("using", cache)
	if err := locator.Close(ctx); err != nil {
		fmt.Println(err)
	}
	// Output:
	// open database
	// open cache
	// using cache
	// close cache
	// close database
}

// Run cancels and joins the worker before returning, even if the caller never waits on it.
func ExampleFork() {
	names := make(chan string)
	module := distage.ModuleOf(
		distage.Make[Greeter]().From(NewCasual),
		distage.Make[distage.Fiber]().FromResource(func(g Greeter) distage.Lifecycle[distage.Fiber] {
			return distage.Fork(func(ctx context.Context) error {
				for {
					select {
					case name := <-names:
						fmt.Println(g.Greet(name))
					case <-ctx.Done():
						fmt.Println("worker stopped")
						return ctx.Err()
					}
				}
			})
		}),
	)
	err := distage.NewInjector().Run(ctx, module, distage.Activation{}, func(f distage.Fiber) {
		select {
		case names <- "Ada":
		case <-f.Done(): // Run reports the worker's error on release
		}
	})
	fmt.Println("returned:", err)
	// Output:
	// Hi Ada
	// worker stopped
	// returned: <nil>
}

// The elements of a set are bound one by one, each under its own condition.
func ExampleMany() {
	module := distage.ModuleOf(
		distage.Many[string]().
			AddValue("always").
			AddValue("only polite").Tagged(Style.Is("polite")).
			Add(func(g Greeter) string { return g.Greet("set") }),
		Greetings,
	)
	err := distage.NewInjector().Run(ctx, module, distage.Activate(Style.Is("casual")), func(all []string) {
		fmt.Println(strings.Join(all, " | "))
	})
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// always | Hi set
}

// The set includes the casual greeter only when the application also needs it.
func ExampleSetDSL_Weak() {
	module := distage.ModuleOf(
		distage.Make[casual]().FromValue(casual{}),
		distage.Many[Greeter]().Weak(distage.KeyOf[casual]()),
	)
	inj := distage.NewInjector()
	if err := inj.Run(ctx, module, distage.Activation{}, func(gs []Greeter) {
		fmt.Println(len(gs))
	}); err != nil {
		panic(err)
	}
	if err := inj.Run(ctx, module, distage.Activation{}, func(gs []Greeter, _ casual) {
		fmt.Println(gs[0].Greet("Ada"))
	}); err != nil {
		panic(err)
	}
	// Output:
	// 0
	// Hi Ada
}

// A modification transforms a component after it was made, wherever it was bound. It names its
// dependencies like a constructor does; its first parameter is the component.
func ExampleModify() {
	shout := distage.Fn2(func(b *Banner, title string) *Banner {
		return &Banner{text: strings.ToUpper(b.text) + " (" + title + ")"}
	}).AnnotateArg(1, "title")
	module := distage.ModuleOf(Greetings, distage.Modify[*Banner]().By(shout))
	err := distage.NewInjector().Run(ctx, module, distage.Activate(Style.Is("casual")), func(b *Banner) {
		fmt.Println(b.text)
	})
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// HI ADA (Countess)
}

// A factory is a function that makes a new value on every call. Some of the parameters of the
// constructor come from the caller, the rest are injected once.
func ExampleFactory() {
	type Letter struct{ text string }
	type LetterWriter func(recipient string) Letter
	newLetter := func(g Greeter, recipient string) Letter { return Letter{text: g.Greet(recipient)} }

	module := distage.ModuleOf(
		Greetings,
		distage.Make[LetterWriter]().From(distage.Factory[LetterWriter](newLetter)),
	)
	err := distage.NewInjector().Run(ctx, module, distage.Activate(Style.Is("polite")), func(write LetterWriter) {
		fmt.Println(write("Grace").text)
		fmt.Println(write("Edsger").text)
	})
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// Good day, Countess Grace
	// Good day, Countess Edsger
}

// A subcontext makes its component anew for every run, from a module of its own and from what the
// caller passes; what that module does not bind is shared with the application.
func ExampleSubcontext() {
	type Visitor string
	type Welcome struct{ text string }
	perVisit := distage.ModuleOf(
		distage.Make[*Welcome]().From(func(g Greeter, v Visitor) *Welcome { return &Welcome{text: g.Greet(string(v))} }),
	)
	module := distage.ModuleOf(
		Greetings,
		distage.MakeSubcontext[*Welcome](perVisit).LocalDependency(distage.KeyOf[Visitor]()),
	)
	err := distage.NewInjector().Run(ctx, module, distage.Activate(Style.Is("casual")), func(visit distage.Subcontext[*Welcome]) error {
		for _, v := range []Visitor{"Ada", "Alan"} {
			err := visit.Run(ctx, func(w *Welcome) error { fmt.Println(w.text); return nil }, distage.Local(v))
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// Hi Ada
	// Hi Alan
}

// A named dependency is declared on the binding, or by a struct whose fields are tagged. The tag
// is plain text: the struct does not refer to this package.
func ExampleBoundDSL_AnnotateArg() {
	type Replication struct{ from, to string }
	byPosition := func(primary, replica string) *Replication { return &Replication{primary, replica} }

	type Databases struct {
		Primary string `di:"primary"`
		Replica string `di:"replica"`
	}
	byStruct := func(dbs Databases) Replication { return Replication{dbs.Primary, dbs.Replica} }

	module := distage.ModuleOf(
		distage.Make[string]().Named("primary").FromValue("db-1"),
		distage.Make[string]().Named("replica").FromValue("db-2"),
		distage.Make[*Replication]().From(byPosition).AnnotateArg(0, "primary").AnnotateArg(1, "replica"),
		distage.Make[Replication]().From(byStruct),
	)
	err := distage.NewInjector().Run(ctx, module, distage.Activate(), func(a *Replication, b Replication) {
		fmt.Println(a.from, "->", a.to)
		fmt.Println(b.from, "->", b.to)
	})
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// db-1 -> db-2
	// db-1 -> db-2
}

// A test replaces what it has to. The override replaces every binding of the key, whatever its
// condition.
func ExampleModule_OverriddenBy() {
	type fake struct{ Greeter }
	forTest := Greetings.OverriddenBy(distage.ModuleOf(
		distage.Make[Greeter]().FromValue(fake{casual{}}),
	))
	// no activation is needed any more: nothing depends on the style
	err := distage.NewInjector().Run(ctx, forTest, distage.Activate(), func(b *Banner) { fmt.Println(b.text) })
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// Hi Ada
}

// Functoids compose: the result declares everything that its parts need.
func ExampleMap2() {
	length := distage.Fn1(func(b *Banner) int { return len(b.text) })
	title := distage.Identity[string]().AnnotateArg(0, "title")
	summary := distage.Map2(length, title, func(n int, t string) string { return fmt.Sprintf("%d characters for the %s", n, t) })

	p, _ := summary.Provider()
	fmt.Println(p.Dependencies())
	module := distage.ModuleOf(Greetings, distage.Make[string]().From(summary))
	err := distage.NewInjector().Run(ctx, module, distage.Activate(Style.Is("casual")), func(s string) { fmt.Println(s) })
	if err != nil {
		fmt.Println(err)
	}
	// Output:
	// [*distage_test.Banner string@title]
	// 6 characters for the Countess
}

// Mistakes in definitions do not panic. They are reported, with the place of the definition, when
// the module is validated, planned or verified.
func ExampleModule_Validate() {
	module := distage.ModuleOf(
		distage.Make[Greeter]().From(NewBanner),                            // a *Banner is not a Greeter
		distage.Make[*Banner]().Tagged(Style.Is("formal")).From(NewBanner), // "formal" is not a style
	)
	var first *distage.DefinitionError
	err := module.Validate()
	if errors.As(err, &first) {
		fmt.Println(first.Key, "-", first.Err)
	}
	fmt.Println(strings.Count(err.Error(), "\n")+1, "mistakes")
	// Output:
	// distage_test.Greeter - gore_test.NewBanner produces *distage_test.Banner, which is not assignable to distage_test.Greeter
	// 2 mistakes
}
