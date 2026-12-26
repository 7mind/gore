# Roles and the launcher

Package `roles` runs an application that has several entrypoints and lets every launch choose which
of them to run. Package `cli` parses the command line that makes the choice. Together they are the
counterpart of the role launcher of distage-framework (`RoleAppMain`); the differences are listed
at the end.

This file says what a launch does. The reasons behind the design are in
[design-decisions.md](design-decisions.md).

## Roles

A role is a component that is started from the command line. There are two kinds.

```go
// A Task does its work and ends: a migration, a report.
type Task interface {
	Start(ctx context.Context, args cli.EntrypointArgs) error
}

// A Service keeps running until the application is stopped: a server, a consumer.
type Service interface {
	Start(ctx context.Context, args cli.EntrypointArgs) (stop distage.Release, err error)
}
```

`Service.Start` returns once the service runs; what takes long belongs in a goroutine. The function
it returns stops the service and may be nil.

For a worker that should run for the lifetime of the graph, bind `distage.Fork` with
`FromResource`. It starts during provisioning, **before** tasks or services start. A worker
exiting does not stop the launcher; use `ShutdownInitiator` if it should. For work that must
wait for tasks to finish or signal readiness, keep startup in `Service.Start`.

A role is declared in a module, next to the components it uses, with a descriptor that names it:

```go
roles.MakeService[*API](roles.Descriptor{ID: "api", Doc: "serve the API", Options: apiOptions}).From(NewAPI)
roles.MakeTask[*Migrate](roles.Descriptor{ID: "migrate", FreeArgs: true}).From(NewMigrate)
```

`MakeTask` and `MakeService` return an ordinary binding of the component, so `Named`, `Tagged`,
`From`, `FromResource` and the rest apply. The compiler checks that the type is a task or a
service. The launcher finds the roles of an application by reading its module; nothing is
registered elsewhere.

- A role is identified by its name. Two components under one name are a mistake that every launch
  reports.
- A role may be bound under several conditions, like any component. It is then one role, and the
  activation decides which binding makes it.
- A binding that overrides the binding of a role with `OverriddenBy` replaces it as a whole. If the
  new binding is not declared with `MakeTask` or `MakeService`, the component is no longer a role.

## The command line

```text
program [options of the application] :role [options of the role] [-- free arguments] :role ...
```

| Token | Meaning |
| --- | --- |
| `:name` | starts the section of the role `name`; before the first one come the options of the application |
| `--name=value`, `-name value` | an option with a value |
| `--name`, `-name` | a flag |
| `--` | what follows, up to the next `:name`, are free arguments |
| anything else | a free argument, or the value of the option before it |

The grammar and the parser are those of upstream: 34,425 command lines are parsed as the released
Scala parser parses them. Two consequences of the grammar deserve to be known: `:name` starts a role
even after `--`, and a flag that is followed by a plain word takes the word as its value, so a flag
before free arguments needs `--` after it.

The launcher has three options:

| Option | Meaning |
| --- | --- |
| `-u axis:choice`, `--use=axis:choice` | selects a choice on an axis of the application; repeatable |
| `-ll level`, `--log-level-root=level` | the level of the log: `trace`, `debug`, `info` (the default), `warn`, `error`, `critical` |
| `-lf format`, `--log-format=format` | the format of the log: `text` (the default) or `json` |

An application adds options of its own with `App.Options`, and a role declares its options and
whether it takes free arguments in its descriptor. Options are declared with a `cli.ParserDef`, and
the definition that declares an option also reads it:

```go
var (
	apiOptions = cli.NewParserDef()
	listen     = apiOptions.Arg("listen", "l", "the address to listen on", "<host:port>")
)

func (a *API) Start(ctx context.Context, args cli.EntrypointArgs) (distage.Release, error) {
	address, given := args.FindValue(listen)
	...
}
```

A command line is refused, before anything is constructed, when

- it names a role twice, or a role that the application does not have;
- it names no role, and the application requires none;
- it has an option that nobody declared, a value for a flag, an option without its value, or free
  arguments for a role that takes none;
- a choice of `-u` is malformed, names an unknown axis or an unknown choice, or contradicts another
  choice on the same axis;
- the level or the format of the log is unknown.

The message names the role concerned and lists the roles or the choices there are.

## What a launch does

`App.Run(ctx, args)` does the following, in this order.

1. It parses the command line and checks it as described above. The roles that
   `App.RequiredRoles` lists are added after those of the command line; a role that the command
   line names too is launched once, with the arguments from there.
2. It builds the activation: `App.DefaultActivation`, with every choice of `-u` replacing the
   default on its axis.
3. It plans the roles of the launch as the roots of one plan, under that activation. What several
   roles need exists once; what none of them needs is not planned and not constructed. A plan that
   cannot be made ends the launch with the planning error, which lists every defect.
4. It constructs the components of the plan, the roles among them.
5. It runs the tasks, one after another, in the order of the command line.
6. It starts the services, in the order of the command line. A launch without services ends here.
7. It waits until the context ends or a component asks for the end through the
   `ShutdownInitiator`.
8. It stops the services in the reverse order of their start.
9. It releases what was acquired, in the reverse order of acquisition.

Tasks come before services whatever the order on the command line: `:api :migrate` migrates first.

What happens when something fails:

| Failure | What the launcher does | `Run` returns |
| --- | --- | --- |
| A constructor fails or panics (step 4) | releases what was acquired | the error, with the key and the binding |
| A task fails or panics (step 5) | runs no further task, starts no service, releases | `the task :name failed: ...` |
| The context ends between two tasks | the same | `interrupted before the task :name: ...` |
| A service fails to start or panics (step 6) | starts no further service, stops those that run, releases | `the service :name failed to start: ...` |
| The context ends while services start | starts no further service, stops those that run, releases | nil |
| A service fails to stop or panics (step 8) | stops the others all the same, releases | `the service :name failed to stop: ...`, for every such service |
| A release fails (step 9) | runs the other releases all the same | the errors of the releases |
| `Initiate(cause)` with a cause | steps 8 and 9 | the cause |

Several failures of one launch are joined into one error. Services are stopped and components
released with a context that has not ended, whatever happened to the context of the launch.

`roles.Main(app)` is `Run` for a program: the command line is that of the process, SIGINT and
SIGTERM end the context, and a second signal ends the process at once. The process exits with
status 0, or with status 1 after printing the error to the standard error.

## What the launcher provides

The launcher adds these components to the module of the application. A binding of the application
for the same key replaces the launcher's.

| Key | Content |
| --- | --- |
| `cli.RoleAppArgs` | the parsed command line, with the options of the application in `GlobalParameters` |
| `roles.Info` | the roles of the application and those of this launch |
| `roles.ActivationInfo` | the axes of the application with their choices |
| `roles.AppInfo` | the name and the version of the application |
| `roles.ShutdownInitiator` | ends the application from the inside |
| `*slog.Logger` | the logger that `-ll` and `-lf` configure, which the launcher itself logs with |
| `roles.Output` | where roles print what they are asked for; the standard output in a program |
| `cli.ParserSchema` | the description of the command line that `:help` prints |

The log goes to the standard error and the output of roles to the standard output, so the output
of a task can be piped. An application that binds a `*slog.Logger` of its own gets that one in its
components; the launcher keeps logging with its own.

## Bundled roles

The module `roles.Bundled` holds three roles for an application to include.

| Role | What it does |
| --- | --- |
| `:help` | prints the options of the launcher and of the application, every role with its options, and the axes with their choices |
| `:all-tasks` | runs every task of the application, in the order of their declaration |
| `:all-roles` | starts every service of the application, in the order of their declaration, and stops them in reverse |

`:all-tasks` and `:all-roles` hand their own arguments to every role they run, without comparing
them with what the role declares. As they declare no options themselves, only free arguments can be
handed on. A role that the command line names as well runs twice. The bundled roles are not among
the roles that `:all-tasks` and `:all-roles` run.

## Checking the wiring

`App.Check` verifies in a test that the roles can be assembled under every activation. It
constructs nothing and starts nothing.

```go
func TestWiring(t *testing.T) {
	report := Launcher.Check(roles.CheckConfig{
		Roles:              "* -experimental",            // all roles but one
		ExcludeActivations: "repo:dummy world:real",      // a combination that is not supported
	})
	if err := report.Err(); err != nil {
		t.Fatal(err)
	}
}
```

| Field | Syntax |
| --- | --- |
| `Roles` | `*` or empty: all roles. `role1 role2`: these. `* -role1 -role2`: all but these. |
| `ExcludeActivations` | combinations separated by `\|`; the choices of one combination separated by spaces. A combination of several choices forbids them together, not each of them. |
| `Options` | further options of `Injector.Verify`, such as `distage.AllowUnused()` or `distage.Provided(...)` |

The selected roles are the roots of one verification, with the meaning and the report of
`Injector.Verify`: every distinct failure with a counterexample, and the bindings that no permitted
activation selects. A selection or an exclusion that cannot be understood makes the report invalid,
which is a failure too. The default activation and the required roles play no part: every
activation is checked.

The syntax of the two fields is that of upstream's `PlanCheckConfig`.

## Testing a role application

`App.Run` takes the command line as a slice and the context as an argument, so a test launches the
application as a user does:

```go
var out, log bytes.Buffer
err := Launcher.Run(ctx, []string{"-u", "repo:dummy", ":seed", "alice:100"},
	roles.WithOutput(&out, &log), // what roles print, and the log of the launcher
	roles.ExitImmediately(),      // stop the services as soon as they have started
)
```

Without `ExitImmediately` a launch with services returns when the context ends. An `App` is a
value: a test may copy it and change its module, for example with `OverriddenBy`.

## Differences from upstream

| | Upstream | Here | Why |
| --- | --- | --- | --- |
| Where roles come from | plugins found by scanning the classpath | the module that the application composes | Go has no classpath to scan, and an explicit module is what the rest of the library works with |
| Declaring a role | `makeRole[T]` | `MakeTask[T]` and `MakeService[T]` | Go cannot say "a task or a service" in one constraint that the compiler checks |
| A service | a resource in the effect type of the application | `Start` returns a stop function | there are no effect types; a stop function is what a resource is in this library |
| Configuration | `-c`, a configuration per role, `:configwriter` | none; an application declares options of its own | configuration binding is not ported; it needs a decision on the format first |
| Undeclared options, unaccepted free arguments | ignored (listed as to do in `ParserSchema.scala`) | errors | a mistyped option should not pass silently |
| Unknown log level or format | falls back to the default | error | the same reason |
| Unknown axis or choice of `-u` | error, unless a system property says to ignore it | error | no switch was asked for |
| Logging | logstage | `log/slog`, levels `trace` and `critical` mapped below debug and above error | the standard library has a structured logger |
| Standard axes | `Mode`, `Repo`, `World`, `Scene`, with production defaults | none; `App.DefaultActivation` | the axes of an application are its own |
| Ending from the inside | an initiator without arguments | `Initiate(cause)`, and a cause makes the launch fail | a component that gives up needs a way to say why |
| Customising the launcher | overriding the bindings it is built from | the fields of `App` and the options of `Run` | the launcher is small enough to be a value |
| The wiring check | `PlanCheck`, with the semantics of the upstream verifier | `App.Check`, with the exact verification of this library | see [activation-semantics.md](activation-semantics.md) |

The same as upstream: the grammar of the command line and its parse results, the layout of the help
text, the three options of the launcher, the bundled roles and their names, tasks before services,
each in the order of the command line, the reverse order of stopping, and the exit status 1 after
a failure.

## Limits

- The launcher could not be compared with the Scala implementation by recording, as the parser
  was: upstream needs an effect type, configuration and its logger to run. The tests of upstream's
  `RoleAppTest` that are in scope are transcribed instead.
- There are no configuration files.
- An option cannot be declared as required or as repeatable: a role reads the first value with
  `FindValue` or all of them with `FindValues`.
- `:all-tasks` and `:all-roles` do not check the arguments they hand on.
