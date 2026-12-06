// Command record regenerates the conformance corpus: it generates random models, has the Scala
// driver plan each of them under every partial activation with the released upstream artifact, and
// stores the questions and the answers.
//
// It needs scala-cli on PATH and, on first use, the network. Ordinary tests only replay the result.
//
//	go run ./internal/conformance/cmd/record -out internal/conformance/corpus/distage-1.2.25.txt.gz
package main

import (
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/7mind/gore/internal/conformance"
)

func main() {
	out := flag.String("out", "internal/conformance/corpus/distage-1.2.25.txt.gz", "corpus file to write")
	models := flag.Int("models", 4000, "number of random models")
	seed := flag.Int64("seed", 20261206, "seed of the generator")
	flag.Parse()
	if err := run(*out, *models, *seed); err != nil {
		fmt.Fprintln(os.Stderr, "record:", err)
		os.Exit(1)
	}
}

func run(out string, models int, seed int64) error {
	r := rand.New(rand.NewSource(seed))
	var in strings.Builder
	pairs := 0
	for i := 0; i < models; i++ {
		// a third of the models is larger; the number of partial activations grows fast with axes
		o := conformance.GenOptions{Sets: i%3 != 0, Mutators: i%3 == 2}
		if i%4 == 3 {
			o.MaxKeys, o.MaxAxes = 10, 4
		}
		m := conformance.Generate(r, fmt.Sprintf("m%d", i), o)
		acts := m.Activations(true)
		pairs += len(acts)
		in.WriteString(m.Protocol(acts, nil))
	}

	dir, err := os.MkdirTemp("", "gore-oracle-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for name, content := range map[string]string{"oracle.scala": conformance.OracleSource, "in.txt": in.String()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	cmd := exec.Command("scala-cli", "run", "oracle.scala", "--server=false", "--", "in.txt", "out.txt")
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("scala-cli: %w", err)
	}
	answers, err := os.ReadFile(filepath.Join(dir, "out.txt"))
	if err != nil {
		return err
	}
	if n := bytes.Count(answers, []byte("\n")); n != pairs {
		return fmt.Errorf("the oracle gave %d answers to %d questions", n, pairs)
	}
	if bytes.Contains(answers, []byte(" THROW ")) {
		return fmt.Errorf("the oracle threw on some question; see %s", filepath.Join(dir, "out.txt"))
	}

	var text bytes.Buffer
	fmt.Fprintf(&text, "# distage conformance corpus\n")
	fmt.Fprintf(&text, "# oracle: %s\n", conformance.OracleVersion)
	fmt.Fprintf(&text, "# driver sha256: %s\n", conformance.OracleDigest())
	fmt.Fprintf(&text, "# generator: seed %d, %d models, %d (model, activation) pairs\n", seed, models, pairs)
	fmt.Fprintf(&text, "# recorded: %s\n", time.Now().UTC().Format("2006-01-02"))
	text.WriteString("== INPUT\n")
	text.WriteString(in.String())
	text.WriteString("== OUTPUT\n")
	text.Write(answers)

	// the parser is the reader of record: do not store what it cannot read back
	corpus, err := conformance.ParseCorpus(bytes.NewReader(text.Bytes()))
	if err != nil {
		return fmt.Errorf("the recorded corpus does not parse: %w", err)
	}
	if len(corpus.Cases) != pairs {
		return fmt.Errorf("the recorded corpus has %d cases, expected %d", len(corpus.Cases), pairs)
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
	fmt.Fprintf(os.Stderr, "recorded %d cases of %d models into %s (%d bytes)\n", pairs, models, out, packed.Len())
	return nil
}
