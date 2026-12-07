package distage

import (
	"os"
	"strings"
	"testing"
)

// README.md quotes the quickstart program and what it prints. The program and its output are
// tested where they live; this keeps the quotations in step with them.
func TestReadmeQuotesTheQuickstart(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	readme := read("README.md")
	for _, path := range []string{"examples/quickstart/main.go", "examples/quickstart/output.txt"} {
		if !strings.Contains(readme, strings.TrimRight(read(path), "\n")) {
			t.Errorf("README.md does not quote %s as it is", path)
		}
	}
}

// README.md quotes the example of a role application, which go test compiles, runs and compares
// with the output it states.
func TestReadmeQuotesTheRolesExample(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const path, from = "roles/example_test.go", "// A component that both roles use."
	_, example, found := strings.Cut(read(path), from)
	if !found {
		t.Fatalf("%s no longer has the line %q", path, from)
	}
	if !strings.Contains(read("README.md"), from+strings.TrimRight(example, "\n")) {
		t.Errorf("README.md does not quote %s from %q to its end as it is", path, from)
	}
}
