// Command mutate checks that the tests notice a fixed list of single changes to the sources.
//
// Every mutant replaces one fragment of one file. It is applied to a copy of the module in a
// temporary directory, never to the working tree, and the tests named for it are run there. A
// mutant that the tests still pass with has survived; a mutant that does not compile proves
// nothing and is reported as invalid. Both make the command fail.
//
//	go run ./internal/tools/mutate            # all mutants
//	go run ./internal/tools/mutate -run rule  # mutants whose name contains "rule"
//
// The Go command is taken from the environment variable GO, default "go".
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Mutant is one change the tests are expected to notice.
type Mutant struct {
	Name string
	File string
	// Old must occur exactly once in File; it is replaced by New.
	Old, New string
	// Tests are the package patterns to test; the mutant must make `go test` on them fail.
	Tests []string
}

func main() {
	filter := flag.String("run", "", "run only mutants whose name contains this text")
	flag.Parse()
	if err := run(*filter); err != nil {
		fmt.Fprintln(os.Stderr, "mutate:", err)
		os.Exit(1)
	}
}

func goCommand() string {
	if g := os.Getenv("GO"); g != "" {
		return g
	}
	return "go"
}

func run(filter string) error {
	root, err := moduleRoot()
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "gore-mutants-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if err := copyModule(root, work); err != nil {
		return err
	}

	// the unmodified copy must pass, otherwise a failing test says nothing about a mutant
	tested := map[string]bool{}
	var selected []Mutant
	for _, m := range mutants {
		if strings.Contains(m.Name, filter) {
			selected = append(selected, m)
		}
	}
	if len(selected) == 0 {
		return fmt.Errorf("no mutant matches %q", filter)
	}
	// every mutant must apply before any is run: the code may have moved on
	var stale []string
	for _, m := range selected {
		original, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(m.File)))
		if err != nil {
			return err
		}
		if n := bytes.Count(original, []byte(m.Old)); n != 1 {
			stale = append(stale, fmt.Sprintf("%s: the fragment occurs %d times in %s, expected once:\n%s", m.Name, n, m.File, m.Old))
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf("%d mutants do not apply:\n\n%s", len(stale), strings.Join(stale, "\n\n"))
	}
	for _, m := range selected {
		key := strings.Join(m.Tests, " ")
		if tested[key] {
			continue
		}
		tested[key] = true
		if out, ok := goTest(work, m.Tests); !ok {
			return fmt.Errorf("tests %v fail without any mutant:\n%s", m.Tests, out)
		}
	}

	var survived, invalid int
	for _, m := range selected {
		path := filepath.Join(work, filepath.FromSlash(m.File))
		original, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if n := bytes.Count(original, []byte(m.Old)); n != 1 {
			return fmt.Errorf("mutant %s: the fragment occurs %d times in %s, expected once:\n%s", m.Name, n, m.File, m.Old)
		}
		mutated := bytes.Replace(original, []byte(m.Old), []byte(m.New), 1)
		if err := os.WriteFile(path, mutated, 0o644); err != nil {
			return err
		}
		out, ok := goTest(work, m.Tests)
		if err := os.WriteFile(path, original, 0o644); err != nil {
			return err
		}
		switch {
		case ok:
			survived++
			fmt.Printf("SURVIVED  %s\n", m.Name)
		case strings.Contains(out, "[build failed]") || strings.Contains(out, "[setup failed]"):
			invalid++
			fmt.Printf("INVALID   %s (does not compile)\n%s\n", m.Name, firstLines(out, 6))
		default:
			fmt.Printf("killed    %s\n", m.Name)
		}
	}
	fmt.Printf("%d mutants: %d killed, %d survived, %d invalid\n", len(selected), len(selected)-survived-invalid, survived, invalid)
	if survived+invalid > 0 {
		return fmt.Errorf("%d survived, %d invalid", survived, invalid)
	}
	return nil
}

func goTest(dir string, patterns []string) (string, bool) {
	// -short leaves out only the tests of sheer size, which no mutant needs
	cmd := exec.Command(goCommand(), append([]string{"test", "-count=1", "-short"}, patterns...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return "    " + strings.Join(lines, "\n    ")
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above the current directory")
		}
		dir = parent
	}
}

// copyModule copies the sources of the module; directories that Go ignores and the spikes are left out.
func copyModule(from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		if rel == "." {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || rel == "debug" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o644)
	})
}
