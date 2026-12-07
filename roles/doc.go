// Package roles runs an application that has several entrypoints, called roles, and lets every
// launch choose which of them to run. It is the counterpart of the role launcher of
// distage-framework.
//
// A role is a component that is started from the command line. There are two kinds: a [Task] does
// its work and ends, a [Service] keeps running until the application is stopped. Roles are
// declared in the modules of the application, next to the components they use:
//
//	var API = roles.Descriptor{ID: "api", Doc: "serve the HTTP API"}
//
//	var App = distage.ModuleOf(
//		roles.MakeService[*APIServer](API).From(NewAPIServer),
//		roles.MakeTask[*Migration](roles.Descriptor{ID: "migrate"}).From(NewMigration),
//		roles.Bundled, // :help, :all-tasks, :all-roles
//		// ... the components
//	)
//
// One call in main launches whatever the command line asks for:
//
//	func main() { roles.Main(roles.App{Name: "shop", Module: App}) }
//
//	shop -u repo:dummy :migrate :api --listen=:8080
//
// The roles named on the command line are the roots of one plan, so the components that several
// roles use exist once, and what no selected role needs is not constructed. Tasks run first, in the
// order of the command line; then the services are started. When the process receives SIGINT or
// SIGTERM, the services are stopped in the reverse order and everything that was acquired is
// released.
//
// The command line has the syntax of package cli. The options of the launcher are -u axis:choice
// (repeatable), which selects a choice on an axis of the application, -ll for the log level and -lf
// for the log format. Options that are not declared, by the launcher, by the application or by a
// role, are errors.
//
// [App.Check] verifies in a test, without starting anything, that every role can be assembled
// under every activation.
package roles
