package cli

import (
	"fmt"
	"strings"
)

// UsageError reports arguments that a [ParserDef] does not allow.
type UsageError struct {
	// Problems are the findings: about flags, then about values, then about free arguments.
	Problems []string
}

func (e *UsageError) Error() string { return strings.Join(e.Problems, "\n") }

// Check compares parsed arguments with the declared options. It reports options that are not
// declared, an option that needs a value and has none, a flag that was given a value, and free
// arguments where none are accepted. The result is nil or a [*UsageError].
//
// [Parse] cannot know that an option is a flag: "-verbose input.txt" reads as the option
// "verbose" with the value "input.txt". Check reports that as a flag that was given a value; a
// free argument after a flag is written after "--".
func (p *ParserDef) Check(args EntrypointArgs, freeArgsAllowed bool) error {
	var problems []string
	for _, f := range args.Flags {
		switch def, ok := p.find(f.Name); {
		case !ok:
			problems = append(problems, fmt.Sprintf("unknown option %q", f.Name))
		case def.TakesValue:
			problems = append(problems, fmt.Sprintf("the option %s needs a value", def))
		}
	}
	for _, v := range args.Values {
		switch def, ok := p.find(v.Name); {
		case !ok:
			problems = append(problems, fmt.Sprintf("unknown option %q", v.Name))
		case !def.TakesValue:
			problems = append(problems, fmt.Sprintf("the flag %s takes no value, but was given %q; write free arguments after \"--\"", def, v.Value))
		}
	}
	if len(args.FreeArgs) > 0 && !freeArgsAllowed {
		problems = append(problems, fmt.Sprintf("unexpected arguments: %s", strings.Join(args.FreeArgs, " ")))
	}
	if len(problems) == 0 {
		return nil
	}
	return &UsageError{Problems: problems}
}
