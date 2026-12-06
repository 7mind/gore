package distage

import (
	"errors"
	"fmt"
)

// DefinitionError reports a mistake in a definition: a binding that cannot work under any
// activation, or an axis declared inconsistently.
//
// Definition errors are collected instead of being raised where the mistake is made, because
// modules are usually package-level values. [Module.Validate] returns them, and so do planning
// and verification.
type DefinitionError struct {
	// Key is the key of the binding at fault. Its Type is nil when the error concerns no binding.
	Key Key
	// Origin is where the binding or the axis was defined.
	Origin Origin
	Err    error
}

func (e *DefinitionError) Error() string {
	if e.Key.Type == nil {
		return fmt.Sprintf("%s: %v", e.Origin, e.Err)
	}
	return fmt.Sprintf("%s: binding of %s: %v", e.Origin, e.Key, e.Err)
}

func (e *DefinitionError) Unwrap() error { return e.Err }

// flatten splits an error made by errors.Join into its parts, recursively.
func flatten(err error) []error {
	if err == nil {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var out []error
		for _, e := range joined.Unwrap() {
			out = append(out, flatten(e)...)
		}
		return out
	}
	return []error{err}
}

var errNoImplementation = errors.New("no implementation: use From, FromValue, FromResource or Using")
