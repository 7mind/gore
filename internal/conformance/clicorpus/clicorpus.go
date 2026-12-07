// Package clicorpus holds the answers of the upstream command-line parser and help formatter to
// generated questions, and what is needed to ask them again: the generator, the encoding and the
// Scala driver.
package clicorpus

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"sync"

	"github.com/7mind/gore/cli"
)

// OracleSource is the Scala driver that records the corpus.
//
//go:embed cli.scala
var OracleSource string

// OracleVersion names the upstream artifact the driver depends on.
const OracleVersion = "io.7mind.izumi:fundamentals-platform_2.13:1.2.25"

// OracleDigest identifies the driver a corpus was recorded with.
func OracleDigest() string {
	sum := sha256.Sum256([]byte(OracleSource))
	return hex.EncodeToString(sum[:])
}

// DocNames are the names of the help schemas that the driver knows.
var DocNames = []string{"launcher", "empty", "global-doc", "roles-only", "whitespace", "options-no-doc"}

// tokens cover every shape the parser tells apart, and the borders between them.
var tokens = []string{
	"x", "y", "-x", "-y", "--x", "--y=1", "--x=y", "--", ":r", ":q", ":", "-", "--=", "--=v", "-a=b",
	"::", ":r:x", "a:b", "", "=", "---x", "--x=", "--x=a=b", " ",
}

// Questions returns the command lines of the corpus: every sequence of up to three tokens, then
// random longer ones.
func Questions(seed int64, random int) [][]string {
	out := [][]string{{}}
	var grow func(prefix []string, left int)
	grow = func(prefix []string, left int) {
		if left == 0 {
			return
		}
		for _, t := range tokens {
			next := append(append([]string(nil), prefix...), t)
			out = append(out, next)
			grow(next, left-1)
		}
	}
	grow(nil, 3)
	r := rand.New(rand.NewSource(seed))
	for i := 0; i < random; i++ {
		args := make([]string, 4+r.Intn(7))
		for j := range args {
			args[j] = tokens[r.Intn(len(tokens))]
		}
		out = append(out, args)
	}
	return out
}

func encode(s string) string {
	if s == "" {
		return "."
	}
	return hex.EncodeToString([]byte(s))
}

func decode(s string) (string, error) {
	if s == "." {
		return "", nil
	}
	b, err := hex.DecodeString(s)
	return string(b), err
}

func list(xs []string) string {
	if len(xs) == 0 {
		return "-"
	}
	return strings.Join(xs, ",")
}

func mapStrings[T any](xs []T, f func(T) string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}

// EncodeArgs writes a command line as the driver reads it.
func EncodeArgs(args []string) string { return list(mapStrings(args, encode)) }

func entrypoint(a cli.EntrypointArgs) string {
	return fmt.Sprintf("r=%s;f=%s;v=%s;a=%s",
		list(mapStrings(a.Raw, encode)),
		list(mapStrings(a.Flags, func(f cli.RawFlag) string { return encode(f.Name) })),
		list(mapStrings(a.Values, func(v cli.RawValue) string { return encode(v.Name) + ":" + encode(v.Value) })),
		list(mapStrings(a.FreeArgs, encode)))
}

// Canon renders the outcome of cli.Parse the way the driver renders an upstream answer.
func Canon(parsed cli.RoleAppArgs, err error) string {
	if dup, ok := err.(*cli.DuplicatedRolesError); ok {
		return "ERR " + list(mapStrings(dup.Roles, encode))
	}
	if err != nil {
		return "UNEXPECTED " + err.Error()
	}
	var s strings.Builder
	s.WriteString("OK " + entrypoint(parsed.GlobalParameters))
	for _, r := range parsed.Roles {
		s.WriteString(" | " + encode(r.Role) + " " + entrypoint(r.RoleParameters))
	}
	return s.String()
}

// Case is one recorded answer of the upstream parser.
type Case struct {
	Args []string
	// Upstream is the canonical form of the answer, see Canon.
	Upstream string
}

// Corpus is a recorded run of the driver.
type Corpus struct {
	Header []string
	Cases  []Case
	// Docs maps the name of a help schema to the text upstream renders for it.
	Docs map[string]string
}

// Parse reads a corpus: comment lines, then one "P <args> => <answer>" or "D <name> <text>" per
// line.
func Parse(r io.Reader) (*Corpus, error) {
	c := &Corpus{Docs: map[string]string{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		fail := func(err error) (*Corpus, error) { return nil, fmt.Errorf("line %d: %w", n, err) }
		switch {
		case strings.HasPrefix(line, "# "):
			c.Header = append(c.Header, line[2:])
		case strings.HasPrefix(line, "P "):
			enc, answer, ok := strings.Cut(line[2:], " => ")
			if !ok {
				return fail(fmt.Errorf("no answer in %q", line))
			}
			args := []string{}
			if enc != "-" {
				for _, t := range strings.Split(enc, ",") {
					arg, err := decode(t)
					if err != nil {
						return fail(err)
					}
					args = append(args, arg)
				}
			}
			c.Cases = append(c.Cases, Case{Args: args, Upstream: answer})
		case strings.HasPrefix(line, "D "):
			name, enc, ok := strings.Cut(line[2:], " ")
			if !ok {
				return fail(fmt.Errorf("no text in %q", line))
			}
			text, err := decode(enc)
			if err != nil {
				return fail(err)
			}
			c.Docs[name] = text
		default:
			return fail(fmt.Errorf("unexpected line %q", line))
		}
	}
	return c, sc.Err()
}

//go:embed upstream-1.2.25.txt.gz
var packed []byte

var load = sync.OnceValues(func() (*Corpus, error) {
	zr, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return Parse(zr)
})

// Load returns the corpus recorded from fundamentals-platform 1.2.25. The result is shared: do not
// modify it.
func Load() (*Corpus, error) { return load() }
