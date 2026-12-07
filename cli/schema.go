package cli

import (
	"errors"
	"fmt"
	"strings"
)

// ParserDef declares the options that an application or a role accepts:
//
//	var (
//		options = cli.NewParserDef()
//		listen  = options.Arg("listen", "l", "address to listen on", "<host:port>")
//		verbose = options.Flag("verbose", "v", "log every request")
//	)
//
// The returned [ArgDef] values are then used to read parsed arguments:
//
//	addr, ok := args.FindValue(listen)
//
// A nil *ParserDef declares no options. A mistake in a declaration does not panic, since
// declarations are usually package-level variables: [ParserDef.Err] reports it.
type ParserDef struct {
	args []ArgDef
	errs []error
}

// NewParserDef returns a definition without options.
func NewParserDef() *ParserDef { return &ParserDef{} }

// ArgDef is one declared option.
type ArgDef struct {
	// Long is the name of the option, Short an optional second name. Both are given without
	// dashes, and either matches whatever number of dashes the command line has.
	Long, Short string
	// Doc describes the option in the help.
	Doc string
	// TakesValue tells an option with a value from a flag; ValueDoc describes the value.
	TakesValue bool
	ValueDoc   string
}

// Matches tells whether a name from the command line is a name of the option.
func (a ArgDef) Matches(name string) bool {
	return name == a.Long || (a.Short != "" && name == a.Short)
}

// String renders the names of the option as the help does: "-s, --long" or "-s, -long" for a
// flag.
func (a ArgDef) String() string {
	long := "-" + a.Long
	if a.TakesValue {
		long = "--" + a.Long
	}
	if a.Short == "" {
		return long
	}
	return "-" + a.Short + ", " + long
}

// Arg declares an option that takes a value: "--name=value" or "-short value". The short name may
// be empty; valueDoc describes the value in the help, as in "<path>" or "{text|json}".
func (p *ParserDef) Arg(name, short, doc, valueDoc string) ArgDef {
	return p.add(ArgDef{Long: name, Short: short, Doc: doc, TakesValue: true, ValueDoc: valueDoc})
}

// Flag declares an option without a value: "-name" or "-short". The short name may be empty.
func (p *ParserDef) Flag(name, short, doc string) ArgDef {
	return p.add(ArgDef{Long: name, Short: short, Doc: doc})
}

func checkName(kind, name string) error {
	switch {
	case strings.HasPrefix(name, "-"):
		return fmt.Errorf("the %s name %q of an option must be given without dashes", kind, name)
	case strings.ContainsAny(name, "= \t\n"):
		return fmt.Errorf("the %s name %q of an option must not contain '=' or a space", kind, name)
	}
	return nil
}

func (p *ParserDef) add(a ArgDef) ArgDef {
	if p == nil {
		return a
	}
	var errs []error
	if a.Long == "" {
		errs = append(errs, errors.New("an option needs a name"))
	}
	errs = append(errs, checkName("long", a.Long), checkName("short", a.Short))
	if a.Short != "" && a.Short == a.Long {
		errs = append(errs, fmt.Errorf("the option %q has the same short and long name", a.Long))
	}
	for _, other := range p.args {
		for _, name := range []string{a.Long, a.Short} {
			if name != "" && other.Matches(name) {
				errs = append(errs, fmt.Errorf("the option name %q is declared twice", name))
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		p.errs = append(p.errs, err)
	}
	p.args = append(p.args, a)
	return a
}

// Enumerate returns the declared options in the order of their declaration.
func (p *ParserDef) Enumerate() []ArgDef {
	if p == nil {
		return nil
	}
	return append([]ArgDef(nil), p.args...)
}

// IsEmpty tells whether no option is declared.
func (p *ParserDef) IsEmpty() bool { return p == nil || len(p.args) == 0 }

// Err reports the mistakes in the declarations: a missing or malformed name, and a name that two
// options share.
func (p *ParserDef) Err() error {
	if p == nil {
		return nil
	}
	return errors.Join(p.errs...)
}

// find returns the declared option with the given name.
func (p *ParserDef) find(name string) (ArgDef, bool) {
	if p != nil {
		for _, a := range p.args {
			if a.Matches(name) {
				return a, true
			}
		}
	}
	return ArgDef{}, false
}

// ParserSchema describes the whole command line of an application, for the help.
type ParserSchema struct {
	GlobalArgsSchema GlobalArgsSchema
	Descriptors      []RoleParserSchema
}

// GlobalArgsSchema describes the options of the application itself. Doc precedes the options in
// the help and Notes follow them; either may be empty.
type GlobalArgsSchema struct {
	Parser     *ParserDef
	Doc, Notes string
}

// RoleParserSchema describes the command line of one role.
type RoleParserSchema struct {
	// ID is the name of the role.
	ID     string
	Parser *ParserDef
	// Doc precedes the options in the help and Notes follow them; either may be empty.
	Doc, Notes string
	// FreeArgsAllowed tells whether the role accepts free arguments.
	FreeArgsAllowed bool
}
