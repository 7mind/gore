package cli

import (
	"sort"
	"strings"
)

// DuplicatedRolesError reports roles that are named more than once on a command line.
type DuplicatedRolesError struct {
	// Roles are the names in question, sorted.
	Roles []string
}

func (e *DuplicatedRolesError) Error() string {
	return "duplicated roles: " + strings.Join(e.Roles, ", ")
}

// Example describes the format of a command line, for messages about a malformed one.
const Example = `General commandline format:

  [OPTION...] [ROLE...]

    OPTION is one of the following:

      --flag-name
      --value-name=value
      -flag
      -shortname value

    ROLE is :role-name [OPTION...] [--] [<role-argument>...]

Example:

  -with-flag --option=value :my-role
  -with-flag --option=value :my-role --role-config=myconfig.json :other-role
  -with-flag --option=value :first-role --role-config=myconfig.json -- --role-option=value role args here \
    :convert -- input.txt output.jpg

Try ':help' to get application specific help`

// Parse splits a command line (without the program name) into the arguments of the application
// and of each role. The only error is a [*DuplicatedRolesError], and the parsed arguments are
// returned with it.
func Parse(args []string) (RoleAppArgs, error) {
	primary, modalities := splitModalities(args)
	out := RoleAppArgs{GlobalParameters: parseSubArgs(primary)}
	count := map[string]int{}
	for _, m := range modalities {
		out.Roles = append(out.Roles, RoleArgs{Role: m.id, RoleParameters: parseSubArgs(m.args)})
		count[m.id]++
	}
	var bad []string
	for id, n := range count {
		if n > 1 {
			bad = append(bad, id)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return out, &DuplicatedRolesError{Roles: bad}
	}
	return out, nil
}

type modality struct {
	id   string
	args []string
}

// roleID recognises the argument that starts a role.
func roleID(arg string) (string, bool) {
	if len(arg) > 1 && arg[0] == ':' {
		return arg[1:], true
	}
	return "", false
}

// splitModalities cuts the command line at the arguments that start a role.
func splitModalities(args []string) (primary []string, modalities []modality) {
	for _, arg := range args {
		switch id, ok := roleID(arg); {
		case ok:
			modalities = append(modalities, modality{id: id})
		case len(modalities) == 0:
			primary = append(primary, arg)
		default:
			last := &modalities[len(modalities)-1]
			last.args = append(last.args, arg)
		}
	}
	return primary, modalities
}

type argKind uint8

const (
	argFree argKind = iota
	argFlag
	argValue
	argSeparator
)

// classify tells what one argument is by its shape alone.
func classify(arg string) (kind argKind, name, value string) {
	switch {
	case strings.HasPrefix(arg, "--"):
		if len(arg) == 2 {
			return argSeparator, "", ""
		}
		name = arg[2:]
		if i := strings.IndexByte(name, '='); i >= 0 {
			return argValue, name[:i], name[i+1:]
		}
		return argFlag, name, ""
	case strings.HasPrefix(arg, "-"):
		return argFlag, arg[1:], ""
	}
	return argFree, "", arg
}

// parseSubArgs parses the arguments of the application or of one role.
func parseSubArgs(args []string) EntrypointArgs {
	out := EntrypointArgs{Raw: args}
	var (
		open      *RawFlag // a flag that the next argument may turn into a value
		dontParse bool     // after "--"
	)
	closeFlag := func() {
		if open != nil {
			out.Flags = append(out.Flags, *open)
			open = nil
		}
	}
	for _, arg := range args {
		if dontParse {
			out.FreeArgs = append(out.FreeArgs, arg)
			continue
		}
		switch kind, name, value := classify(arg); kind {
		case argFree:
			if open != nil {
				out.Values = append(out.Values, RawValue{Name: open.Name, Value: value})
				open = nil
			} else {
				out.FreeArgs = append(out.FreeArgs, value)
			}
		case argValue:
			closeFlag()
			out.Values = append(out.Values, RawValue{Name: name, Value: value})
		case argFlag:
			closeFlag()
			open = &RawFlag{Name: name}
		case argSeparator:
			closeFlag()
			dontParse = true
		}
	}
	closeFlag()
	return out
}
