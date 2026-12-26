# gore: distage for Go

A dependency injection library in which one module describes every way to assemble an
application, and all of them can be checked before anything is constructed. It is a Go port of the
core of [distage](https://izumi.7mind.io/distage/), the dependency injection library of the Scala
project [Izumi](https://github.com/7mind/izumi), and of its role launcher, which makes one program
of several entrypoints and lets every launch choose among them.

**Status:** new and unreleased. The API can still change and there are no tagged versions. It needs
Go 1.26 or later and has no dependencies outside the standard library.

## The idea in one file

An application is mostly the same in production and in tests; a few parts differ. Here the
repository is either Postgres or an in-memory fake. Both variants are in one module, and the module
is checked as a whole. This is [`examples/quickstart/main.go`](examples/quickstart/main.go):

```go
// Command quickstart shows the idea of distage in one file: an application that can be assembled
// in two ways, a check of both, and a run of each.
package main

import (
	"context"
	"fmt"
	"os"

	distage "github.com/7mind/gore"
)

// The application. Its types and constructors do not refer to the library.

type Repository interface{ Describe() string }

type Postgres struct{ dsn string }

type InMemory struct{}

func (p *Postgres) Describe() string { return "postgres at " + p.dsn }
func (*InMemory) Describe() string   { return "memory" }

type Config struct{ DSN string }

// NewPostgres returns the repository and what releases it.
func NewPostgres(cfg Config) (*Postgres, func(), error) {
	fmt.Println("connect to", cfg.DSN)
	return &Postgres{dsn: cfg.DSN}, func() { fmt.Println("disconnect from", cfg.DSN) }, nil
}

func NewInMemory() *InMemory { return &InMemory{} }

type Service struct{ repo Repository }

func NewService(repo Repository) *Service { return &Service{repo: repo} }

func (s *Service) Serve() { fmt.Println("serving from", s.repo.Describe()) }

// The ways to assemble it: one axis with two choices, and a binding of the repository for each.

var Repo = distage.DefineAxis("repo", "prod", "dummy")

var App = distage.ModuleOf(
	distage.Make[Repository]().Tagged(Repo.Is("prod")).FromResource(NewPostgres),
	distage.Make[Repository]().Tagged(Repo.Is("dummy")).From(NewInMemory),
	distage.Make[*Service]().From(NewService),
)

func main() {
	ctx := context.Background()
	injector := distage.NewInjector()
	service := distage.Roots(distage.KeyOf[*Service]())

	// App has a mistake that shows only in production: nothing binds Config. Verification finds
	// it without connecting to anything.
	fmt.Println(injector.Verify(App, service))

	fixed := distage.ModuleOf(App, distage.Make[Config]().FromValue(Config{DSN: "db.internal/shop"}))
	fmt.Println(injector.Verify(fixed, service))

	// Run plans what the function needs, constructs it, calls the function and releases
	// everything. The in-memory assembly never touches Config or Postgres.
	for _, repo := range []string{"dummy", "prod"} {
		err := injector.Run(ctx, fixed, distage.Activate(Repo.Is(repo)), func(s *Service) { s.Serve() })
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
```

`go run ./examples/quickstart` prints:

```text
verification failed: 1 failure, 0 unused bindings

missing binding: main.Config
    path: *main.Service -> main.Repository -> main.Config
    needed by:
        make main.Repository {repo:prod} := main.NewPostgres(main.Config) *main.Postgres (quickstart/main.go:45)
    under: repo:prod
    counterexample: repo:prod
verification passed: every permitted activation gives a plan (5 pairs of a key and a partial activation examined)
serving from memory
connect to db.internal/shop
serving from postgres at db.internal/shop
disconnect from db.internal/shop
```

What happened:

- `Verify` found that the production variant cannot be assembled. It names the missing component,
  the chain of dependencies that leads to it, the binding that needs it and an activation that
  reproduces the failure. `NewPostgres` was not called to find this out.
- `Run` with `repo:dummy` constructed two components. `Config` and `Postgres` are not part of that
  plan, so they were neither constructed nor required.
- `Run` with `repo:prod` connected, served and disconnected: what a constructor acquires is
  released when the run ends, in reverse order of acquisition.

## Install

```sh
go get github.com/7mind/gore
```

The module path ends in `gore` and the package is named `distage`, so import it with its name:

```go
import distage "github.com/7mind/gore"
```

## Concepts

| Concept | Meaning | In code |
| --- | --- | --- |
| Key | A component: its type and, optionally, a name | `KeyOf[T]()`, `NamedKey[T]("name")` |
| Functoid | A function together with the list of what it needs | `Of`, `Fn1`..`Fn10`, `Map`, `Zip` |
| Binding | How the component of a key is made, and under which choices | `Make`, `Many`, `Modify`, `MakeSubcontext` |
| Module | An immutable collection of bindings | `ModuleOf`, `OverriddenBy` |
| Axis | A dimension in which assemblies differ, with a closed list of choices | `DefineAxis("repo", "prod", "dummy")` |
| Activation | A choice on some or all axes | `Activate(Repo.Is("prod"))` |
| Plan | Which bindings make the roots, and in which order | `Injector.Plan` |
| Locator | The components that executing a plan produced | `Injector.Produce`, `Get`, `Close` |
| Report | Whether every activation gives a plan | `Injector.Verify` |

A plan is computed from declarations alone. A functoid has no way to ask for a component while it
runs, so everything a constructor needs is known before it is called. That is what makes it
possible to plan, to leave out what the roots do not need, and to verify.

## Definitions

```go
distage.Make[Repository]().From(NewPostgresRepository)       // a constructor; the result must be assignable to the key
distage.Make[Config]().FromValue(cfg)                        // a value
distage.Make[*sql.DB]().FromResource(OpenDB)                 // a constructor that also returns a cleanup
distage.Make[Repository]().Using(distage.KeyOf[*Postgres]()) // the component of another key
distage.Make[*sql.DB]().Named("replica").From(OpenReplica)   // a second component of one type
distage.Make[Repository]().Tagged(Repo.Is("prod")).From(NewPostgresRepository) // only under a choice
```

A constructor is `func(dependencies...) T` or `func(dependencies...) (T, error)`. A parameter of
type `context.Context` receives the context of the call that constructs. With `FromResource` the
constructor returns a cleanup next to the value, as `func()`, `func() error` or
`func(context.Context) error`, or it returns a `distage.Lifecycle[T]`.

A mistake in a definition does not panic, because modules are usually package-level values. It is
kept with the position of the definition and returned by `Module.Validate`, and by planning and
verification: a constructor of the wrong shape, a result that is not assignable to the key, a
choice that its axis does not have.

### Which binding is selected

The bindings of a key whose tags contradict the activation are dropped. Then:

- if one binding is left, it is selected;
- if several are left, the one whose tags include the tags of all the others is selected, provided
  the activation satisfies it. So an untagged binding is a default, and a more specific binding
  overrides a less specific one;
- if several are left and none is such, they conflict and planning fails;
- if none is left, the key is missing and planning fails.

Counting tags is not the rule, and neither is "filter, then expect one". The full rule, with the
cases that upstream tests use and the meaning of an activation that leaves an axis open, is in
[docs/activation-semantics.md](docs/activation-semantics.md).

### Sets and modifications

The elements of a set are bound one by one, each under its own condition; the component is a slice.
A modification transforms a component after it was made, wherever it was bound.

```go
distage.Many[HealthCheck]().
	Add(RepositoryCheck).
	Add(DataDirCheck).Tagged(Repo.Is(RepoProd)).
	Add(PaymentsCheck).Tagged(World.Is(WorldReal)),

distage.Modify[*slog.Logger]().By(func(log *slog.Logger) *slog.Logger { return log.With("app", "shop") }),
```

`Ref` adds a component by key and makes the set depend on it. `Weak` adds the same instance only
if another path from the roots already needs it. For example, an HTTP server can take `[]Route`
without starting the admin API unless a selected role also needs `*AdminAPI`:

```go
distage.Many[Route]().
	Ref(distage.KeyOf[*Health]()).
	Weak(distage.KeyOf[*AdminAPI]())
```

A weak target must be bound in this scope. A value from a parent locator or a caller-supplied
local does not count. A retained member participates in dependency ordering and cycle checks.

### Background workers

`Fork` makes a goroutine a resource. Bind it directly or in a constructor that receives its
dependencies. Here `RefreshLoop` has the signature `func(context.Context) error`:

```go
distage.Make[distage.Fiber]().FromResource(func(index *Index) distage.Lifecycle[distage.Fiber] {
	return distage.Fork(index.RefreshLoop)
})
```

Only a plan that needs the `Fiber` starts it. Each acquisition starts a new worker with a child
of the provisioning context. It does not wait for readiness. To supervise a worker, select on
`f.Done()` and call `f.Wait()` for its result. `f.Cancel()` asks it to stop.

Closing the locator cancels the worker and waits for it **before releasing its dependencies**.
The worker must honour cancellation; a cleanup deadline cannot force a goroutine to stop.
`Wait` and cleanup both report failures, including panics. Returning `context.Canceled` itself
when cancelled is normal shutdown. See `ExampleFork` in [example_test.go](example_test.go).

### Named dependencies

Parameters of a Go function have no names that a library could read. A named dependency is declared
on the binding, or the constructor takes a struct with tagged fields. The tag is plain text, so the
struct does not refer to this library.

```go
distage.Make[*Replication]().From(NewReplication).AnnotateArg(0, "primary").AnnotateArg(1, "replica")

type Databases struct {
	Primary *sql.DB `di:"primary"`
	Replica *sql.DB `di:"replica"`
}

func NewReplication(dbs Databases) *Replication
```

### Functoids

`From` accepts a plain function and reads its signature by reflection. `Fn1`, `Fn2` and so on do
the same with compile-time types and call the constructor without reflection (`FnE1`, ... for
constructors that return an error). Functoids compose, and a composition declares everything its
parts need:

```go
length := distage.Fn1(func(b *Banner) int { return len(b.text) })
title := distage.Identity[string]().AnnotateArg(0, "title")
summary := distage.Map2(length, title, func(n int, t string) string {
	return fmt.Sprintf("%d characters for the %s", n, t)
})
// summary depends on *Banner and on the string named "title"
```

The combinators are `Pure`, `Identity`, `Map`, `Map2`, `Zip`, `Ap`, `FlatAp`, `AddDependency`,
`AnnotateArg` and `AnnotateType`. There is no `FlatMap`: what a computation needs must not depend
on a value that exists only when it runs.

### Subcontexts

A subcontext makes its component anew for every run, from a module of its own and from values the
caller passes, and releases it when the run ends. A typical use is one request:

```go
// what is bound here is made for every request
var Requests = distage.ModuleOf(
	distage.Make[RequestLog]().From(NewRequestLog),
	distage.Make[*OrderHandler]().From(NewOrderHandler),
)

// in the module of the application
distage.MakeSubcontext[*OrderHandler](Requests).LocalDependency(distage.KeyOf[Request]()),

// in a component of the application
func (s *Server) Handle(ctx context.Context, req Request) (Receipt, error) {
	var receipt Receipt
	err := s.handle.Run(ctx, func(h *OrderHandler) (err error) {
		receipt, err = h.Handle(ctx)
		return err
	}, distage.Local(req))
	return receipt, err
}
```

What the module of a subcontext does not bind comes from the application and is shared by all
runs. The module is planned and verified together with the application, so a missing binding inside
a subcontext is found before the first request.

### Factories

A factory is a function that makes a new value on every call. Some parameters of the constructor
come from the caller, the rest are injected once:

```go
type LetterWriter func(recipient string) Letter

func NewLetter(g Greeter, recipient string) Letter

distage.Make[LetterWriter]().From(distage.Factory[LetterWriter](NewLetter))
```

### Replacing bindings in tests

```go
forTest := App.OverriddenBy(distage.ModuleOf(
	distage.Make[PaymentGateway]().FromValue(fakeGateway),
))
```

An override replaces every binding of the key, whatever its tags. Elements of sets and
modifications accumulate.

## Planning, running, verifying

```go
injector := distage.NewInjector()

plan, err := injector.Plan(App, distage.Activate(Repo.Is("prod")), distage.KeyOf[*Server]())
fmt.Println(plan)       // the steps, in order, with the positions of the definitions
fmt.Println(plan.DOT()) // the same as a Graphviz graph

locator, err := injector.Produce(ctx, plan)
defer locator.Close(context.Background())
server, err := distage.Get[*Server](locator)

// or all of it at once
err = injector.Run(ctx, App, activation, func(server *Server) error { return server.Serve(ctx) })
```

A plan can be produced any number of times; every execution has its own components.
`distage.NewInjector(distage.Inherit(locator))` plans and produces on top of an existing locator.

Planning reports every failure it finds, not the first: missing bindings with the path from a
root, conflicts with the bindings concerned, conditions on an axis that the activation leaves open,
and dependency cycles.

```go
report := injector.Verify(App,
	distage.Roots(distage.KeyOf[*Server]()),
	distage.Exclude(Repo.Is("dummy"), Scene.Is("provided")), // a combination that is not supported
	distage.Provided(distage.KeyOf[io.Writer]()),            // comes from outside
)
if err := report.Err(); err != nil { ... }
```

`Verify` decides whether planning the roots succeeds under every complete activation that is not
excluded. The answer is exact: it is the answer that planning under each of those activations
would give, computed without enumerating them. A report lists

- every distinct failure, as planning reports it, with the partial activation that causes it and a
  complete activation to reproduce it;
- bindings that could apply and are never selected. They fail verification unless `AllowUnused` is
  given. Weak elements are optional and are not listed as unused;
- whether the work stopped at its `Budget`. An incomplete report is not a success.

## Roles

An application often has several entrypoints: a server, a migration, a one-off report. Package
`roles` puts them into one program and lets every launch choose which of them to run, as the role
launcher of distage-framework does. A role is a component that is started from the command line: a
task does its work and ends, a service runs until the application is stopped.

```go
// A component that both roles use.
type Database struct{ name string }

func Connect() (*Database, func(), error) {
	fmt.Println("connect to postgres")
	return &Database{name: "postgres"}, func() { fmt.Println("disconnect from postgres") }, nil
}

// Migrate is a task: it does its work and ends.
type Migrate struct{ db *Database }

func (m *Migrate) Start(_ context.Context, args cli.EntrypointArgs) error {
	fmt.Println("migrate", m.db.name, "to version", strings.Join(args.FreeArgs, " "))
	return nil
}

// API is a service: it runs until the application is stopped.
type API struct{ db *Database }

var (
	apiOptions = cli.NewParserDef()
	listen     = apiOptions.Arg("listen", "l", "the address to listen on", "<host:port>")
)

func (a *API) Start(_ context.Context, args cli.EntrypointArgs) (distage.Release, error) {
	address, _ := args.FindValue(listen)
	fmt.Println("serve", a.db.name, "on", address.Value)
	return func(context.Context) error { fmt.Println("stop serving"); return nil }, nil
}

var Repo = distage.DefineAxis("repo", "prod", "dummy")

// The roles are declared next to the components they use.
var Shop = roles.App{
	Name: "shop",
	Module: distage.ModuleOf(
		roles.MakeTask[*Migrate](roles.Descriptor{ID: "migrate", Doc: "bring the schema to a version", FreeArgs: true}).
			From(func(db *Database) *Migrate { return &Migrate{db: db} }),
		roles.MakeService[*API](roles.Descriptor{ID: "api", Doc: "serve the API", Options: apiOptions}).
			From(func(db *Database) *API { return &API{db: db} }),

		distage.Make[*Database]().Tagged(Repo.Is("prod")).FromResource(Connect),
		distage.Make[*Database]().Tagged(Repo.Is("dummy")).FromValue(&Database{name: "memory"}),

		roles.Bundled, // :help, :all-tasks, :all-roles
	),
	DefaultActivation: distage.Activate(Repo.Is("dummy")),
}

// One launch runs the roles that its command line names. In a program this is
//
//	func main() { roles.Main(Shop) }
//
// and the command line is
//
//	shop -u repo:prod :migrate 42 :api --listen=:8080
func Example() {
	err := Shop.Run(context.Background(),
		[]string{"-u", "repo:prod", ":migrate", "42", ":api", "--listen=:8080"},
		roles.WithOutput(os.Stdout, io.Discard), // leave the log of the launcher out
		roles.ExitImmediately(),                 // do not wait for a signal
	)
	fmt.Println("error:", err)
	// Output:
	// connect to postgres
	// migrate postgres to version 42
	// serve postgres on :8080
	// stop serving
	// disconnect from postgres
	// error: <nil>
}
```

In a program the last part is `func main() { roles.Main(Shop) }`, and the launch above is the
command line `shop -u repo:prod :migrate 42 :api --listen=:8080`.

- **One plan for the launch.** The roles named on the command line are the roots of one plan. The
  database above is connected once for both roles, and a launch of `:migrate` alone constructs
  nothing of the API.
- **Order.** Tasks run first, in the order of the command line; then the services start. On SIGINT
  or SIGTERM, or when a component asks for it through `roles.ShutdownInitiator`, the services are
  stopped in reverse and everything acquired is released. The same happens when a task or a service
  fails, and the failure is returned.
- **The command line.** Options of the application come first, then a section per role:
  `shop [options] :role [options] [-- free arguments] :role ...`. The launcher understands
  `-u axis:choice` (repeatable), `-ll level` and `-lf text|json` for its `log/slog` logger. An
  application declares further options in `App.Options`, a role in its descriptor. An option that
  nobody declared is an error, as are free arguments for a role that takes none, an unknown role
  and an unknown choice.
- **Bundled roles.** `roles.Bundled` adds `:help`, which prints the options, the roles and the
  axes, and `:all-tasks` and `:all-roles`.
- **Checked in a test.** `App.Check` verifies that every role can be assembled under every
  activation, without starting anything. Its configuration can leave roles out (`"* -experimental"`)
  and exclude combinations of choices that the application does not support
  (`"repo:dummy world:real"`).

```go
func TestWiring(t *testing.T) {
	if err := Shop.Check(roles.CheckConfig{}).Err(); err != nil {
		t.Fatal(err)
	}
}
```

Package `cli` is the parser of that command line. It parses 34,425 recorded command lines as the
parser of the Scala launcher does and renders the same help text. [docs/roles.md](docs/roles.md)
describes a launch step by step, what happens on every kind of failure, and the differences from
upstream; the main ones are that roles come from the module instead of from scanned plugins, that
there are no configuration files, and that undeclared options are errors.

## What is guaranteed

- Planning and verification call no constructor and acquire nothing.
- Only what the roots need is planned and constructed. A missing dependency, a conflict or a cycle
  among bindings that nothing needs does not fail planning. Mistakes in the definitions themselves
  are reported for the whole module.
- Components are constructed after their dependencies and, among those that could come next, in the
  order of definition. Planning the same input twice gives the same plan.
- What was acquired is released in reverse order: when a locator is closed, when a constructor
  fails or panics halfway, and when the context is cancelled between two steps. Every release runs,
  whatever the others return.
- Modules, plans and injectors are immutable and may be shared between goroutines. A locator is
  read-only once it is returned, and reading it needs no lock.

## Relation to Scala distage

The phases, the names and the rule that selects bindings are those of distage. The rule was not
ported from the documentation: the answers of the released `distage-core` 1.2.25 on 4,000 generated
modules were recorded and are replayed as ordinary tests. Of 56,459 cases, 52,885 agree and 3,574
differ in the one way listed first below; there is no other difference.

Deliberate differences:

1. A set element or a modification with a condition on an axis that the activation leaves open
   fails planning only if its key is needed. Upstream refuses the whole module.
2. A key that nothing binds is a planning error, unless a parent locator has it. Upstream plans it
   as an import.
3. Verification is exact and works on declared axes. On two small modules the upstream verifier
   passes although the upstream planner leaves a needed key unbound, and on another it reports a
   default binding as shadowed although the planner selects it. The inputs and the recorded answers
   are in `internal/conformance/oracle/verifier-repro.in` and `.out`.
4. A binding is identified by its definition, because Go functions cannot be compared.
5. Dependency cycles are errors. There are no proxies.
6. Modifications apply in the order of their definition.

The role launcher and its command-line parser are ported from distage-framework; see
[Roles](#roles) above and [docs/roles.md](docs/roles.md).

Not ported: auto-sets, `Roots.Everything`, locator privacy, integration checks, by-name
parameters, automatic implementations of interfaces, effect types, configuration
binding, plugins and the testkit.

[docs/design-decisions.md](docs/design-decisions.md) gives the reasons and the rejected
alternatives, [docs/upstream-reference.md](docs/upstream-reference.md) the upstream revisions.

## How it was checked

| What | How |
| --- | --- |
| Selection of bindings | 56,459 recorded answers of Scala distage, replayed against the solver and through the public API |
| Verification | Compared with planning under every activation on 40,000 random problems per run, and by a fuzz target |
| Releases | A failure injected at every constructor call of 516 random plans, as an error and as a panic |
| Subcontexts | The tests of upstream `SubcontextTest` that do not concern effect types, transcribed |
| Command-line parser | 34,425 recorded answers of the Scala parser, and the help it renders for six schemas, byte for byte |
| Role launcher | The tests of upstream `RoleAppTest` that are in scope, transcribed; and the example program, built and run as a process that is stopped by SIGINT and by SIGTERM |
| The tests themselves | A fixed list of 264 single changes to the library, each of which the tests must notice (`make mutants`) |

## Performance

Single runs on one shared machine (Xeon Platinum 8468), on generated modules in which three keys in
ten have a binding per choice of some axis. They show orders of magnitude, nothing more.

| Operation | Size | Time |
| --- | --- | --- |
| `Plan` | 1,000 keys | 2.3 ms |
| `Plan` | 10,000 keys | 32 ms |
| `Verify` | 1,000 keys, 8 axes of 3 choices (6,561 activations) | 9 ms |
| `Verify` | 10,000 keys, 12 axes of 3 choices (531,441 activations) | 0.31 s |
| `Produce` and `Close` | 771 components | 0.13 ms |
| One constructor call | by reflection / through `Fn2` / direct | 520 ns / 110 ns / 25 ns |

The cost of verification depends on the module, not on the number of activations. A module can be
built that makes it exponential in the number of axes; `Budget` turns that into an incomplete
report.

## Examples

- [`example_test.go`](example_test.go): one runnable example per feature.
- [`roles/example_test.go`](roles/example_test.go): the role application quoted above, and
  examples of the wiring check and of a component that ends the application.
- [`examples/shop`](examples/shop): an application with three axes (repository, outside world, who
  manages the data directory), a set, a modification, a factory, a subcontext per request and
  resources. Its tests assemble it for production, for an integration test and for a unit test, and
  show a broken variant with its counterexample. It is also a role application
  ([`launcher.go`](examples/shop/launcher.go)) with a service, two tasks and options of its own:

```sh
go run ./examples/shop/cmd/shop :help
go run ./examples/shop/cmd/shop :seed alice:100 bob:200           # place two orders and end
go run ./examples/shop/cmd/shop :api --listen=127.0.0.1:8080      # serve until interrupted
go run ./examples/shop/cmd/shop -u repo:prod :seed alice:100 :api # seed, then serve from the same repository
go run ./examples/shop/cmd/shop -u world:real --payments-url=http://127.0.0.1:9000 :health  # needs a payment service there
```

## Development

`nix develop` provides Go 1.27, Go 1.26 and scala-cli. Without Nix, any Go from 1.26 runs the tests.

```sh
make check     # vet, tests, race tests, and the tests on Go 1.26
make mutants   # every listed change to the library must fail a test
make record    # record the corpus again from Scala distage (scala-cli, network)
```

| Document | Content |
| --- | --- |
| [docs/activation-semantics.md](docs/activation-semantics.md) | The specification: selection, sets, reachability, subcontexts, verification, differences from upstream |
| [docs/roles.md](docs/roles.md) | Roles and the launcher: the command line, what a launch does, failures, the wiring check, differences from upstream |
| [docs/architecture.md](docs/architecture.md) | Phases, packages, the path from a definition to a component |
| [docs/design-decisions.md](docs/design-decisions.md) | Decisions, rejected alternatives, limits |
| [docs/upstream-reference.md](docs/upstream-reference.md) | Upstream revisions and sources |

## Limits

- Provisioning is sequential: `Fork` starts background work, not parallel constructors.
- Dependency cycles are rejected, not resolved.
- The recorded corpus covers bindings, set elements and modifications in small acyclic modules. It
  does not cover weak references or subcontexts.
- The role launcher reads no configuration files. An application declares options of its command
  line instead.

## Licence

[MIT](LICENSE).
