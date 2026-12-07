package roles_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
	"github.com/7mind/gore/roles"
)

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
