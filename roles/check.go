package roles

import (
	"fmt"
	"io"
	"log/slog"
	"strings"

	distage "github.com/7mind/gore"
	"github.com/7mind/gore/cli"
)

// CheckConfig says what [App.Check] verifies. The zero value means every role under every
// activation.
type CheckConfig struct {
	// Roles selects the roles to check:
	//
	//	"*" or ""            all roles
	//	"role1 role2"        these roles
	//	"* -role1 -role2"    all roles but these
	Roles string
	// ExcludeActivations names combinations of choices that the application does not support and
	// that are therefore not checked. Combinations are separated by "|", the choices of one
	// combination by spaces:
	//
	//	"repo:dummy"                          nothing with the dummy repository
	//	"repo:dummy | scene:managed"          nor anything with the managed scene
	//	"repo:dummy mode:test | scene:managed" the dummy repository only together with mode:test
	ExcludeActivations string
	// Options are further options of the verification, such as distage.AllowUnused().
	Options []distage.VerifyOption
}

// selectRoles applies a role selection to the roles of the application.
func selectRoles(selection string, available []RoleBinding) ([]RoleBinding, error) {
	tokens := strings.Fields(selection)
	if len(tokens) == 0 {
		tokens = []string{"*"}
	}
	known := map[string]bool{}
	for _, r := range available {
		known[r.Descriptor.ID] = true
	}
	named := map[string]bool{}
	var unknown []string
	name := func(id string) {
		if !known[id] && !named[id] {
			unknown = append(unknown, id)
		}
		named[id] = true
	}
	excluding := tokens[0] == "*"
	if excluding {
		for _, t := range tokens[1:] {
			if !strings.HasPrefix(t, "-") || len(t) == 1 {
				return nil, invalidSelection(selection)
			}
			name(t[1:])
		}
	} else {
		for _, t := range tokens {
			if strings.HasPrefix(t, "-") || t == "*" {
				return nil, invalidSelection(selection)
			}
			name(strings.TrimPrefix(t, ":"))
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("unknown roles in the selection %q: %s\n\n%s", selection, strings.Join(unknown, ", "), roleList(available))
	}
	var out []RoleBinding
	for _, r := range available {
		if named[r.Descriptor.ID] != excluding {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the selection %q leaves no role to check\n\n%s", selection, roleList(available))
	}
	return out, nil
}

func invalidSelection(selection string) error {
	return fmt.Errorf(`invalid role selection %q; the syntax is "*" for all roles, "role1 role2" for some, "* -role1 -role2" for all but some`, selection)
}

// parseExclusions reads combinations of choices: "axis:choice axis:choice | axis:choice".
func parseExclusions(s string, axes []distage.Axis[string]) ([][]distage.Choice, error) {
	var out [][]distage.Choice
	for _, part := range strings.Split(s, "|") {
		points := strings.Fields(part)
		if len(points) == 0 {
			continue
		}
		values := make([]cli.RawValue, len(points))
		for i, p := range points {
			values[i] = cli.RawValue{Value: p}
		}
		choices, err := parseChoices(values, axes)
		if err != nil {
			return nil, fmt.Errorf("the excluded activation %q: %w", strings.TrimSpace(part), err)
		}
		out = append(out, choices)
	}
	return out, nil
}

// Check verifies, without constructing anything, that the roles of the application can be
// assembled under every activation: every combination of choices on its axes, except those that
// the configuration excludes. It is meant for a test:
//
//	func TestWiring(t *testing.T) {
//		if err := Launcher.Check(roles.CheckConfig{}).Err(); err != nil {
//			t.Fatal(err)
//		}
//	}
//
// The selected roles are checked together, as the roots of one verification; see
// [distage.Injector.Verify] for what the report says. A selection or an exclusion that cannot be
// understood, and mistakes in the declaration of roles or options, make the report invalid.
//
// The default activation and the required roles of the application play no part: every activation
// is checked, for the roles that the configuration selects.
func (a App) Check(cfg CheckConfig) *distage.Report {
	invalid := func(err error) *distage.Report { return &distage.Report{Invalid: err} }
	available, variants, err := discover(a.Module)
	if err != nil {
		return invalid(err)
	}
	options := a.options()
	if err := options.Err(); err != nil {
		return invalid(fmt.Errorf("the options of the application are declared wrongly: %w", err))
	}
	selected, err := selectRoles(cfg.Roles, available)
	if err != nil {
		return invalid(err)
	}
	axes := a.Module.Axes()
	exclusions, err := parseExclusions(cfg.ExcludeActivations, axes)
	if err != nil {
		return invalid(err)
	}

	// what a launch would provide, with nothing in it
	module := a.module(parts{
		info:     Info{Available: available, Required: selected},
		axes:     axes,
		logger:   slog.New(slog.DiscardHandler),
		output:   Output{Writer: io.Discard},
		shutdown: newShutdown(),
		schema:   a.schema(options, available, axes),
	}, variants)
	roots := make([]distage.Key, len(selected))
	for i, r := range selected {
		roots[i] = r.Key
	}
	verify := []distage.VerifyOption{distage.Roots(roots...)}
	for _, e := range exclusions {
		verify = append(verify, distage.Exclude(e...))
	}
	return distage.NewInjector().Verify(module, append(verify, cfg.Options...)...)
}
