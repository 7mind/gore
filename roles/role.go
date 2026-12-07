package roles

import (
	"context"
	"reflect"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
)

// Descriptor names a role and describes its command line.
type Descriptor struct {
	// ID is the name of the role on the command line: the role is launched with ":ID".
	ID string
	// Doc describes the role in the help; Notes follow its options there. Both may be empty.
	Doc, Notes string
	// Options are the options the role accepts; nil for none.
	Options *cli.ParserDef
	// FreeArgs tells that the role accepts free arguments.
	FreeArgs bool
}

// schema is the description of the role for the help.
func (d Descriptor) schema() cli.RoleParserSchema {
	return cli.RoleParserSchema{ID: d.ID, Parser: d.Options, Doc: d.Doc, Notes: d.Notes, FreeArgsAllowed: d.FreeArgs}
}

// Task is a role that does its work and ends, such as a migration or a report.
type Task interface {
	// Start runs the task with the arguments that followed its name on the command line. The
	// launcher goes on when Start returns; an error ends the application.
	Start(ctx context.Context, args cli.EntrypointArgs) error
}

// Service is a role that keeps running until the application is stopped.
type Service interface {
	// Start starts the service with the arguments that followed its name on the command line and
	// returns once it runs: what takes long belongs in a goroutine. The returned function stops
	// the service; it may be nil when there is nothing to stop. The context ends when the
	// application is asked to stop, and the function is called with a context that is still live.
	Start(ctx context.Context, args cli.EntrypointArgs) (distage.Release, error)
}

// Kind tells a task from a service.
type Kind uint8

const (
	// TaskRole is the kind of a [Task].
	TaskRole Kind = iota + 1
	// ServiceRole is the kind of a [Service].
	ServiceRole
)

func (k Kind) String() string {
	switch k {
	case TaskRole:
		return "task"
	case ServiceRole:
		return "service"
	}
	return "unknown"
}

// roleTag marks the binding of a role; it is an annotation of the binding.
type roleTag struct {
	descriptor Descriptor
	kind       Kind
}

// MakeTask starts the binding of a task: a component of type T that is launched under the name of
// the descriptor. The result is an ordinary binding, to be completed with From and the like:
//
//	roles.MakeTask[*Migration](roles.Descriptor{ID: "migrate"}).From(NewMigration)
func MakeTask[T Task](d Descriptor) distage.MakeDSL[T] {
	return distage.Make[T]().Annotated(roleTag{descriptor: d, kind: TaskRole})
}

// MakeService starts the binding of a service; see [MakeTask].
func MakeService[T Service](d Descriptor) distage.MakeDSL[T] {
	return distage.Make[T]().Annotated(roleTag{descriptor: d, kind: ServiceRole})
}

// bundled marks the roles that come with this package. They do not count as roles of the
// application: ":all-tasks" and ":all-roles" leave them out.
type bundled interface{ bundledRole() }

var bundledType = reflect.TypeFor[bundled]()
