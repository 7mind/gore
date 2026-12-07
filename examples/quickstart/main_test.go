package main

import (
	"flag"
	"os"
	"os/exec"
	"testing"
)

var update = flag.Bool("update", false, "rewrite output.txt with what the program prints")

// The program prints what output.txt says, and README.md quotes both files.
//
// The program is run the way a reader runs it. Called from this test instead, its functions would
// be named after the import path of the package and not "main".
func TestOutput(t *testing.T) {
	cmd := exec.Command("go", "run", ".") // go test puts the go command of this toolchain first in PATH
	cmd.Stderr = os.Stderr
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("go run: %v", err)
	}
	if *update {
		if err := os.WriteFile("output.txt", got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("output.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("the program prints\n%s\noutput.txt says\n%s\nrun `go test ./examples/quickstart/ -update` and update README.md", got, want)
	}
}
