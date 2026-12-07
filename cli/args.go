package cli

// RoleAppArgs is a parsed command line: the arguments of the application and those of each role,
// in the order of the command line.
type RoleAppArgs struct {
	GlobalParameters EntrypointArgs
	Roles            []RoleArgs
}

// RoleArgs are the arguments of one role.
type RoleArgs struct {
	// Role is the name of the role, without the colon.
	Role           string
	RoleParameters EntrypointArgs
}

// EntrypointArgs are the arguments of the application or of one role.
type EntrypointArgs struct {
	// Raw are the arguments as they were given.
	Raw []string
	// Flags are the options without a value, in order; a flag given twice is listed twice.
	Flags []RawFlag
	// Values are the options with a value, in order.
	Values []RawValue
	// FreeArgs are the arguments that are not options.
	FreeArgs []string
}

// RawFlag is an option without a value. Name is what followed the dashes: both "-v" and "--v"
// give the name "v".
type RawFlag struct{ Name string }

// RawValue is an option with a value.
type RawValue struct{ Name, Value string }

// FindValue returns the first value of the option.
func (a EntrypointArgs) FindValue(parameter ArgDef) (RawValue, bool) {
	for _, v := range a.Values {
		if parameter.Matches(v.Name) {
			return v, true
		}
	}
	return RawValue{}, false
}

// FindValues returns every value of the option, in order.
func (a EntrypointArgs) FindValues(parameter ArgDef) []RawValue {
	var out []RawValue
	for _, v := range a.Values {
		if parameter.Matches(v.Name) {
			out = append(out, v)
		}
	}
	return out
}

// HasFlag tells whether the option was given as a flag.
func (a EntrypointArgs) HasFlag(parameter ArgDef) bool {
	for _, f := range a.Flags {
		if parameter.Matches(f.Name) {
			return true
		}
	}
	return false
}
