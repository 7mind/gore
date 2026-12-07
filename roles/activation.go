package roles

import (
	"fmt"
	"strings"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
)

// parseChoices turns the values of "-u axis:choice" into choices of the axes of the application.
func parseChoices(values []cli.RawValue, axes []distage.Axis[string]) ([]distage.Choice, error) {
	byName := make(map[string]distage.Axis[string], len(axes))
	for _, a := range axes {
		byName[a.Name()] = a
	}
	var out []distage.Choice
	chosen := map[string][]string{} // axis -> the distinct choices given, in order
	var order []string
	for _, v := range values {
		axisName, choice, ok := strings.Cut(v.Value, ":")
		if !ok || axisName == "" || choice == "" {
			return nil, fmt.Errorf("invalid axis choice %q: the syntax is axisName:axisChoice, as in repo:prod", v.Value)
		}
		axis, known := byName[axisName]
		if !known {
			if len(axes) == 0 {
				return nil, fmt.Errorf("unknown axis %q: the application has no axes", axisName)
			}
			return nil, fmt.Errorf("unknown axis %q; the application has %s", axisName, formatAxes(axes))
		}
		if !contains(axis.Choices(), choice) {
			return nil, fmt.Errorf("unknown choice %q of the axis %q (choices: %s)", choice, axisName, strings.Join(axis.Choices(), ", "))
		}
		if _, seen := chosen[axisName]; !seen {
			order = append(order, axisName)
		}
		if !contains(chosen[axisName], choice) {
			chosen[axisName] = append(chosen[axisName], choice)
			out = append(out, axis.Is(choice))
		}
	}
	var conflicts []string
	for _, name := range order {
		if len(chosen[name]) > 1 {
			conflicts = append(conflicts, name+": "+strings.Join(chosen[name], ", "))
		}
	}
	if len(conflicts) > 0 {
		return nil, fmt.Errorf("conflicting choices, one choice can be activated on each axis: %s", strings.Join(conflicts, "; "))
	}
	return out, nil
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}

// unsetAxes returns the axes on which the activation has no choice.
func unsetAxes(axes []distage.Axis[string], activation distage.Activation) []distage.Axis[string] {
	set := map[string]bool{}
	for _, c := range activation.Choices() {
		set[c.Axis()] = true
	}
	var out []distage.Axis[string]
	for _, a := range axes {
		if !set[a.Name()] {
			out = append(out, a)
		}
	}
	return out
}
