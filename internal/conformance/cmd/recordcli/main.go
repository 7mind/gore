// Command recordcli regenerates the corpus of the command-line parser: it has the Scala driver
// parse generated command lines and render the help of a few schemas with the released upstream
// artifact, and stores the questions with the answers.
//
// It needs scala-cli on PATH and, on first use, the network. Ordinary tests only replay the result.
//
//	go run ./internal/conformance/cmd/recordcli
package main

import (
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/7mind/gore/internal/conformance/clicorpus"
)

func main() {
	out := flag.String("out", "internal/conformance/clicorpus/upstream-1.2.25.txt.gz", "corpus file to write")
	random := flag.Int("random", 20000, "number of random command lines beyond the exhaustive ones")
	seed := flag.Int64("seed", 20261207, "seed of the generator")
	flag.Parse()
	if err := run(*out, *random, *seed); err != nil {
		fmt.Fprintln(os.Stderr, "recordcli:", err)
		os.Exit(1)
	}
}

func run(out string, random int, seed int64) error {
	questions := clicorpus.Questions(seed, random)
	var in strings.Builder
	for _, q := range questions {
		in.WriteString("P " + clicorpus.EncodeArgs(q) + "\n")
	}
	for _, name := range clicorpus.DocNames {
		in.WriteString("D " + name + "\n")
	}

	dir, err := os.MkdirTemp("", "gore-cli-oracle-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for name, content := range map[string]string{"cli.scala": clicorpus.OracleSource, "in.txt": in.String()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	cmd := exec.Command("scala-cli", "run", "cli.scala", "--server=false", "--", "in.txt", "out.txt")
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("scala-cli: %w", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out.txt"))
	if err != nil {
		return err
	}
	answers := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(answers) != len(questions)+len(clicorpus.DocNames) {
		return fmt.Errorf("the oracle gave %d answers to %d questions", len(answers), len(questions)+len(clicorpus.DocNames))
	}

	var text bytes.Buffer
	fmt.Fprintf(&text, "# command-line parser conformance corpus\n")
	fmt.Fprintf(&text, "# oracle: %s\n", clicorpus.OracleVersion)
	fmt.Fprintf(&text, "# driver sha256: %s\n", clicorpus.OracleDigest())
	fmt.Fprintf(&text, "# generator: seed %d, %d command lines (%d random), %d help schemas\n", seed, len(questions), random, len(clicorpus.DocNames))
	fmt.Fprintf(&text, "# recorded: %s\n", time.Now().UTC().Format("2006-01-02"))
	for i, q := range questions {
		answer, ok := strings.CutPrefix(answers[i], "P ")
		if !ok {
			return fmt.Errorf("answer %d is %q", i, answers[i])
		}
		fmt.Fprintf(&text, "P %s => %s\n", clicorpus.EncodeArgs(q), answer)
	}
	for i, name := range clicorpus.DocNames {
		answer := answers[len(questions)+i]
		if !strings.HasPrefix(answer, "D "+name+" ") {
			return fmt.Errorf("the answer for the schema %s is %q", name, answer)
		}
		text.WriteString(answer + "\n")
	}

	// the parser is the reader of record: do not store what it cannot read back
	corpus, err := clicorpus.Parse(bytes.NewReader(text.Bytes()))
	if err != nil {
		return fmt.Errorf("the recorded corpus does not parse: %w", err)
	}
	if len(corpus.Cases) != len(questions) || len(corpus.Docs) != len(clicorpus.DocNames) {
		return fmt.Errorf("the recorded corpus has %d cases and %d schemas", len(corpus.Cases), len(corpus.Docs))
	}

	var packed bytes.Buffer
	zw, err := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := zw.Write(text.Bytes()); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := os.WriteFile(out, packed.Bytes(), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "recorded %d command lines and %d help schemas into %s (%d bytes)\n", len(questions), len(clicorpus.DocNames), out, packed.Len())
	return nil
}
