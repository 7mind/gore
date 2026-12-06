// Package distage is a staged dependency injection library: a Go port of the core of
// distage from the Izumi project (https://github.com/7mind/izumi).
//
// A [Module] describes a family of object graphs. An [Activation] and a set of root keys
// specialise it into a [Plan], which is computed from dependency metadata alone: no constructor
// runs during planning. An [Injector] then executes the plan and returns a [Locator] holding the
// instances and their finalizers. [Injector.Verify] checks, without running anything, that every
// permitted activation yields a valid plan.
package distage
