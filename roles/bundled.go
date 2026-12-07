package roles

import (
	"context"
	"errors"
	"fmt"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
)

// The descriptors of the roles of [Bundled].
var (
	HelpDescriptor     = Descriptor{ID: "help", Doc: "show commandline help"}
	AllTasksDescriptor = Descriptor{ID: "all-tasks", Doc: "run all tasks of the application (but not the bundled ones), each with these arguments", FreeArgs: true}
	AllRolesDescriptor = Descriptor{ID: "all-roles", Doc: "run all services of the application (but not the bundled ones), each with these arguments", FreeArgs: true}
)

// Bundled is a module with the roles that come with the launcher, for an application to include:
//
//   - ":help" prints the options of the launcher and of the application, the roles with their
//     options, and the axes with their choices;
//   - ":all-tasks" runs every task of the application, in the order of their declaration;
//   - ":all-roles" starts every service of the application, in the order of their declaration.
//
// ":all-tasks" and ":all-roles" pass their own arguments to every role they run. A role that is
// also named on the command line runs twice.
var Bundled = distage.ModuleOf(
	MakeTask[*help](HelpDescriptor).From(func(schema cli.ParserSchema, out Output) *help { return &help{schema: schema, out: out} }),
	MakeTask[*runAllTasks](AllTasksDescriptor).From(func(tasks []taskEntry) *runAllTasks { return &runAllTasks{tasks: tasks} }),
	MakeService[*runAllRoles](AllRolesDescriptor).From(func(services []serviceEntry) *runAllRoles { return &runAllRoles{services: services} }),
)

type help struct {
	schema cli.ParserSchema
	out    Output
}

func (*help) bundledRole() {}

func (h *help) Start(context.Context, cli.EntrypointArgs) error {
	_, err := fmt.Fprintln(h.out, cli.MakeDocs(h.schema, h.out.Colors))
	return err
}

// taskEntry and serviceEntry are the elements of the sets of all roles of the application, which
// the launcher binds. A role with several conditional bindings has an element per binding, so the
// same name can occur more than once.
type taskEntry struct {
	id   string
	task Task
}

type serviceEntry struct {
	id      string
	service Service
}

type runAllTasks struct{ tasks []taskEntry }

func (*runAllTasks) bundledRole() {}

func (r *runAllTasks) Start(ctx context.Context, args cli.EntrypointArgs) error {
	seen := map[string]bool{}
	for _, e := range r.tasks {
		if seen[e.id] {
			continue
		}
		seen[e.id] = true
		if err := e.task.Start(ctx, args); err != nil {
			return fmt.Errorf("task :%s: %w", e.id, err)
		}
	}
	return nil
}

type runAllRoles struct{ services []serviceEntry }

func (*runAllRoles) bundledRole() {}

func (r *runAllRoles) Start(ctx context.Context, args cli.EntrypointArgs) (distage.Release, error) {
	type started struct {
		id   string
		stop distage.Release
	}
	var running []started
	stopAll := func(ctx context.Context) error {
		var errs []error
		for i := len(running) - 1; i >= 0; i-- {
			if running[i].stop == nil {
				continue
			}
			if err := running[i].stop(ctx); err != nil {
				errs = append(errs, fmt.Errorf("service :%s: %w", running[i].id, err))
			}
		}
		return errors.Join(errs...)
	}
	seen := map[string]bool{}
	for _, e := range r.services {
		if seen[e.id] {
			continue
		}
		seen[e.id] = true
		stop, err := e.service.Start(ctx, args)
		if err != nil {
			// what started is stopped with a context that has not ended
			return nil, errors.Join(fmt.Errorf("service :%s: %w", e.id, err), stopAll(context.WithoutCancel(ctx)))
		}
		running = append(running, started{id: e.id, stop: stop})
	}
	return stopAll, nil
}
