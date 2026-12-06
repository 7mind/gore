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

// callerOrigin returns the position of the caller of the exported function that calls it.
func callerOrigin() Origin {
	// 0 is callerOrigin, 1 the exported function, 2 its caller
	_, file, line, ok := runtime.Caller(2)
	if !ok {
		return Origin{}
	}
	return Origin{File: file, Line: line}
}
