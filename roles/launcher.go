package roles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
)

// App describes a role application to the launcher.
type App struct {
	// Name and Version are shown in the log at startup and in the help.
	Name, Version string
	// Module holds the components and the roles of the application.
	Module distage.Module
	// DefaultActivation gives the choices on the axes that the command line leaves open. A choice
	// given with -u replaces the default on its axis.
	DefaultActivation distage.Activation
	// RequiredRoles are launched in every run, after the roles of the command line. A role that
	// the command line names as well is launched once, with the arguments from there.
	RequiredRoles []cli.RoleArgs
	// Options declares further options of the application itself: they precede the first role on
	// the command line, and components read them from the parsed command line, [cli.RoleAppArgs].
	Options *cli.ParserDef
}

// The options of the launcher.
var (
	launcherOptions = cli.NewParserDef()
	optLogLevel     = launcherOptions.Arg("log-level-root", "ll", "root log level", "{trace|debug|info|warn|error|critical}")
	optLogFormat    = launcherOptions.Arg("log-format", "lf", "log format", "{text|json}")
	optUse          = launcherOptions.Arg("use", "u", "activate a choice on functionality axis", "<axis>:<choice>")
)

const tryHelp = "Try ':help' to get application specific help"

// options returns the options of the launcher followed by those of the application.
func (a App) options() *cli.ParserDef {
	merged := cli.NewParserDef()
	for _, def := range []*cli.ParserDef{launcherOptions, a.Options} {
		for _, o := range def.Enumerate() {
			if o.TakesValue {
				merged.Arg(o.Long, o.Short, o.Doc, o.ValueDoc)
			} else {
				merged.Flag(o.Long, o.Short, o.Doc)
			}
		}
	}
	return merged
}

func (a App) name() string {
	if a.Name == "" {
		return "launcher"
	}
	return a.Name
}

// schema describes the command line of the application for the help.
func (a App) schema(options *cli.ParserDef, available []RoleBinding, axes []distage.Axis[string]) cli.ParserSchema {
	title := "role application launcher"
	if a.Name != "" {
		title = strings.TrimSpace(a.Name + " " + a.Version)
	}
	doc := fmt.Sprintf("%s\n\nGeneral commandline format:\n\n  * %s [launcher options] [:role-name [role options] -- <role-args>]", title, a.name())
	notes := fmt.Sprintf("Notes:\n\n  * Example:\n\n    %s :help :my-role -- my-role-arg :role2", a.name())
	if len(axes) > 0 {
		notes += "\n\nAvailable functionality choices:\n"
		for _, axis := range axes {
			notes += fmt.Sprintf("\n  - %s: %s", axis.Name(), strings.Join(axis.Choices(), ", "))
		}
	}
	schema := cli.ParserSchema{GlobalArgsSchema: cli.GlobalArgsSchema{Parser: options, Doc: doc, Notes: notes}}
	for _, r := range available {
		schema.Descriptors = append(schema.Descriptors, r.Descriptor.schema())
	}
	return schema
}

// ShutdownInitiator ends the application from the inside. The launcher makes it available as a
// component.
type ShutdownInitiator interface {
	// Initiate asks the application to stop: the launcher stops waiting, stops the services and
	// releases everything, as it does on a signal. With a cause that is not nil the launcher
	// returns it as the reason of the failure. Only the first call counts; it does not wait.
	Initiate(cause error)
}

type shutdown struct {
	once  sync.Once
	done  chan struct{}
	cause error
}

func newShutdown() *shutdown { return &shutdown{done: make(chan struct{})} }

func (s *shutdown) Initiate(cause error) {
	s.once.Do(func() {
		s.cause = cause
		close(s.done)
	})
}

// reason returns the cause of a shutdown that was initiated, else nil.
func (s *shutdown) reason() error {
	select {
	case <-s.done:
		return s.cause
	default:
		return nil
	}
}

type runConfig struct {
	stdout, stderr io.Writer
	immediate      bool
}

// RunOption changes how [App.Run] runs.
type RunOption func(*runConfig)

// WithOutput sets where the roles print (by default the standard output) and where the launcher
// logs (by default the standard error).
func WithOutput(stdout, stderr io.Writer) RunOption {
	return func(c *runConfig) { c.stdout, c.stderr = stdout, stderr }
}

// ExitImmediately makes the launcher stop the services as soon as all of them have started,
// without waiting for a request to stop. It is for tests of the startup and the shutdown.
func ExitImmediately() RunOption { return func(c *runConfig) { c.immediate = true } }

// launch is what is decided before anything is constructed.
type launch struct {
	args       cli.RoleAppArgs // with the required roles
	logger     *slog.Logger
	info       Info
	activation distage.Activation
	module     distage.Module
	roots      []distage.Key
	shutdown   *shutdown
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func loggerFor(global cli.EntrypointArgs, w io.Writer) (*slog.Logger, error) {
	level, json := slog.LevelInfo, false
	var err error
	if v, ok := global.FindValue(optLogLevel); ok {
		if level, err = parseLevel(v.Value); err != nil {
			return nil, err
		}
	}
	if v, ok := global.FindValue(optLogFormat); ok {
		if json, err = parseFormat(v.Value); err != nil {
			return nil, err
		}
	}
	return newLogger(w, level, json), nil
}

// withRequired adds the required roles that the command line does not name.
func withRequired(roles, required []cli.RoleArgs) []cli.RoleArgs {
	named := map[string]bool{}
	for _, r := range roles {
		named[r.Role] = true
	}
	out := append([]cli.RoleArgs(nil), roles...)
	for _, r := range required {
		if !named[r.Role] {
			named[r.Role] = true
			out = append(out, r)
		}
	}
	return out
}

// parts are the values that the launcher puts into the module of the application.
type parts struct {
	args     cli.RoleAppArgs
	info     Info
	axes     []distage.Axis[string]
	logger   *slog.Logger
	output   Output
	shutdown ShutdownInitiator
	schema   cli.ParserSchema
}

// module returns the module that is planned: what the launcher provides, overridden by the
// application.
func (a App) module(p parts, variants []variant) distage.Module {
	// The sets of all roles of the application, for ":all-tasks" and ":all-roles", in the order of
	// their declaration. An element exists under the condition of the binding it stands for.
	tasks, services := distage.Many[taskEntry](), distage.Many[serviceEntry]()
	for _, v := range variants {
		role, _ := p.info.find(v.role)
		if role.Bundled {
			continue
		}
		id := v.role
		switch role.Kind {
		case TaskRole:
			entry := distage.Map(distage.IdentityKey[Task](role.Key), func(t Task) taskEntry { return taskEntry{id: id, task: t} })
			tasks = tasks.Add(entry).Tagged(v.binding.Tags...)
		case ServiceRole:
			entry := distage.Map(distage.IdentityKey[Service](role.Key), func(s Service) serviceEntry { return serviceEntry{id: id, service: s} })
			services = services.Add(entry).Tagged(v.binding.Tags...)
		}
	}
	launcher := distage.ModuleOf(
		distage.Make[cli.RoleAppArgs]().FromValue(p.args),
		distage.Make[Info]().FromValue(p.info),
		distage.Make[ActivationInfo]().FromValue(ActivationInfo{Axes: p.axes}),
		distage.Make[AppInfo]().FromValue(AppInfo{Name: a.Name, Version: a.Version}),
		distage.Make[ShutdownInitiator]().FromValue(p.shutdown),
		distage.Make[*slog.Logger]().FromValue(p.logger),
		distage.Make[Output]().FromValue(p.output),
		distage.Make[cli.ParserSchema]().FromValue(p.schema),
		tasks,
		services,
	)
	return launcher.OverriddenBy(a.Module)
}

func roleList(roles []RoleBinding) string {
	lines := Info{Available: roles}.String()
	if lines == "" {
		return "the application declares no roles"
	}
	return "Available roles:\n" + lines
}

// prepare decides what a launch does, without constructing anything.
func (a App) prepare(args []string, cfg runConfig) (*launch, error) {
	parsed, err := cli.Parse(args)
	if err != nil {
		return nil, fmt.Errorf("%w\n\n%s", err, cli.Example)
	}
	options := a.options()
	if err := options.Err(); err != nil {
		return nil, fmt.Errorf("the options of the application are declared wrongly: %w", err)
	}
	if err := options.Check(parsed.GlobalParameters, false); err != nil {
		return nil, fmt.Errorf("the arguments before the first role: %w\n\n%s", err, tryHelp)
	}
	logger, err := loggerFor(parsed.GlobalParameters, cfg.stderr)
	if err != nil {
		return nil, err
	}

	available, variants, err := discover(a.Module)
	if err != nil {
		return nil, err
	}
	parsed.Roles = withRequired(parsed.Roles, a.RequiredRoles)
	info := Info{Available: available}
	var unknown []string
	for _, r := range parsed.Roles {
		if role, ok := info.find(r.Role); ok {
			info.Required = append(info.Required, role)
		} else {
			unknown = append(unknown, r.Role)
		}
	}
	switch {
	case len(unknown) > 0:
		return nil, fmt.Errorf("unknown roles: %s\n\n%s", strings.Join(unknown, ", "), roleList(available))
	case len(info.Required) == 0:
		return nil, fmt.Errorf("no roles selected to launch, please select roles with the syntax `:roleName` on the command line\n\n%s", roleList(available))
	}
	var roots []distage.Key
	for i, role := range info.Required {
		if err := role.Descriptor.Options.Check(parsed.Roles[i].RoleParameters, role.Descriptor.FreeArgs); err != nil {
			return nil, fmt.Errorf("the arguments of the role :%s: %w\n\n%s", role.Descriptor.ID, err, tryHelp)
		}
		roots = append(roots, role.Key)
	}

	axes := a.Module.Axes()
	choices, err := parseChoices(parsed.GlobalParameters.FindValues(optUse), axes)
	if err != nil {
		return nil, err
	}
	activation := a.DefaultActivation.With(choices...)

	sd := newShutdown()
	module := a.module(parts{
		args:     parsed,
		info:     info,
		axes:     axes,
		logger:   logger,
		output:   Output{Writer: cfg.stdout, Colors: isTerminal(cfg.stdout)},
		shutdown: sd,
		schema:   a.schema(options, available, axes),
	}, variants)
	return &launch{args: parsed, logger: logger, info: info, activation: activation, module: module, roots: roots, shutdown: sd}, nil
}

// guard turns a panic of a role into an error, so that what was started is still stopped.
func guard(err *error) {
	if r := recover(); r != nil {
		*err = &distage.PanicError{Value: r, Stack: debug.Stack()}
	}
}

func startTask(ctx context.Context, t Task, args cli.EntrypointArgs) (err error) {
	defer guard(&err)
	return t.Start(ctx, args)
}

func startService(ctx context.Context, s Service, args cli.EntrypointArgs) (stop distage.Release, err error) {
	defer guard(&err)
	return s.Start(ctx, args)
}

func stopService(ctx context.Context, stop distage.Release) (err error) {
	defer guard(&err)
	return stop(ctx)
}

// Run launches the roles that the command line names. args is the command line without the
// program name.
//
// The roles and everything they need are planned as a whole and constructed. Then the tasks run,
// one after another, in the order of the command line, and after them the services are started in
// that order. If there are services, Run waits until the context ends or a component asks for the
// end through the [ShutdownInitiator]; then it stops the services in the reverse order and
// releases what was acquired, in the reverse order too.
//
// Run returns nil when all that went well and the application was asked to stop while it was
// waiting. It returns an error for a command line it does not accept, for a plan that cannot be
// made, and when a constructor, a task, the start or the stop of a service, or a release fails;
// what was started before the failure is stopped and released first. A context that ends before
// the tasks are done is such a failure as well.
func (a App) Run(ctx context.Context, args []string, options ...RunOption) (err error) {
	cfg := runConfig{stdout: os.Stdout, stderr: os.Stderr}
	for _, o := range options {
		o(&cfg)
	}
	l, err := a.prepare(args, cfg)
	if err != nil {
		return err
	}
	log := l.logger
	log.Info("Application is about to start", "name", a.Name, "version", a.Version)
	ids := func(roles []RoleBinding) []string {
		out := make([]string, len(roles))
		for i, r := range roles {
			out[i] = r.Descriptor.ID
		}
		return out
	}
	log.Info("Roles", "launching", ids(l.info.Required), "available", ids(l.info.Available))
	if unset := unsetAxes(l.module.Axes(), l.activation); len(unset) > 0 {
		log.Warn("Some axes have no choice, neither on the command line nor by default", "axes", formatAxes(unset))
	}

	injector := distage.NewInjector()
	plan, err := injector.Plan(l.module, l.activation, l.roots...)
	if err != nil {
		return err
	}
	log.Info("Planning finished", "activation", l.activation.String(), "steps", len(plan.Steps()))
	log.Debug("Plan", "plan", plan.String())

	locator, err := injector.Produce(ctx, plan)
	if err != nil {
		return err
	}
	// what follows a request to stop must not be cut short by it
	cleanup := context.WithoutCancel(ctx)
	defer func() {
		err = errors.Join(err, locator.Close(cleanup))
		log.Info("Application finished")
	}()

	type entrypoint struct {
		role RoleBinding
		args cli.EntrypointArgs
		inst any
	}
	var tasks, services []entrypoint
	for i, role := range l.info.Required {
		inst, ok := locator.Lookup(role.Key)
		if !ok {
			return fmt.Errorf("the role :%s was planned but is not in the locator", role.Descriptor.ID)
		}
		e := entrypoint{role: role, args: l.args.Roles[i].RoleParameters, inst: inst}
		if role.Kind == TaskRole {
			tasks = append(tasks, e)
		} else {
			services = append(services, e)
		}
	}

	log.Info("Going to run tasks", "tasks", len(tasks))
	for _, e := range tasks {
		id := e.role.Descriptor.ID
		if ctx.Err() != nil {
			return fmt.Errorf("interrupted before the task :%s: %w", id, context.Cause(ctx))
		}
		log.Info("Task is about to start", "task", id)
		if err := startTask(ctx, e.inst.(Task), e.args); err != nil {
			return fmt.Errorf("the task :%s failed: %w", id, err)
		}
		log.Info("Task finished", "task", id)
	}
	if len(services) == 0 {
		log.Info("No services to run, exiting...")
		return l.shutdown.reason()
	}

	log.Info("Going to run services", "services", len(services))
	type running struct {
		id   string
		stop distage.Release
	}
	var started []running
	var failure error
	for _, e := range services {
		id := e.role.Descriptor.ID
		if ctx.Err() != nil {
			break // asked to stop while starting: stop what runs
		}
		log.Info("Role is about to initialize", "role", id)
		stop, serr := startService(ctx, e.inst.(Service), e.args)
		if serr != nil {
			failure = fmt.Errorf("the service :%s failed to start: %w", id, serr)
			break
		}
		started = append(started, running{id: id, stop: stop})
		log.Info("Role initialized", "role", id)
	}
	if failure == nil && !cfg.immediate {
		log.Info("Waiting for termination...")
		select {
		case <-ctx.Done():
			log.Warn("Termination requested")
		case <-l.shutdown.done:
			log.Info("Shutdown initiated by the application")
		}
	}
	log.Info("Going to shut down...")
	errs := []error{failure, l.shutdown.reason()}
	for i := len(started) - 1; i >= 0; i-- {
		if started[i].stop == nil {
			continue
		}
		if serr := stopService(cleanup, started[i].stop); serr != nil {
			errs = append(errs, fmt.Errorf("the service :%s failed to stop: %w", started[i].id, serr))
			log.Error("Role failed to stop", "role", started[i].id, "error", serr.Error())
			continue
		}
		log.Info("Role stopped", "role", started[i].id)
	}
	return errors.Join(errs...)
}

// Main is the main function of a role application: it launches the roles named on the command
// line of the process and ends the process when they are done.
//
//	func main() { roles.Main(roles.App{Name: "shop", Module: App}) }
//
// SIGINT and SIGTERM ask the application to stop, see [App.Run]; a second signal ends the process
// at once. The process exits with status 0, or with status 1 after printing the error.
func Main(app App) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop() // from now on a signal has its default effect
	}()
	err := app.Run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
