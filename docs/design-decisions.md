# Design decisions

What was decided, what was rejected and why. Deviations from the Scala implementation that concern
which binding is selected are listed in `activation-semantics.md`, "Differences from upstream";
this file gives the reasons that are not about semantics, and the limits of the port.

## The language

**Go 1.26 is the baseline; Go 1.27 adds method forms.** Generic methods exist from Go 1.27. The
combinators are package-level functions (`Map`, `Map2`, `Zip`, `Ap`, `FlatAp`, `AnnotateType`), and
`functoid_go127.go` adds `Map`, `Map2` and `AnnotateType` as methods for toolchains that have them.
`Zip` and `FlatAp` cannot be methods: a method of `Functoid[T]` that mentions `Functoid[Pair[T, B]]`
or `Functoid[func(T) B]` is rejected by the compiler as an instantiation cycle.

**No code generation is asked of users.** The adapters `Fn0`..`Fn10` and `FnE0`..`FnE10` are
generated once, into the library (`go generate`, checked by `TestGeneratedAdaptersAreCurrent`).

**"Implements" cannot be a compile-time constraint.** Go has no way to say that a type parameter
implements another. `Make[Repository]().From(NewPostgres)` is therefore checked when the binding is
built, with `reflect.Type.AssignableTo`, and a mismatch is a definition error.

## Definitions

**Mistakes are collected, not raised.** Modules are package-level values, built when the program
starts. A panic there would take the program down before `main`, with a stack that points into
this library. A faulty definition is instead a binding with an error and the position of the
definition; `Validate`, `Plan`, `Verify` and `Run` return all of them at once. Rejected: panicking
(as most Go DI libraries do), and returning an error from every step of the DSL, which makes
definitions unreadable.

**A binding is identified by its definition.** Scala distage treats a module as a set: two bindings
with the same key, implementation and tags are one. Go functions cannot be compared, so "the same
implementation" cannot be decided. Every value of the DSL is a definition of its own; including one
definition several times, directly or through other modules, gives one binding; two definitions
that look alike are two. Consequences: a function that builds a module gives different bindings on
every call, and two elements of a set are always two elements.

**Every step of the DSL is a value.** `Tagged`, `Named`, `From` and the others return a new
definition and leave their receiver as it was, so a partially built definition can be reused. The
tests grow slices one element at a time before branching, because an `append` in place would only
show with spare capacity.

**Axes are declared, closed and identified by name.** An axis lists its choices. The verifier needs
the list: a choice that no binding mentions is still a configuration, and the upstream verifier,
which infers the choices from the tags, gives a wrong answer for it (`activation-semantics.md`).
Two declarations with one name are the same axis and must list the same choices; that lets two
packages declare an axis independently and catches the case in which they disagree. The type
parameter of `Axis` lets an application give each axis its own type of choices.

**Overrides are by key.** `OverriddenBy` replaces every binding of a key, whatever its tags, as
upstream does; elements and modifications accumulate. A single binding that overrides a set leaves
the elements of the set behind, which is reported as a definition error and not resolved silently.

## Functoids

**Dependencies are declared, never asked for.** A functoid is a function with the list of what it
needs. There is no parameter through which a constructor could reach the locator, and no `FlatMap`:
what a computation needs must not depend on a value that exists only at provisioning. `FlatAp`,
which upstream has, is applicative (both sides declare their dependencies) and is ported.

**Two ways to make one.** `Of` reads a signature by reflection and calls through `reflect.Call`;
`Fn1`, `Fn2`, ... take their types from type parameters and call directly. Measured on one
machine, a call through the first costs about 520 ns, through the second about 110 ns, and the
plain call 25 ns. Construction happens once per component, so the reflective form is the default
in examples.

**Names are given from outside or by a struct.** A constructor's parameters are positional and
unnamed. A named dependency is declared on the binding (`AnnotateArg(0, "primary")`), or the
constructor takes a struct whose fields carry `di:"name"` tags. The tag is plain text, so the
struct needs no import of this library. `AnnotateType` refuses a type that occurs more than once:
repeated types are common in Go constructors, and upstream's "name every parameter of this type"
would silently name both.

**`context.Context` is not a component.** A constructor parameter of that type receives the context
of the provisioning call. Binding a context would make it a singleton of the locator, which is what
contexts are not.

**Resources are recognised by their shape.** `FromResource` accepts `(T, func())`,
`(T, func() error)` and `(T, func(context.Context) error)`, each optionally with an error, and
`Lifecycle[T]` for those who prefer a value. A constructor with such a result must be bound with
`FromResource` explicitly: `(T, func())` could also be two values.

## Planning

**The semantics live in one place, on integers.** `internal/solver` has no reflection and no
generics. That made it possible to record the answers of the Scala implementation once and replay
them as ordinary tests, and it lets the planner and the verifier share the one function that
selects bindings.

**An unbound key is a planning error.** Upstream turns it into an import that fails at
provisioning. The injector knows its parent locator, so the planner can tell an import from a
mistake. `Verify` takes `Provided` for keys that will come from outside.

**Cycles are errors.** Upstream resolves them with runtime proxies. Go has none, and a cycle among
constructors is usually a design mistake that a factory or a subcontext expresses better.

**Weak set references are decided at planning time.** Looking up a component while building the
set would make membership depend on which component happened to be constructed first. The solver
first finds the bindings reached without weak references, then retains just the references to
those bindings. Verification uses the same rule within each activation. A weak element that is
never retained is not an unused binding: an application may include the registration without any
of the roles that use it.

**The order of construction is defined.** Every step comes after its dependencies; among the steps
that could come next, the one that the module defines first. Elements of a set and modifications
are applied in the order of their definition. Upstream leaves the order of modifications open.

## Verification

**Exact, and not by enumeration.** Three algorithms were prototyped against an exhaustive oracle
before the plan was written. On a synthetic module of 2,000 keys over 8 three-way axes (6,561
activations), restarting planning from the roots for every region of the activation space took
15 s, memoising verified regions per key took 7 min 42 s, and forward reachability with an
antichain of partial activations per key took 90 ms. The last is what the library uses. The library
version verifies 20,000 keys over 20 three-way axes (3.5 · 10⁹ activations) in about 5 s. Those
modules are favourable: most keys are soon reached under every activation. A module can be built
that forces exponentially many incomparable partial activations; the budget turns that into an
incomplete report, never into a success.

**The oracle stays in the tests.** Planning under every permitted activation is the definition of
the property. The verifier is compared with it on 40,000 random problems per run and by a fuzz
target. A random test with 60,000 cases once missed a real soundness defect of a prototype (a
region that only several exclusions forbid together); a directed test and a mutant now cover it.

**Unused bindings fail verification, narrowly.** A binding fails verification if it is never
selected although it could be: its key is needed under some permitted activation, and its tags hold
under some permitted activation. This is narrower than "no permitted activation selects it" in one
respect: a binding whose tags the exclusions forbid is not reported, because excluding a choice to
verify the rest would otherwise flag every binding of that choice. A binding named in a failure is
not listed a second time. `AllowUnused` turns the check into a listing.

**One failure, one counterexample, a count.** A defect that shows in many regions of the activation
space is reported once, with the first region, a complete activation to reproduce it, and the
number of regions. Reporting every region can be exponentially long.

## Provisioning

**Sequential.** Steps run one after another on the calling goroutine. Parallel provisioning was not
in scope and would need a policy for the order of releases.

**A background worker is a resource, not a parallel constructor.** `Fork` adapts the idea of
`Lifecycle.fork` to a goroutine with a child context. A worker runs until it returns or cooperates
with cancellation. Releasing it must wait even past a cleanup deadline: returning early would let
the locator close resources still in use. The application can observe the worker's exit through
`Fiber.Done` and `Wait`; it decides whether to stop. Cleanup also reports the result, so ignoring
the handle does not lose a failure. Only a bare `context.Canceled` returned with a cancelled
worker context is treated as success, not a deadline, a wrapped error or a joined error.

**A panic of a constructor is an error of `Produce`.** By the time it is returned, everything that
was acquired has been released, and the error carries the key, the binding and the stack. A
constructor that ends the goroutine (`runtime.Goexit`, which `t.FailNow` calls) cannot be turned
into an error, but what was acquired is released all the same. A panic of the function given to
`Run` or to `Subcontext.Run` is not converted: that function is the application, not a
constructor. The components are released and the panic continues.

**Cleanup does not inherit cancellation.** When `Produce` fails or `Run` ends because the context
was cancelled, release functions receive a context that is not cancelled, with a deadline only if
`CleanupTimeout` was given. `Close` passes on the context it is given.

**`Close` runs every release.** A release that fails or panics does not stop the others; the
errors come back joined. A second `Close` does nothing.

## Subcontexts and factories

**A subcontext is a scope of the same plan.** Its module is compiled into the same solver problem.
A key that it does not bind falls back to the enclosing module, and what is reached that way is a
dependency of the subcontext: constructed once, before it, and shared by all runs. So a missing
binding inside a subcontext is found when the application is planned, and verification covers
subcontexts without special cases.

**Local dependencies never fall back.** A key declared as a local dependency is supplied by the
caller of every run and is not looked for in the enclosing module, even if that module binds it.
A local dependency that the run needs and that is not given is refused before anything runs; one
that is declared and not needed may be left out, as upstream allows.

**Assisted injection is a function type.** `Factory[F]` builds a function of type `F` with
`reflect.MakeFunc`. Parameters of `F` feed the constructor parameters of the same type; a type that
occurs twice needs explicit positions. What a factory makes belongs to its caller: the locator
neither shares nor releases it. The same can always be written by hand, as a constructor that
returns a closure.

## Roles and the command line

What a launch does is specified in [roles.md](roles.md); this section gives the reasons.

**Roles are bindings with an annotation.** A role is declared where its component is bound, and the
launcher finds roles by reading the module. For that a binding can carry annotations: values that
planning ignores and tools read back (`Annotated`, `Binding.Annotations`). Upstream does the same
with a tag on the binding. Rejected: a registry of roles beside the module, which has to be kept
in step with it by hand; and an interface that a role type implements to describe itself, which
ties the name of a role to a type and needs an instance before anything is planned.

**Two functions declare roles.** `MakeTask[T Task]` and `MakeService[T Service]` let the compiler
check the kind. One function for both would need a constraint that is a union of two interfaces
with methods, which Go does not have, or a check at run time.

**A service returns its stop function.** `Start` returns when the service runs, with the function
that stops it. The launcher therefore knows when a service has started, can start the next one
after it, tell a failure to start from a later one, and stop the services one by one in reverse.
Rejected: a blocking `Run(ctx) error`, as is common with `errgroup`. With it all services end
together when the context does, in no order, and "has started" is not observable. A service
written that way is adapted in three lines: start a goroutine, return a function that cancels it
and waits.

**The launcher is a value.** Upstream assembles its launcher from bindings that an application can
override one by one. Here `roles.App` has fields for what applications set (name, module, default
activation, required roles, options), and what the launcher provides to the application is bound
in the module that is planned, where a binding of the application replaces it. That covers the
logger, the output and the rest of the table in roles.md without a second mechanism.

**The command line is checked against what is declared.** An option that neither the launcher, the
application nor the role declares is an error, as are free arguments for a role that takes none.
Upstream ignores both and lists the check as work to do. A mistyped `--lisen=:80` that silently
leaves a server on its default port is the case this prevents.

**The parser is upstream's, including what looks odd.** `:name` starts a role even after `--`, and
a flag before a plain word takes the word as its value. Both are kept, and 34,425 recorded parses
hold the port to it. Changing them would make a command line mean something else here than under
the Scala launcher while both accept it. Rejected: the standard `flag` package for each section,
whose grammar differs (it stops at the first free argument, and `-name value` and `-name=value`
are treated differently).

**Roles print to an output, the launcher logs elsewhere.** What a role is asked for (the help, a
report) goes to `roles.Output`, the standard output of a program; the log goes to the standard
error. The output of a task can then be piped, and a test captures the two separately.

**The wiring check plans what a launch plans.** `App.Check` builds the module of a launch, with
empty stand-ins for the values of a command line, and verifies the selected roles as roots. A
defect that a launch would meet under some activation is therefore one that the check meets.

**No configuration files.** Upstream's launcher loads HOCON files and binds their sections to
types. That is a subsystem of its own: a format, merging, and bindings from sections to types. It
is left out until the format is decided. An application declares options of its command line and
binds components that read them from `cli.RoleAppArgs`.

**The origin of a role is where the application declares it.** The position of a binding is that
of the caller of the function that makes it. For a role that function is in package `roles`, so
the position looks through that package to the line of the application.

## Naming

`Injector`, `Plan`, `Locator`, `Module` and `Subcontext` are the names of the Scala library. A
package cannot have both a type `Plan` and a function `Plan`, so planning, producing and verifying
are methods of `Injector`. Types are printed as `reflect` prints them, with one difference: the
type arguments of a generic type are qualified by their package name and not by the whole import
path.

## Not ported

Auto-sets, `Roots.Everything`, locator privacy, integration checks, by-name parameters,
automatic implementations of interfaces, effect types, configuration binding,
plugins and the testkit. Cycle proxies will not be ported.

## Known limits

- Provisioning is sequential.
- The conformance corpus covers definitions, set elements and modifications in acyclic modules of
  up to 10 keys and 4 axes. It does not cover subcontexts or references between keys, and in 3,574
  of its 56,459 cases the upstream planner refuses the module for a reason this port does not
  share, so agreement cannot be shown there.
- Verification can need a number of partial activations that is exponential in the number of axes
  on adversarial modules; the budget makes that visible and does not solve it.
- The role launcher is checked by transcribed upstream tests and by tests of its own, not by a
  recording of the Scala launcher, which needs an effect type, configuration and its logger to run.
- The recorded command lines are built from 24 ASCII tokens. The parser handles other arguments by
  the same rules, but no recording shows that upstream agrees on them.
- The timings in this file are single runs on one shared machine.
