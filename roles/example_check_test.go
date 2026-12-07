package roles_test

import (
	"context"
	"fmt"
	"io"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
	"github.com/7mind/gore/roles"
)

// Report is a task that needs a mail server, which only one choice of an axis binds.
type Report struct{ smtp string }

func (r *Report) Start(context.Context, cli.EntrypointArgs) error { return nil }

// Check finds a role that cannot be assembled under some activation, without running anything.
func ExampleApp_Check() {
	Mail := distage.DefineAxis("mail", "real", "none")
	app := roles.App{Module: distage.ModuleOf(
		roles.MakeTask[*Report](roles.Descriptor{ID: "report"}).
			From(distage.Fn1(func(smtp string) *Report { return &Report{smtp: smtp} }).AnnotateArg(0, "smtp")),
		distage.Make[string]().Named("smtp").Tagged(Mail.Is("real")).FromValue("smtp.internal:25"),
	)}

	report := app.Check(roles.CheckConfig{})
	fmt.Println("every activation works:", report.OK())
	for _, f := range report.Failures {
		fmt.Printf("%s %s under %s\n", f.Kind, f.Key, f.Under)
	}

	// the application is not meant to run without mail
	report = app.Check(roles.CheckConfig{ExcludeActivations: "mail:none"})
	fmt.Println("every supported activation works:", report.OK())
	// Output:
	// every activation works: false
	// missing binding string@smtp under mail:none
	// every supported activation works: true
}

// A component ends the application through the ShutdownInitiator.
type Worker struct{ shutdown roles.ShutdownInitiator }

func (w *Worker) Start(context.Context, cli.EntrypointArgs) (distage.Release, error) {
	done := make(chan struct{})
	go func() {
		fmt.Println("work")
		w.shutdown.Initiate(nil) // done: the application may end
		close(done)
	}()
	return func(context.Context) error { <-done; fmt.Println("stop"); return nil }, nil
}

func ExampleShutdownInitiator() {
	app := roles.App{Module: distage.ModuleOf(
		roles.MakeService[*Worker](roles.Descriptor{ID: "worker"}).
			From(func(s roles.ShutdownInitiator) *Worker { return &Worker{shutdown: s} }),
	)}
	// the launcher waits until the worker says it is done
	err := app.Run(context.Background(), []string{":worker"}, roles.WithOutput(io.Discard, io.Discard))
	fmt.Println("error:", err)
	// Output:
	// work
	// stop
	// error: <nil>
}
