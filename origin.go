package distage

import (
	"fmt"
	"runtime"
	"strings"
)

// Origin is the source position where a binding or an axis was defined.
type Origin struct {
	File string
	Line int
}

// String renders the position with the last two elements of the path, as "dir/file.go:12".
func (o Origin) String() string {
	if o.File == "" {
		return "unknown position"
	}
	file := o.File
	if i := strings.LastIndexByte(file, '/'); i >= 0 {
		if j := strings.LastIndexByte(file[:i], '/'); j >= 0 {
			file = file[j+1:]
		}
	}
	return fmt.Sprintf("%s:%d", file, o.Line)
}

// wrapperPackage is the package of this module whose functions define bindings on behalf of their
// callers: a role is declared with roles.MakeTask, and its origin is where that call is written.
const wrapperPackage = "github.com/7mind/gore/roles."

// callerOrigin returns the position of the caller of the exported function that calls it, looking
// through the functions of wrapperPackage. A definition that wrapperPackage makes for itself, in a
// package-level variable, has no caller outside it: its origin is the outermost frame of that
// package.
func callerOrigin() Origin {
	// 0 is runtime.Callers, 1 callerOrigin, 2 the exported function, 3 its caller
	var pcs [12]uintptr
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs[:])])
	var wrapper Origin
	for {
		f, more := frames.Next()
		switch {
		case f.File == "":
		case strings.HasPrefix(f.Function, wrapperPackage):
			wrapper = Origin{File: f.File, Line: f.Line}
		case strings.HasPrefix(f.Function, "runtime.") && wrapper != (Origin{}):
			return wrapper
		default:
			return Origin{File: f.File, Line: f.Line}
		}
		if !more {
			return wrapper
		}
	}
}
