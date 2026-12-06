package distage

import (
	"fmt"
	"strings"
)

// IssueKind classifies what is wrong with a dependency graph.
type IssueKind uint8

const (
	// MissingBinding: a component is needed and no binding of its key applies.
	MissingBinding IssueKind = iota + 1
	// ConflictingBindings: several bindings of a key apply and none of them is more specific than
	// all the others, or the activation leaves open the axis that would decide between them.
	ConflictingBindings
	// UnsetAxis: a set element or a modification is conditional on an axis for which the
	// activation has no choice, so it is not known whether it takes part.
	UnsetAxis
	// ModificationWithoutBinding: modifications apply to a key that no binding makes.
	ModificationWithoutBinding
	// DependencyCycle: components depend on each other in a circle.
	DependencyCycle
)

func (k IssueKind) String() string {
	switch k {
	case MissingBinding:
		return "missing binding"
	case ConflictingBindings:
		return "conflicting bindings"
	case UnsetAxis:
		return "condition on an unset axis"
	case ModificationWithoutBinding:
		return "modification without a binding"
	case DependencyCycle:
		return "dependency cycle"
	}
	return fmt.Sprintf("IssueKind(%d)", uint8(k))
}

// Issue is one defect of a dependency graph, found by planning or by verification.
type Issue struct {
	Kind IssueKind
	// Key is the key at fault.
	Key Key
	// Path leads from a root to Key: every key depends on the next.
	Path []Key
	// Bindings are the bindings concerned: the candidates in conflict, the element or the
	// modification on an unset axis, the modifications without a binding, the bindings that form
	// a cycle, or, for a missing binding, the bindings that need the key.
	Bindings []Binding
	// Axis names the unset axis of an UnsetAxis issue.
	Axis string
	// Cycle lists the keys of a DependencyCycle: every key depends on the next and the last on
	// the first.
	Cycle []Key
}

func keysString(keys []Key, sep string) string {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k.String()
	}
	return strings.Join(parts, sep)
}

// String renders the issue over several lines.
func (i Issue) String() string {
	var s strings.Builder
	fmt.Fprintf(&s, "%s: %s", i.Kind, i.Key)
	if len(i.Path) > 1 {
		fmt.Fprintf(&s, "\n    path: %s", keysString(i.Path, " -> "))
	}
	label := ""
	switch i.Kind {
	case MissingBinding:
		label = "needed by"
	case ConflictingBindings:
		label = "candidates"
	case UnsetAxis:
		fmt.Fprintf(&s, "\n    axis without a choice: %s", i.Axis)
		label = "conditional"
	case ModificationWithoutBinding:
		label = "modifications"
	case DependencyCycle:
		fmt.Fprintf(&s, "\n    cycle: %s -> %s", keysString(i.Cycle, " -> "), i.Cycle[0])
		label = "bindings"
	}
	if len(i.Bindings) > 0 {
		fmt.Fprintf(&s, "\n    %s:", label)
		for _, b := range i.Bindings {
			fmt.Fprintf(&s, "\n        %s", b)
		}
	}
	return s.String()
}

// PlanningError reports why no plan could be made for a module under an activation.
type PlanningError struct {
	Activation Activation
	Roots      []Key
	Issues     []Issue
}

func (e *PlanningError) Error() string {
	var s strings.Builder
	noun := "issues"
	if len(e.Issues) == 1 {
		noun = "issue"
	}
	fmt.Fprintf(&s, "planning failed under the activation %s: %d %s", e.Activation, len(e.Issues), noun)
	for _, i := range e.Issues {
		s.WriteString("\n\n" + i.String())
	}
	return s.String()
}

// ActivationError reports an activation that cannot be used: it has a value that is not a choice
// of its axis, or two choices of one axis.
type ActivationError struct {
	Activation Activation
	Err        error
}

func (e *ActivationError) Error() string {
	return fmt.Sprintf("invalid activation %s: %s", e.Activation, strings.ReplaceAll(e.Err.Error(), "\n", "; "))
}

func (e *ActivationError) Unwrap() error { return e.Err }
