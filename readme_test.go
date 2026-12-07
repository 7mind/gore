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
