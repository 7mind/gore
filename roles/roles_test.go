package roles_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
	"github.com/7mind/gore/roles"
)

// ---- fixtures ----

// journal records what the roles and the resources of a test do, in order.
type journal struct {
	mu     sync.Mutex
	events []string
}

func (j *journal) add(format string, a ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = append(j.events, fmt.Sprintf(format, a...))
}

func (j *journal) list() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.events...)
}

func (j *journal) String() string { return strings.Join(j.list(), " | ") }

// buffer is a bytes.Buffer that several goroutines may write to.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// describe renders arguments compactly: free arguments, then values, then flags.
func describe(args cli.EntrypointArgs) string {
	parts := append([]string(nil), args.FreeArgs...)
	for _, v := range args.Values {
		parts = append(parts, v.Name+"="+v.Value)
	}
	for _, f := range args.Flags {
		parts = append(parts, "-"+f.Name)
	}
	return strings.Join(parts, ",")
}

var (
	roleOptions = cli.NewParserDef()
	optPort     = roleOptions.Arg("port", "p", "the port", "<n>")
	optForce    = roleOptions.Flag("force", "f", "do it anyway")
)

func descriptor(id string) roles.Descriptor {
	return roles.Descriptor{ID: id, Doc: "the role " + id, Options: roleOptions, FreeArgs: true}
}

type task struct {
	id  string
	j   *journal
	run func(ctx context.Context, args cli.EntrypointArgs) error
}

func (t *task) Start(ctx context.Context, args cli.EntrypointArgs) error {
	t.j.add("task %s(%s)", t.id, describe(args))
	if t.run != nil {
		return t.run(ctx, args)
	}
	return nil
}

type service struct {
	id    string
	j     *journal
	start func(ctx context.Context) error
	stop  func(ctx context.Context) error
}

func (s *service) Start(ctx context.Context, args cli.EntrypointArgs) (distage.Release, error) {
	s.j.add("start %s(%s)", s.id, describe(args))
	if s.start != nil {
		if err := s.start(ctx); err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) error {
		s.j.add("stop %s", s.id)
		if s.stop != nil {
			return s.stop(ctx)
		}
		return nil
	}, nil
}

// taskRole declares a task under the key *task@id that depends on the given keys.
func taskRole(j *journal, id string, deps ...distage.Key) distage.BoundDSL[*task] {
	return roles.MakeTask[*task](descriptor(id)).Named(id).
		From(distage.Fn0(func() *task { return &task{id: id, j: j} }).AddDependency(deps...))
}

func serviceRole(j *journal, id string, deps ...distage.Key) distage.BoundDSL[*service] {
	return roles.MakeService[*service](descriptor(id)).Named(id).
		From(distage.Fn0(func() *service { return &service{id: id, j: j} }).AddDependency(deps...))
}

func str(name string) distage.Key { return distage.NamedKey[string](name) }

// resource declares a component that records when it is acquired and released.
func resource(j *journal, name string, deps ...distage.Key) distage.BoundDSL[string] {
	open := distage.Resource[string](func() (string, func(), error) {
		j.add("open %s", name)
		return name, func() { j.add("close %s", name) }, nil
	})
	return distage.Make[string]().Named(name).FromResource(open.AddDependency(deps...))
}

type result struct {
	stdout, stderr string
	err            error
}

// run launches the application and stops it as soon as its services have started.
func run(app roles.App, args ...string) result {
	var out, log buffer
	err := app.Run(context.Background(), args, roles.WithOutput(&out, &log), roles.ExitImmediately())
	return result{out.String(), log.String(), err}
}

func mustRun(t *testing.T, app roles.App, args ...string) result {
	t.Helper()
	r := run(app, args...)
	if r.err != nil {
		t.Fatalf("Run(%q): %v\nlog:\n%s", args, r.err, r.stderr)
	}
	return r
}

// wantErr runs the application and expects a failure whose message has all the given parts.
func wantErr(t *testing.T, app roles.App, args []string, parts ...string) result {
	t.Helper()
	r := run(app, args...)
	if r.err == nil {
		t.Fatalf("Run(%q) succeeded; log:\n%s", args, r.stderr)
	}
	for _, p := range parts {
		if !strings.Contains(r.err.Error(), p) {
			t.Fatalf("Run(%q): the error lacks %q:\n%v", args, p, r.err)
		}
	}
	return r
}

func wantEvents(t *testing.T, j *journal, want ...string) {
	t.Helper()
	if got := j.list(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events:\n got %q\nwant %q", got, want)
	}
}

var (
	repoAxis  = distage.DefineAxis("repo", "prod", "dummy")
	worldAxis = distage.DefineAxis("world", "real", "mock")
)

// ---- launching ----

// Upstream "be able to start roles": the roles of the command line are started, with what they
// need, and everything is released in the reverse order.
func TestStartRoles(t *testing.T) {
	j := &journal{}
	app := roles.App{Name: "test", Module: distage.ModuleOf(
		resource(j, "db"),
		resource(j, "cache", str("db")),
		resource(j, "unused"),
		taskRole(j, "migrate", str("db")),
		serviceRole(j, "api", str("cache")),
		serviceRole(j, "other", str("unused")),
	)}
	mustRun(t, app, ":api", ":migrate")
	// the task runs first although the service is named first; what no selected role needs is not made
	wantEvents(t, j, "open db", "open cache", "task migrate()", "start api()", "stop api", "close cache", "close db")
}

func TestOrderAndArguments(t *testing.T) {
	j := &journal{}
	app := roles.App{Module: distage.ModuleOf(
		taskRole(j, "t1"), taskRole(j, "t2"), serviceRole(j, "s1"), serviceRole(j, "s2"), serviceRole(j, "s3"),
	)}
	mustRun(t, app, ":s2", "--port=1", "x", ":t2", "-f", ":s1", ":t1", "-p", "2", "--", "-free", ":s3")
	wantEvents(t, j,
		"task t2(-f)", "task t1(-free,p=2)", // tasks, in the order of the command line
		"start s2(x,port=1)", "start s1()", "start s3()", // then services, in that order
		"stop s3", "stop s1", "stop s2", // stopped in reverse
	)
}

// A role keeps the name under which the options were given: both names of an option match.
func TestRoleReadsItsOptions(t *testing.T) {
	var port string
	var force bool
	read := &task{id: "read", j: &journal{}, run: func(_ context.Context, args cli.EntrypointArgs) error {
		v, _ := args.FindValue(optPort)
		port, force = v.Value, args.HasFlag(optForce)
		return nil
	}}
	app := roles.App{Module: distage.ModuleOf(roles.MakeTask[*task](descriptor("read")).FromValue(read))}
	mustRun(t, app, ":read", "-p", "8080", "--force")
	if port != "8080" || !force {
		t.Fatalf("port %q, force %v", port, force)
	}
}

func TestRequiredRoles(t *testing.T) {
	j := &journal{}
	app := roles.App{
		Module:        distage.ModuleOf(taskRole(j, "always"), taskRole(j, "extra"), serviceRole(j, "svc")),
		RequiredRoles: []cli.RoleArgs{{Role: "always", RoleParameters: cli.EntrypointArgs{FreeArgs: []string{"default"}}}, {Role: "always"}},
	}
	mustRun(t, app, ":extra")
	wantEvents(t, j, "task extra()", "task always(default)") // after the roles of the command line, once

	// named on the command line, the role takes its arguments from there
	j = &journal{}
	app.Module = distage.ModuleOf(taskRole(j, "always"), taskRole(j, "extra"))
	mustRun(t, app, ":always", "mine", ":extra")
	wantEvents(t, j, "task always(mine)", "task extra()")

	// the required roles alone are enough to launch
	j = &journal{}
	app.Module = distage.ModuleOf(taskRole(j, "always"))
	mustRun(t, app)
	wantEvents(t, j, "task always(default)")
}

func TestRejectedCommandLines(t *testing.T) {
	j := &journal{}
	app := roles.App{Module: distage.ModuleOf(
		taskRole(j, "known"), serviceRole(j, "svc"),
		roles.MakeTask[*task](roles.Descriptor{ID: "strict"}).Named("strict").FromValue(&task{id: "strict", j: j}),
		distage.Make[int]().Tagged(repoAxis.Is("prod")).FromValue(1),
	)}
	for _, c := range []struct {
		args  []string
		parts []string
	}{
		{[]string{":nope", ":known", ":neither"}, []string{"unknown roles: nope, neither", "Available roles:\n[ ] known, task *roles_test.task@known, defined at roles/roles_test.go:", "[ ] svc, service *roles_test.service@svc"}},
		{nil, []string{"no roles selected to launch", "`:roleName`", "Available roles:\n[ ] known"}},
		{[]string{"-u", "repo:prod"}, []string{"no roles selected to launch"}},
		{[]string{":known", ":svc", ":known"}, []string{"duplicated roles: known", "General commandline format:", "ROLE is :role-name [OPTION...] [--] [<role-argument>...]"}},
		{[]string{"-x", ":known"}, []string{`the arguments before the first role: unknown option "x"`, "Try ':help'"}},
		{[]string{"stray", ":known"}, []string{"the arguments before the first role: unexpected arguments: stray"}},
		{[]string{"-u", ":known"}, []string{"the option -u, --use needs a value"}},
		{[]string{":known", "--nope=1"}, []string{`the arguments of the role :known: unknown option "nope"`, "Try ':help'"}},
		{[]string{":known", "-p"}, []string{"the arguments of the role :known: the option -p, --port needs a value"}},
		{[]string{":known", "-f", "x"}, []string{`the flag -f, -force takes no value, but was given "x"`}},
		{[]string{":strict", "free"}, []string{"the arguments of the role :strict: unexpected arguments: free"}},
		{[]string{":strict", "-f"}, []string{`the arguments of the role :strict: unknown option "f"`}},
		{[]string{"-ll", "loud", ":known"}, []string{`unknown log level "loud" (levels: trace, debug, info, warn, error, critical)`}},
		{[]string{"--log-format=xml", ":known"}, []string{`unknown log format "xml" (formats: text, json)`}},
	} {
		wantErr(t, app, c.args, c.parts...)
	}
	// nothing ran and nothing was constructed for any of them
	wantEvents(t, j)

	empty := roles.App{Module: distage.ModuleOf(distage.Make[int]().FromValue(1))}
	wantErr(t, empty, []string{":x"}, "unknown roles: x\n\nthe application declares no roles")
	wantErr(t, empty, nil, "no roles selected to launch", "the application declares no roles")
}

// Upstream "reject roles whose ids clash, failing early in the launcher lifecycle".
func TestRoleNameClash(t *testing.T) {
	j := &journal{}
	d := descriptor("clashing")
	app := roles.App{Module: distage.ModuleOf(
		roles.MakeTask[*task](d).Named("a").FromValue(&task{id: "a", j: j}),
		roles.MakeService[*service](d).Named("b").FromValue(&service{id: "b", j: j}),
		taskRole(j, "fine"),
	)}
	wantErr(t, app, []string{":fine"}, `role name clash: "clashing" is declared by *roles_test.task@a at roles/roles_test.go:`, "and by *roles_test.service@b at", "every role needs a name of its own")
	wantEvents(t, j)

	// one component under one name, bound differently under different conditions, is one role
	j = &journal{}
	ok := roles.App{Module: distage.ModuleOf(
		roles.MakeTask[*task](d).Tagged(repoAxis.Is("prod")).FromValue(&task{id: "prod", j: j}),
		roles.MakeTask[*task](d).Tagged(repoAxis.Is("dummy")).FromValue(&task{id: "dummy", j: j}),
	)}
	mustRun(t, ok, "-u", "repo:dummy", ":clashing")
	wantEvents(t, j, "task dummy()")
}

func TestDescriptorMistakes(t *testing.T) {
	j := &journal{}
	bad := cli.NewParserDef()
	bad.Flag("x", "", "")
	bad.Flag("x", "", "")
	for want, d := range map[string]roles.Descriptor{
		"a role needs a name: the ID of its descriptor is empty":                   {},
		`the role name ":colon" must not start with a colon or contain a space`:    {ID: ":colon"},
		`the role name "two words" must not start with a colon or contain a space`: {ID: "two words"},
		`the options of the role "opts": the option name "x" is declared twice`:    {ID: "opts", Options: bad},
	} {
		app := roles.App{Module: distage.ModuleOf(roles.MakeTask[*task](d).FromValue(&task{j: j}), taskRole(j, "fine"))}
		wantErr(t, app, []string{":fine"}, want, "declared at roles/roles_test.go:")
	}
	wantEvents(t, j)
}

// ---- activation ----

func activationApp(j *journal) roles.App {
	return roles.App{Module: distage.ModuleOf(
		distage.Make[string]().Named("repo").Tagged(repoAxis.Is("prod")).FromValue("postgres"),
		distage.Make[string]().Named("repo").Tagged(repoAxis.Is("dummy")).FromValue("memory"),
		distage.Make[string]().Named("world").Tagged(worldAxis.Is("real")).FromValue("internet"),
		distage.Make[string]().Named("world").Tagged(worldAxis.Is("mock")).FromValue("fake"),
		roles.MakeTask[*task](roles.Descriptor{ID: "show"}).From(distage.Fn2(func(repo, world string) *task {
			return &task{id: "show", j: j, run: func(context.Context, cli.EntrypointArgs) error {
				j.add("%s+%s", repo, world)
				return nil
			}}
		}).AnnotateArg(0, "repo").AnnotateArg(1, "world")),
		roles.MakeTask[*task](roles.Descriptor{ID: "plain"}).Named("plain").FromValue(&task{id: "plain", j: j}),
	)}
}

// Upstream "override config activations from command-line": a choice of the command line selects
// the binding, and replaces the default of the application.
func TestActivation(t *testing.T) {
	j := &journal{}
	app := activationApp(j)
	mustRun(t, app, "-u", "repo:dummy", "--use=world:mock", ":show")
	wantEvents(t, j, "task show()", "memory+fake")

	j = &journal{}
	app = activationApp(j)
	app.DefaultActivation = distage.Activate(repoAxis.Is("prod"), worldAxis.Is("real"))
	mustRun(t, app, ":show")
	mustRun(t, app, "-u", "world:mock", ":show")
	mustRun(t, app, "-u", "repo:dummy", "-u", "repo:dummy", ":show") // the same choice twice is one choice
	wantEvents(t, j, "task show()", "postgres+internet", "task show()", "postgres+fake", "task show()", "memory+internet")
}

func TestActivationMistakes(t *testing.T) {
	j := &journal{}
	app := activationApp(j)
	for _, c := range []struct {
		args  []string
		parts []string
	}{
		{[]string{"-u", "repo", ":show"}, []string{`invalid axis choice "repo": the syntax is axisName:axisChoice, as in repo:prod`}},
		{[]string{"-u", "repo:", ":show"}, []string{`invalid axis choice "repo:"`}},
		{[]string{"-u", ":prod", ":show"}, []string{"the option -u, --use needs a value"}}, // ":prod" starts a role
		{[]string{"-u", "mode:test", ":show"}, []string{`unknown axis "mode"; the application has repo:(prod|dummy) world:(real|mock)`}},
		{[]string{"-u", "repo:staging", ":show"}, []string{`unknown choice "staging" of the axis "repo" (choices: prod, dummy)`}},
		{[]string{"-u", "repo:prod", "-u", "world:mock", "-u", "repo:dummy", ":show"}, []string{"conflicting choices, one choice can be activated on each axis: repo: prod, dummy"}},
		// planning decides whether an open axis matters
		{[]string{"-u", "repo:prod", ":show"}, []string{"string@world"}},
	} {
		wantErr(t, app, c.args, c.parts...)
	}
	wantEvents(t, j)

	// a role that does not depend on the open axes runs, and the launcher says what is open
	r := mustRun(t, app, "-u", "repo:prod", ":plain")
	if !strings.Contains(r.stderr, `level=WARN msg="Some axes have no choice, neither on the command line nor by default" axes=world:(real|mock)`) {
		t.Fatalf("log:\n%s", r.stderr)
	}
	wantEvents(t, j, "task plain()")
	if r := mustRun(t, app, "-u", "repo:prod", "-u", "world:real", ":plain"); strings.Contains(r.stderr, "Some axes have no choice") {
		t.Fatalf("a warning about a complete activation:\n%s", r.stderr)
	}
	none := roles.App{Module: distage.ModuleOf(taskRole(j, "t"))}
	wantErr(t, none, []string{"-u", "repo:prod", ":t"}, `unknown axis "repo": the application has no axes`)
}

// ---- logging ----

func TestLogOptions(t *testing.T) {
	j := &journal{}
	app := roles.App{Name: "shop", Version: "1.2", Module: distage.ModuleOf(taskRole(j, "t"), serviceRole(j, "s"))}

	info := mustRun(t, app, ":t", ":s")
	for _, want := range []string{
		`level=INFO msg="Application is about to start" name=shop version=1.2`,
		`level=INFO msg=Roles launching="[t s]" available="[s t]"`,
		`level=INFO msg="Planning finished" activation=(empty) steps=2`,
		`level=INFO msg="Going to run tasks" tasks=1`,
		`level=INFO msg="Task is about to start" task=t`,
		`level=INFO msg="Task finished" task=t`,
		`level=INFO msg="Going to run services" services=1`,
		`level=INFO msg="Role is about to initialize" role=s`,
		`level=INFO msg="Role initialized" role=s`,
		`level=INFO msg="Going to shut down..."`,
		`level=INFO msg="Role stopped" role=s`,
		`level=INFO msg="Application finished"`,
	} {
		if !strings.Contains(info.stderr, want) {
			t.Errorf("the log lacks %q:\n%s", want, info.stderr)
		}
	}
	if strings.Contains(info.stderr, "level=DEBUG") || info.stdout != "" {
		t.Errorf("debug lines at the default level, or output on stdout:\n%s\n%s", info.stderr, info.stdout)
	}
	if r := mustRun(t, app, ":t"); !strings.Contains(r.stderr, `msg="No services to run, exiting..."`) {
		t.Errorf("log:\n%s", r.stderr)
	}

	debug := mustRun(t, app, "-ll", "DEBUG", ":t")
	if !strings.Contains(debug.stderr, `level=DEBUG msg=Plan plan="plan for *roles_test.task@t`) {
		t.Errorf("no plan at debug level:\n%s", debug.stderr)
	}
	if quiet := mustRun(t, app, "--log-level-root=error", ":t", ":s"); quiet.stderr != "" {
		t.Errorf("log at level error:\n%s", quiet.stderr)
	}
	if warn := mustRun(t, app, "-ll", "critical", ":t"); warn.stderr != "" {
		t.Errorf("log at level critical:\n%s", warn.stderr)
	}

	if text := mustRun(t, app, "-lf", "TEXT", ":t"); !strings.Contains(text.stderr, `level=INFO msg="Task finished" task=t`) {
		t.Errorf("log in the text format:\n%s", text.stderr)
	}

	structured := mustRun(t, app, "-lf", "json", "-ll", "trace", ":t")
	lines := strings.Split(strings.TrimSpace(structured.stderr), "\n")
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil || entry["msg"] == nil || entry["level"] == nil {
			t.Fatalf("not a JSON log line: %q (%v)", line, err)
		}
	}
	if len(lines) < 5 {
		t.Fatalf("log:\n%s", structured.stderr)
	}
}

// The logger of the launcher is the default *slog.Logger of the application, with the levels that
// log/slog does not name; an application that binds its own keeps its own.
func TestLoggerComponent(t *testing.T) {
	j := &journal{}
	logging := func(log *slog.Logger) *task {
		return &task{id: "log", j: j, run: func(ctx context.Context, _ cli.EntrypointArgs) error {
			log.Log(ctx, slog.LevelDebug-4, "finest")
			log.Log(ctx, slog.LevelError+4, "worst")
			log.Debug("fine")
			return nil
		}}
	}
	app := roles.App{Module: distage.ModuleOf(roles.MakeTask[*task](roles.Descriptor{ID: "log"}).From(logging))}
	r := mustRun(t, app, "-ll", "trace", ":log")
	for _, want := range []string{"level=TRACE msg=finest", "level=CRITICAL msg=worst", "level=DEBUG msg=fine"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("the log lacks %q:\n%s", want, r.stderr)
		}
	}
	if r = mustRun(t, app, "-ll", "debug", ":log"); strings.Contains(r.stderr, "finest") || !strings.Contains(r.stderr, "msg=fine") {
		t.Errorf("log at level debug:\n%s", r.stderr)
	}

	var own buffer
	app.Module = distage.ModuleOf(app.Module, distage.Make[*slog.Logger]().FromValue(slog.New(slog.NewTextHandler(&own, nil))))
	r = mustRun(t, app, "-ll", "trace", ":log")
	if !strings.Contains(own.String(), "msg=worst") || strings.Contains(r.stderr, "msg=worst") {
		t.Errorf("the application's logger was not used:\n%s\n---\n%s", own.String(), r.stderr)
	}
}

// ---- what the launcher provides ----

// Upstream "roles do have access to selected components from MainAppModule".
func TestLauncherComponents(t *testing.T) {
	j := &journal{}
	global := cli.NewParserDef()
	tenant := global.Arg("tenant", "t", "the tenant to serve", "<name>")
	type seen struct {
		args       cli.RoleAppArgs
		info       roles.Info
		activation roles.ActivationInfo
		app        roles.AppInfo
		out        roles.Output
		shutdown   roles.ShutdownInitiator
	}
	var got seen
	inspect := func(args cli.RoleAppArgs, info roles.Info, activation roles.ActivationInfo, app roles.AppInfo, out roles.Output, sd roles.ShutdownInitiator) *task {
		got = seen{args, info, activation, app, out, sd}
		return &task{id: "inspect", j: j, run: func(context.Context, cli.EntrypointArgs) error {
			fmt.Fprint(out, "printed by the role")
			return nil
		}}
	}
	app := roles.App{
		Name: "shop", Version: "7", Options: global,
		Module: distage.ModuleOf(
			roles.MakeTask[*task](descriptor("inspect")).From(inspect),
			serviceRole(j, "svc"),
			distage.Make[int]().Tagged(repoAxis.Is("prod")).FromValue(1),
		),
		RequiredRoles: []cli.RoleArgs{{Role: "svc"}},
	}
	r := mustRun(t, app, "--tenant=acme", ":inspect", "a", "-f")
	if r.stdout != "printed by the role" || got.out.Colors {
		t.Errorf("stdout = %q, colors %v", r.stdout, got.out.Colors)
	}
	if v, ok := got.args.GlobalParameters.FindValue(tenant); !ok || v.Value != "acme" {
		t.Errorf("the option of the application: %+v", got.args.GlobalParameters)
	}
	if len(got.args.Roles) != 2 || got.args.Roles[0].Role != "inspect" || !reflect.DeepEqual(got.args.Roles[0].RoleParameters.FreeArgs, []string{"a"}) || got.args.Roles[1].Role != "svc" {
		t.Errorf("the parsed command line, with the required roles: %+v", got.args.Roles)
	}
	if got.app != (roles.AppInfo{Name: "shop", Version: "7"}) || got.activation.String() != "repo:(prod|dummy)" || got.shutdown == nil {
		t.Errorf("app %+v, activation %s", got.app, got.activation)
	}
	ids := func(rs []roles.RoleBinding) (out []string) {
		for _, r := range rs {
			out = append(out, r.Descriptor.ID+":"+r.Kind.String())
		}
		return out
	}
	if a, q := ids(got.info.Available), ids(got.info.Required); !reflect.DeepEqual(a, []string{"inspect:task", "svc:service"}) || !reflect.DeepEqual(q, []string{"inspect:task", "svc:service"}) {
		t.Errorf("available %v, required %v", a, q)
	}
	if s := got.info.String(); !strings.HasPrefix(s, "[+] inspect, task *roles_test.task, defined at roles/roles_test.go:") || strings.Count(s, "\n") != 1 {
		t.Errorf("info:\n%s", s)
	}

	// an option of the application that the launcher has already is a mistake of the declaration
	clash := cli.NewParserDef()
	clash.Flag("u", "", "")
	app.Options = clash
	wantErr(t, app, []string{":inspect"}, `the options of the application are declared wrongly: the option name "u" is declared twice`)
}

// The position of a role is where it was declared, not a line of this package.
func TestOriginOfARole(t *testing.T) {
	j := &journal{}
	_, _, line, _ := runtime.Caller(0)
	m := distage.ModuleOf(
		taskRole(j, "helper"), // declared inside the helper: that is its position
		roles.MakeService[*service](descriptor("direct")).FromValue(&service{id: "direct", j: j}),
		roles.Bundled,
	)
	bs := m.Bindings()
	if o := bs[1].Origin; !strings.HasSuffix(o.File, "roles/roles_test.go") || o.Line != line+3 {
		t.Errorf("origin of a role declared here: %s (the declaration is at line %d)", o, line+3)
	}
	if o := bs[0].Origin; !strings.HasSuffix(o.File, "roles/roles_test.go") || o.Line >= line {
		t.Errorf("origin of a role declared in a helper: %s", o)
	}
	for _, b := range bs[2:] {
		if !strings.HasSuffix(b.Origin.File, "roles/bundled.go") {
			t.Errorf("origin of the bundled role %s: %s", b.Key, b.Origin)
		}
	}
}

// ---- stopping ----

type asyncRun struct {
	out, log *buffer
	done     chan error
}

// start launches the application in the background; it stops when ctx ends.
func start(ctx context.Context, app roles.App, args ...string) *asyncRun {
	r := &asyncRun{out: &buffer{}, log: &buffer{}, done: make(chan error, 1)}
	go func() { r.done <- app.Run(ctx, args, roles.WithOutput(r.out, r.log)) }()
	return r
}

func (r *asyncRun) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatalf("the application did not finish; log:\n%s", r.log.String())
		return nil
	}
}

func await(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestServicesRunUntilTheContextEnds(t *testing.T) {
	j := &journal{}
	up := make(chan struct{})
	var stopCtxErr error
	last := &service{id: "b", j: j,
		start: func(context.Context) error { close(up); return nil },
		stop:  func(ctx context.Context) error { stopCtxErr = ctx.Err(); return nil },
	}
	var releaseCtxErr error
	app := roles.App{Module: distage.ModuleOf(
		resource(j, "db"),
		distage.Make[int]().FromResource(func() (int, func(context.Context) error, error) {
			return 1, func(ctx context.Context) error { releaseCtxErr = ctx.Err(); return nil }, nil
		}),
		serviceRole(j, "a", str("db"), distage.KeyOf[int]()),
		roles.MakeService[*service](descriptor("b")).Named("b").FromValue(last),
	)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := start(ctx, app, ":a", ":b")
	await(t, "the services to start", up)
	select {
	case err := <-r.done:
		t.Fatalf("the application ended by itself: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	wantEvents(t, j, "open db", "start a()", "start b()")
	cancel()
	if err := r.wait(t); err != nil {
		t.Fatalf("a requested stop is not a failure: %v", err)
	}
	wantEvents(t, j, "open db", "start a()", "start b()", "stop b", "stop a", "close db")
	if stopCtxErr != nil || releaseCtxErr != nil {
		t.Fatalf("a service was stopped, or a resource released, with a context that had ended: %v, %v", stopCtxErr, releaseCtxErr)
	}
	for _, want := range []string{`msg="Waiting for termination..."`, `level=WARN msg="Termination requested"`} {
		if !strings.Contains(r.log.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, r.log.String())
		}
	}
}

// Upstream "Roles have access to AppShutdownInitiator": a component ends the application.
func TestShutdownInitiator(t *testing.T) {
	boom := errors.New("the listener died")
	for _, cause := range []error{nil, boom} {
		j := &journal{}
		selfStopping := func(sd roles.ShutdownInitiator) *service {
			return &service{id: "s", j: j, start: func(context.Context) error {
				go func() {
					sd.Initiate(cause)
					sd.Initiate(errors.New("only the first call counts"))
				}()
				return nil
			}}
		}
		app := roles.App{
			Module:        distage.ModuleOf(roles.MakeService[*service](descriptor("s")).From(selfStopping), resource(j, "r")),
			RequiredRoles: []cli.RoleArgs{{Role: "s"}},
		}
		r := start(context.Background(), app)
		err := r.wait(t)
		if !errors.Is(err, cause) || (cause == nil && err != nil) || (err != nil && strings.Contains(err.Error(), "only the first")) {
			t.Fatalf("cause %v: err = %v", cause, err)
		}
		wantEvents(t, j, "start s()", "stop s")
		if !strings.Contains(r.log.String(), `msg="Shutdown initiated by the application"`) {
			t.Errorf("log:\n%s", r.log.String())
		}
	}

	// asked for by a task: the services still start, and are stopped at once
	j := &journal{}
	asking := func(sd roles.ShutdownInitiator) *task {
		return &task{id: "t", j: j, run: func(context.Context, cli.EntrypointArgs) error { sd.Initiate(nil); return nil }}
	}
	app := roles.App{Module: distage.ModuleOf(roles.MakeTask[*task](descriptor("t")).From(asking), serviceRole(j, "s"))}
	if err := start(context.Background(), app, ":s", ":t").wait(t); err != nil {
		t.Fatal(err)
	}
	wantEvents(t, j, "task t()", "start s()", "stop s")

	// with a cause and no services, the cause is the result
	app = roles.App{Module: distage.ModuleOf(roles.MakeTask[*task](descriptor("t")).From(func(sd roles.ShutdownInitiator) *task {
		return &task{id: "t", j: j, run: func(context.Context, cli.EntrypointArgs) error { sd.Initiate(boom); return nil }}
	}))}
	if err := start(context.Background(), app, ":t").wait(t); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestInterruptedBeforeTheWorkIsDone(t *testing.T) {
	// the context ends while a task runs: the next task does not start, and that is a failure
	j := &journal{}
	ctx, cancel := context.WithCancel(context.Background())
	first := &task{id: "first", j: j, run: func(context.Context, cli.EntrypointArgs) error { cancel(); return nil }}
	app := roles.App{Module: distage.ModuleOf(
		resource(j, "r"),
		roles.MakeTask[*task](descriptor("first")).Named("first").From(distage.Fn0(func() *task { return first }).AddDependency(str("r"))),
		taskRole(j, "second"), serviceRole(j, "svc"),
	)}
	err := start(ctx, app, ":first", ":second", ":svc").wait(t)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "interrupted before the task :second") {
		t.Fatalf("err = %v", err)
	}
	wantEvents(t, j, "open r", "task first()", "close r")

	// the context ends while the services start: the rest does not start, what runs is stopped,
	// and that is the normal end
	j = &journal{}
	ctx, cancel = context.WithCancel(context.Background())
	stopper := &service{id: "s1", j: j, start: func(context.Context) error { cancel(); return nil }}
	app = roles.App{Module: distage.ModuleOf(
		roles.MakeService[*service](descriptor("s1")).Named("s1").FromValue(stopper), serviceRole(j, "s2"),
	)}
	if err := start(ctx, app, ":s1", ":s2").wait(t); err != nil {
		t.Fatalf("err = %v", err)
	}
	wantEvents(t, j, "start s1()", "stop s1")

	// a context that has ended already: nothing is constructed
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(resource(j, "r"), taskRole(j, "t", str("r")))}
	if err := start(ctx, app, ":t").wait(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	wantEvents(t, j)
}

// ---- failures ----

func TestFailures(t *testing.T) {
	boom := errors.New("boom")
	failing := func(j *journal, id string) distage.Def {
		return roles.MakeTask[*task](descriptor(id)).Named(id).FromValue(&task{id: id, j: j, run: func(context.Context, cli.EntrypointArgs) error { return boom }})
	}
	svc := func(j *journal, id string, start, stop func(context.Context) error) distage.Def {
		return roles.MakeService[*service](descriptor(id)).Named(id).FromValue(&service{id: id, j: j, start: start, stop: stop})
	}
	fail := func(context.Context) error { return boom }
	panics := func(context.Context) error { panic("oops") }

	// a task fails: later tasks and the services do not start, what was acquired is released
	j := &journal{}
	app := roles.App{Module: distage.ModuleOf(resource(j, "r"), taskRole(j, "t1", str("r")), failing(j, "bad"), taskRole(j, "t3"), serviceRole(j, "s"))}
	r := wantErr(t, app, []string{":t1", ":bad", ":t3", ":s"}, "the task :bad failed: boom")
	if !errors.Is(r.err, boom) {
		t.Fatalf("the cause is lost: %v", r.err)
	}
	wantEvents(t, j, "open r", "task t1()", "task bad()", "close r")

	// a service fails to start: those that run are stopped, in reverse
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(resource(j, "r"), serviceRole(j, "s1", str("r")), serviceRole(j, "s2"), svc(j, "bad", fail, nil), serviceRole(j, "s4"))}
	wantErr(t, app, []string{":s1", ":s2", ":bad", ":s4"}, "the service :bad failed to start: boom")
	wantEvents(t, j, "open r", "start s1()", "start s2()", "start bad()", "stop s2", "stop s1", "close r")

	// a service fails to stop: the others are stopped all the same, and every failure is reported
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(resource(j, "r"), svc(j, "s1", nil, fail), serviceRole(j, "s2", str("r")), svc(j, "s3", nil, panics))}
	r = wantErr(t, app, []string{":s1", ":s2", ":s3"}, "the service :s3 failed to stop: panic: oops", "the service :s1 failed to stop: boom")
	wantEvents(t, j, "open r", "start s1()", "start s2()", "start s3()", "stop s3", "stop s2", "stop s1", "close r")
	var pe *distage.PanicError
	if !errors.As(r.err, &pe) || pe.Value != "oops" || !bytes.Contains(pe.Stack, []byte("roles_test")) {
		t.Fatalf("the panic is not reported as one: %v", r.err)
	}
	// the log tells which services stopped and which did not
	for _, line := range []string{
		`level=ERROR msg="Role failed to stop" role=s3 error="panic: oops"`,
		`level=INFO msg="Role stopped" role=s2`,
		`level=ERROR msg="Role failed to stop" role=s1 error=boom`,
	} {
		if !strings.Contains(r.stderr, line) {
			t.Errorf("the log lacks %q:\n%s", line, r.stderr)
		}
	}
	if strings.Contains(r.stderr, `msg="Role stopped" role=s1`) || strings.Contains(r.stderr, `msg="Role stopped" role=s3`) {
		t.Errorf("a service that failed to stop is logged as stopped:\n%s", r.stderr)
	}

	// a role panics when it starts
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(resource(j, "r"),
		roles.MakeTask[*task](descriptor("t")).Named("t").From(distage.Fn0(func() *task {
			return &task{id: "t", j: j, run: func(context.Context, cli.EntrypointArgs) error { panic("in a task") }}
		}).AddDependency(str("r"))),
		serviceRole(j, "s1"), svc(j, "s2", panics, nil))}
	wantErr(t, app, []string{":t"}, "the task :t failed: panic: in a task")
	wantErr(t, app, []string{":s1", ":s2"}, "the service :s2 failed to start: panic: oops")
	wantEvents(t, j, "open r", "task t()", "close r", "start s1()", "start s2()", "stop s1")

	// a service that has nothing to stop returns no function
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(roles.MakeService[nothingToStop](descriptor("n")).FromValue(nothingToStop{j}), serviceRole(j, "s"))}
	mustRun(t, app, ":s", ":n")
	wantEvents(t, j, "start s()", "start n", "stop s")

	// a release fails: reported together with what else went wrong
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(
		distage.Make[string]().Named("leaky").FromResource(func() (string, func() error, error) {
			return "leaky", func() error { return errors.New("cannot close") }, nil
		}),
		taskRole(j, "ok", str("leaky")), failing(j, "bad"),
	)}
	wantErr(t, app, []string{":ok"}, "cannot close")
	wantErr(t, app, []string{":ok", ":bad"}, "the task :bad failed: boom", "cannot close")

	// a constructor fails, and a plan that cannot be made
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(
		resource(j, "r"),
		distage.Make[int]().From(distage.FnE0(func() (int, error) { return 0, boom }).AddDependency(str("r"))),
		taskRole(j, "needs-int", distage.KeyOf[int]()),
		taskRole(j, "needs-nothing-bound", distage.KeyOf[bool]()),
	)}
	r = wantErr(t, app, []string{":needs-int"}, "cannot make int", "boom")
	var prov *distage.ProvisioningError
	if !errors.As(r.err, &prov) {
		t.Fatalf("err = %T %v", r.err, r.err)
	}
	wantEvents(t, j, "open r", "close r")
	r = wantErr(t, app, []string{":needs-nothing-bound"}, "missing binding: bool")
	var planning *distage.PlanningError
	if !errors.As(r.err, &planning) {
		t.Fatalf("err = %T %v", r.err, r.err)
	}
	wantEvents(t, j, "open r", "close r")
}

type nothingToStop struct{ j *journal }

func (n nothingToStop) Start(context.Context, cli.EntrypointArgs) (distage.Release, error) {
	n.j.add("start n")
	return nil, nil
}

// ---- bundled roles ----

// Upstream "run every custom task exactly once with shared arguments via all-tasks" and "start and
// stop every custom service exactly once with shared arguments via all-roles".
func TestRunAll(t *testing.T) {
	j := &journal{}
	app := roles.App{Module: distage.ModuleOf(
		roles.Bundled,
		taskRole(j, "run-all-task-a"), serviceRole(j, "run-all-service-a"),
		taskRole(j, "run-all-task-b"), serviceRole(j, "run-all-service-b"),
	)}
	mustRun(t, app, ":all-tasks", "x", "y")
	wantEvents(t, j, "task run-all-task-a(x,y)", "task run-all-task-b(x,y)")

	j.events = nil
	mustRun(t, app, ":all-roles", "x")
	wantEvents(t, j, "start run-all-service-a(x)", "start run-all-service-b(x)", "stop run-all-service-b", "stop run-all-service-a")

	// a service without a stop function among them
	quiet := roles.App{Module: distage.ModuleOf(roles.Bundled, serviceRole(j, "s"), roles.MakeService[nothingToStop](descriptor("n")).FromValue(nothingToStop{j}))}
	j.events = nil
	mustRun(t, quiet, ":all-roles")
	wantEvents(t, j, "start s()", "start n", "stop s")

	// both, and a role that is named as well runs twice
	j.events = nil
	mustRun(t, app, ":all-roles", ":run-all-task-b", "own", ":all-tasks", "shared")
	wantEvents(t, j,
		"task run-all-task-b(own)", "task run-all-task-a(shared)", "task run-all-task-b(shared)",
		"start run-all-service-a()", "start run-all-service-b()", "stop run-all-service-b", "stop run-all-service-a")

	// options are not passed on: the bundled roles declare none
	wantErr(t, app, []string{":all-tasks", "-f"}, `the arguments of the role :all-tasks: unknown option "f"`)
}

func TestRunAllWithConditionsAndFailures(t *testing.T) {
	// a role with several conditional bindings runs once; a role that does not exist under the
	// activation is left out
	j := &journal{}
	d := descriptor("variants")
	app := roles.App{Module: distage.ModuleOf(
		roles.Bundled,
		roles.MakeTask[*task](d).Named("v").FromValue(&task{id: "default", j: j}),
		roles.MakeTask[*task](d).Named("v").Tagged(repoAxis.Is("prod")).FromValue(&task{id: "prod", j: j}),
		roles.MakeTask[*task](descriptor("dummy-only")).Named("d").Tagged(repoAxis.Is("dummy")).FromValue(&task{id: "dummy-only", j: j}),
		taskRole(j, "plain"),
	)}
	mustRun(t, app, "-u", "repo:prod", ":all-tasks")
	wantEvents(t, j, "task prod()", "task plain()")
	j.events = nil
	mustRun(t, app, "-u", "repo:dummy", ":all-tasks")
	wantEvents(t, j, "task default()", "task dummy-only()", "task plain()")
	// with the axis open it cannot be said which roles there are
	wantErr(t, app, []string{":all-tasks"}, "repo")

	// a task of the lot fails: the rest does not run
	boom := errors.New("boom")
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(
		roles.Bundled, taskRole(j, "a"),
		roles.MakeTask[*task](descriptor("b")).Named("b").FromValue(&task{id: "b", j: j, run: func(context.Context, cli.EntrypointArgs) error { return boom }}),
		taskRole(j, "c"),
	)}
	r := wantErr(t, app, []string{":all-tasks"}, "the task :all-tasks failed: task :b: boom")
	if !errors.Is(r.err, boom) {
		t.Fatalf("err = %v", r.err)
	}
	wantEvents(t, j, "task a()", "task b()")

	// a service of the lot fails to start: those that run are stopped; one fails to stop: reported
	j = &journal{}
	app = roles.App{Module: distage.ModuleOf(
		roles.Bundled, serviceRole(j, "a"),
		roles.MakeService[*service](descriptor("b")).Named("b").FromValue(&service{id: "b", j: j, stop: func(context.Context) error { return errors.New("stuck") }}),
		roles.MakeService[*service](descriptor("c")).Named("c").FromValue(&service{id: "c", j: j, start: func(context.Context) error { return boom }}),
		serviceRole(j, "d"),
	)}
	wantErr(t, app, []string{":all-roles"}, "the service :all-roles failed to start: service :c: boom", "service :b: stuck")
	wantEvents(t, j, "start a()", "start b()", "start c()", "stop b", "stop a")
}

func TestHelp(t *testing.T) {
	j := &journal{}
	global := cli.NewParserDef()
	global.Arg("tenant", "t", "the tenant to serve", "<name>")
	app := roles.App{Name: "shop", Version: "1.2", Options: global, Module: distage.ModuleOf(
		roles.Bundled,
		taskRole(j, "seed"),
		roles.MakeService[*service](roles.Descriptor{ID: "api", Doc: "serve the API", Notes: "Notes:\n\n  * listens on all interfaces by default"}).Named("api").FromValue(&service{id: "api", j: j}),
		distage.Make[int]().Tagged(repoAxis.Is("prod"), worldAxis.Is("mock")).FromValue(1),
	)}
	r := mustRun(t, app, ":help")
	want := `shop 1.2

General commandline format:

  * shop [launcher options] [:role-name [role options] -- <role-args>]

  Options:
  
    -ll {trace|debug|info|warn|error|critical}, --log-level-root={trace|debug|info|warn|error|critical}
        root log level
    
    -lf {text|json}, --log-format={text|json}
        log format
    
    -u <axis>:<choice>, --use=<axis>:<choice>
        activate a choice on functionality axis
    
    -t <name>, --tenant=<name>
        the tenant to serve

Notes:

  * Example:

    shop :help :my-role -- my-role-arg :role2

Available functionality choices:

  - repo: prod, dummy
  - world: real, mock

:all-roles <args>

  run all services of the application (but not the bundled ones), each with these arguments

:all-tasks <args>

  run all tasks of the application (but not the bundled ones), each with these arguments

:api

  serve the API

  Notes:
  
    * listens on all interfaces by default

:help

  show commandline help

:seed [options] <args>

  the role seed

  Options:
  
    -p <n>, --port=<n>
        the port
    
    -f, -force
        do it anyway

`
	if r.stdout != want {
		t.Fatalf("help:\n%s\n--- want\n%s\n--- as strings\n%q\n%q", r.stdout, want, r.stdout, want)
	}
	wantEvents(t, j)

	// an application without a name, axes or options of its own
	bare := roles.App{Module: distage.ModuleOf(roles.Bundled)}
	r = mustRun(t, bare, ":help")
	if !strings.HasPrefix(r.stdout, "role application launcher\n\nGeneral commandline format:\n\n  * launcher [launcher options]") ||
		strings.Contains(r.stdout, "Available functionality choices") || strings.Contains(r.stdout, "tenant") {
		t.Fatalf("help:\n%s", r.stdout)
	}
}

// The bundled roles are not roles of the application, and they are there only when included.
func TestBundledRolesAreOptIn(t *testing.T) {
	j := &journal{}
	app := roles.App{Module: distage.ModuleOf(taskRole(j, "t"))}
	wantErr(t, app, []string{":help"}, "unknown roles: help", "[ ] t, task")

	var info roles.Info
	withInfo := distage.ModuleOf(roles.Bundled, roles.MakeTask[*task](descriptor("i")).From(func(i roles.Info) *task {
		info = i
		return &task{id: "i", j: j}
	}))
	mustRun(t, roles.App{Module: withInfo}, ":i")
	var bundled []string
	for _, r := range info.Available {
		if r.Bundled {
			bundled = append(bundled, r.Descriptor.ID)
		}
	}
	sort.Strings(bundled)
	if !reflect.DeepEqual(bundled, []string{"all-roles", "all-tasks", "help"}) || len(info.Available) != 4 {
		t.Fatalf("bundled = %v of %d roles", bundled, len(info.Available))
	}
}

// A test replaces a role as it replaces any binding; declared as a role again, it stays one.
func TestOverridingARole(t *testing.T) {
	j := &journal{}
	base := distage.ModuleOf(taskRole(j, "t"), serviceRole(j, "s"))
	fake := &task{id: "fake", j: j}
	app := roles.App{Module: base.OverriddenBy(distage.ModuleOf(roles.MakeTask[*task](descriptor("t")).Named("t").FromValue(fake)))}
	mustRun(t, app, ":t")
	wantEvents(t, j, "task fake()")

	// replaced by a plain binding, the component is no longer a role
	app = roles.App{Module: base.OverriddenBy(distage.ModuleOf(distage.Make[*task]().Named("t").FromValue(fake)))}
	wantErr(t, app, []string{":t"}, "unknown roles: t", "[ ] s, service")
}

// Running an application does not change it: the same value runs again, also at the same time.
func TestAnAppIsAValue(t *testing.T) {
	var mu sync.Mutex
	count := map[string]int{}
	counting := func(args cli.RoleAppArgs) *task {
		return &task{id: "c", j: &journal{}, run: func(_ context.Context, a cli.EntrypointArgs) error {
			mu.Lock()
			defer mu.Unlock()
			count[strings.Join(a.FreeArgs, "")+"/"+fmt.Sprint(len(args.Roles))]++
			return nil
		}}
	}
	app := roles.App{Module: distage.ModuleOf(roles.MakeTask[*task](descriptor("c")).From(counting))}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := app.Run(context.Background(), []string{":c", fmt.Sprint(i % 4)}, roles.WithOutput(io.Discard, io.Discard)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if !reflect.DeepEqual(count, map[string]int{"0/1": 4, "1/1": 4, "2/1": 4, "3/1": 4}) {
		t.Fatalf("count = %v", count)
	}
}
