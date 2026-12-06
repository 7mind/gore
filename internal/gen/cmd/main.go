// Command gen writes the generated sources of the public package. It is run by `go generate`.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/7mind/gore/internal/gen"
)

func main() {
	out := flag.String("out", "functoid_arity_gen.go", "file to write")
	flag.Parse()
	src, err := gen.Adapters()
	if err == nil {
		err = os.WriteFile(*out, src, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}
