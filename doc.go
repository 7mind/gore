// Package distage is a dependency injection library whose modules describe every way an
// application can be assembled, and which can check all of them. It is a Go port of the core of
// distage from the Izumi project (https://github.com/7mind/izumi).
//
// # The idea
//
// Most of an application is the same in production, in an integration test and in a unit test;
// some parts differ. distage keeps all variants in one description:
//
//   - An [Axis] is a dimension in which assemblies differ, with a closed list of choices:
//     the repository is "prod" or "dummy", the outside world is "real" or "mock".
//   - A [Module] lists bindings. A binding says how the component of a [Key] is made and, with
//     Tagged, under which choices it applies.
//   - An [Activation] picks choices. With root keys it turns the module into a [Plan]: which
//     binding makes every component that the roots need, and in which order.
//   - An [Injector] executes a plan and returns a [Locator] with the components.
//
// The plan is computed from declarations alone. No constructor runs before the plan exists, so a
// missing binding, a conflict or a dependency cycle is known before anything is constructed, and
// what the roots do not need is not constructed at all.
//
// Because a module is a description, more can be asked of it than one plan. [Injector.Verify]
// decides whether every activation gives a valid plan, without trying them one by one, and names
// an activation that does not.
//
// # Definitions
//
// Constructors are ordinary functions and do not refer to this package:
//
//	func NewOrderService(repo Repository, gateway PaymentGateway, log *slog.Logger) *OrderService
//
// Bindings are made with [Make], sets with [Many], modifications with [Modify] and subcontexts
// with [MakeSubcontext]:
//
//	var Repo = distage.DefineAxis("repo", "prod", "dummy")
//
//	var App = distage.ModuleOf(
//		distage.Make[Repository]().Tagged(Repo.Is("prod")).From(NewPostgresRepository),
//		distage.Make[Repository]().Tagged(Repo.Is("dummy")).From(NewMemoryRepository),
//		distage.Make[*OrderService]().From(NewOrderService),
//	)
//
// A mistake in a definition does not panic: modules are usually package-level values. It is kept
// with the position of the definition and reported by [Module.Validate], by planning and by
// verification.
//
// # Functoids
//
// What a binding holds is a [Functoid]: a function together with the list of what it needs. [Of]
// extracts one from a constructor by reflection; [Fn1], [Fn2] and so on do it with compile-time
// types and without reflection at call time. Functoids compose ([Map], [Map2], [Zip], [Ap]) and
// their parameters can be renamed ([AnnotateArg]); the composition declares everything its parts
// need. There is no way to ask for a component while a functoid runs, which is what makes
// planning possible.
//
// # Running
//
//	err := distage.NewInjector().Run(ctx, App, distage.Activate(Repo.Is("dummy")),
//		func(service *OrderService) error { return service.Serve(ctx) })
//
// [Injector.Run] plans the parameters of the function, constructs them, calls the function and
// releases what was acquired, in reverse order. [Injector.Plan] and [Injector.Produce] do the same
// in steps, and [Get] reads a locator. [Fork] makes a background goroutine a resource: closing
// the locator cancels and joins the worker before releasing its dependencies.
//
// # Several entrypoints
//
// Package roles, in github.com/7mind/gore/roles, runs an application that has several
// entrypoints, such as a server and a migration, and lets every launch choose among them on its
// command line. Package cli, beside it, parses that command line.
//
// # Where the rules are written down
//
// The rule that selects a binding, the meaning of an activation that leaves axes open, and what
// verification reports are specified in docs/activation-semantics.md of the repository, together
// with the differences from the Scala implementation and how far the agreement was checked.
package distage
