package conformance

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/7mind/gore/internal/solver"
)

// The line protocol understood by oracle/oracle.scala. Tokens are separated by one space and "-"
// is the empty list.
//
//	MODEL <id>
//	SET <key>
//	BIND <id> <key> <tags> <deps>
//	MUT <id> <key> <tags> <deps>
//	SETEL <id> <impl> <setkey> <tags> <deps>
//	ROOTS <keys>
//	ACT <id> <points>
//	VERIFY <id> <excluded conjunctions>
//	END
//
// and its answers, one line per ACT and VERIFY:
//
//	PLAN <model> <act> OK calls=<key>=<id>+<id>;... sets=<key>=[<id>+<id>];... imports=<key>,...
//	PLAN <model> <act> ERR <error classes>
//	VER <model> <verify> OK | FAIL <issue>@<key>;...

func tagsString(ts []Point) string {
	if len(ts) == 0 {
		return "-"
	}
	ps := make([]string, 0, len(ts))
	for _, t := range ts {
		ps = append(ps, t.String())
	}
	sort.Strings(ps)
	return strings.Join(ps, ",")
}

func listString(xs []string) string {
	if len(xs) == 0 {
		return "-"
	}
	return strings.Join(xs, ",")
}

// Protocol renders the model and the requests about it.
func (m *Model) Protocol(acts []Activation, verify [][][]Point) string {
	var b strings.Builder
	fmt.Fprintf(&b, "MODEL %s\n", m.ID)
	for _, s := range m.Sets {
		fmt.Fprintf(&b, "SET %s\n", s)
	}
	for _, bd := range m.Binds {
		switch bd.Kind {
		case Plain:
			fmt.Fprintf(&b, "BIND %s %s %s %s\n", bd.ID, bd.Key, tagsString(bd.Tags), listString(bd.Deps))
		case Mutator:
			fmt.Fprintf(&b, "MUT %s %s %s %s\n", bd.ID, bd.Key, tagsString(bd.Tags), listString(bd.Deps))
		case SetElement:
			// every element has an implementation of its own
			fmt.Fprintf(&b, "SETEL %s %s %s %s %s\n", bd.ID, bd.ID, bd.Key, tagsString(bd.Tags), listString(bd.Deps))
		}
	}
	fmt.Fprintf(&b, "ROOTS %s\n", listString(m.Roots))
	for i, a := range acts {
		fmt.Fprintf(&b, "ACT a%d %s\n", i, a)
	}
	for i, ex := range verify {
		var conj []string
		for _, c := range ex {
			ps := make([]string, 0, len(c))
			for _, p := range c {
				ps = append(ps, p.String())
			}
			sort.Strings(ps)
			conj = append(conj, strings.Join(ps, "+"))
		}
		fmt.Fprintf(&b, "VERIFY v%d %s\n", i, listString(conj))
	}
	b.WriteString("END\n")
	return b.String()
}

// Case is one recorded answer of the upstream planner.
type Case struct {
	Model      *Model
	ActID      string
	Activation Activation
	// Upstream is "ERR" or the "OK calls=... sets=... imports=..." line.
	Upstream string
}

// Corpus is a recorded run of the oracle.
type Corpus struct {
	Header []string
	Models []*Model
	Cases  []Case
}

func parseList(s string) []string {
	if s == "-" {
		return nil
	}
	return strings.Split(s, ",")
}

func parsePoints(s string) ([]Point, error) {
	var out []Point
	for _, p := range parseList(s) {
		ax, v, ok := strings.Cut(p, ":")
		if !ok {
			return nil, fmt.Errorf("bad point %q", p)
		}
		out = append(out, Point{ax, v})
	}
	return out, nil
}

// ParseCorpus reads a corpus: comment lines, then "== INPUT" with the protocol text, then
// "== OUTPUT" with the oracle's answers.
func ParseCorpus(r io.Reader) (*Corpus, error) {
	c := &Corpus{}
	type pending struct {
		model *Model
		id    string
		act   Activation
	}
	var order []pending
	answers := map[string]string{}
	var cur *Model
	section := ""
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<16), 1<<24)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		fail := func(err error) (*Corpus, error) { return nil, fmt.Errorf("corpus line %d: %w", n, err) }
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#"):
			c.Header = append(c.Header, strings.TrimSpace(strings.TrimPrefix(line, "#")))
			continue
		case strings.HasPrefix(line, "== "):
			section = strings.TrimPrefix(line, "== ")
			continue
		}
		f := strings.Split(line, " ")
		switch section {
		case "INPUT":
			switch {
			case f[0] == "MODEL" && len(f) == 2:
				cur = &Model{ID: f[1], Axes: map[string][]string{}}
				c.Models = append(c.Models, cur)
			case cur == nil:
				return fail(fmt.Errorf("%s outside a model", f[0]))
			case f[0] == "SET" && len(f) == 2:
				cur.Sets = append(cur.Sets, f[1])
			case (f[0] == "BIND" || f[0] == "MUT") && len(f) == 5, f[0] == "SETEL" && len(f) == 6:
				b := Bind{ID: f[1], Key: f[2], Kind: Plain}
				rest := f[3:]
				switch f[0] {
				case "MUT":
					b.Kind = Mutator
				case "SETEL":
					if f[2] != f[1] {
						return fail(fmt.Errorf("element %s shares the implementation %s: not representable here", f[1], f[2]))
					}
					b.Kind, b.Key, rest = SetElement, f[3], f[4:]
				}
				tags, err := parsePoints(rest[0])
				if err != nil {
					return fail(err)
				}
				b.Tags, b.Deps = tags, parseList(rest[1])
				for _, t := range tags {
					if !contains(cur.Axes[t.Axis], t.Value) {
						cur.Axes[t.Axis] = append(cur.Axes[t.Axis], t.Value)
						sort.Strings(cur.Axes[t.Axis])
					}
				}
				cur.Binds = append(cur.Binds, b)
			case f[0] == "ROOTS" && len(f) == 2:
				cur.Roots = parseList(f[1])
			case f[0] == "ACT" && len(f) == 3:
				pts, err := parsePoints(f[2])
				if err != nil {
					return fail(err)
				}
				a := Activation{}
				for _, p := range pts {
					a[p.Axis] = p.Value
				}
				order = append(order, pending{cur, f[1], a})
			case f[0] == "VERIFY" && len(f) == 3:
				// answers of the upstream verifier are not conformance targets
			case f[0] == "END" && len(f) == 1:
				cur = nil
			default:
				return fail(fmt.Errorf("unexpected input line %q", line))
			}
		case "OUTPUT":
			switch f[0] {
			case "PLAN":
				parts := strings.SplitN(line, " ", 4)
				if len(parts) != 4 {
					return fail(fmt.Errorf("unexpected answer %q", line))
				}
				ans := parts[3]
				if strings.HasPrefix(ans, "ERR") {
					ans = "ERR"
				} else if !strings.HasPrefix(ans, "OK ") {
					return fail(fmt.Errorf("the oracle neither planned nor refused: %q", line))
				}
				answers[parts[1]+" "+parts[2]] = ans
			case "VER":
			default:
				return fail(fmt.Errorf("unexpected answer %q", line))
			}
		default:
			return fail(fmt.Errorf("line outside a section: %q", line))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for _, p := range order {
		ans, ok := answers[p.model.ID+" "+p.id]
		if !ok {
			return nil, fmt.Errorf("no answer for model %s activation %s", p.model.ID, p.id)
		}
		c.Cases = append(c.Cases, Case{Model: p.model, ActID: p.id, Activation: p.act, Upstream: ans})
	}
	return c, nil
}

// UpstreamView renders a solution the way the oracle prints an upstream plan, so the two can be
// compared as strings.
//
// Upstream turns a reached key without a binding into an import and still returns a plan; here
// that is a Missing issue. Every other issue corresponds to an upstream error.
func UpstreamView(m *Model, t *Translation, sol *solver.Solution) string {
	missing := map[int32]bool{}
	for _, is := range sol.Issues {
		if is.Kind != solver.Missing {
			return "ERR"
		}
		missing[is.Key] = true
	}
	var calls, sets, imports []string
	names := append([]string(nil), t.Keys...)
	sort.Strings(names)
	for _, name := range names {
		k := t.KeyIndex[name]
		switch {
		case missing[k]:
			imports = append(imports, name)
		case sol.Status[k] != solver.Bound:
		case t.Problem.IsSet[k]:
			ids := make([]string, 0, len(sol.Members[k]))
			for _, e := range sol.Members[k] {
				ids = append(ids, m.Binds[e].ID)
			}
			sort.Strings(ids)
			sets = append(sets, name+"=["+strings.Join(ids, "+")+"]")
		default:
			ids := []string{m.Binds[sol.Def[k]].ID}
			for _, mu := range sol.Mutators[k] {
				ids = append(ids, m.Binds[mu].ID)
			}
			sort.Strings(ids)
			calls = append(calls, name+"="+strings.Join(ids, "+"))
		}
	}
	sort.Strings(sets)
	return "OK calls=" + strings.Join(calls, ";") + " sets=" + strings.Join(sets, ";") + " imports=" + strings.Join(imports, ",")
}

// UpstreamModuleWideFailure reports whether upstream refuses to plan because of a set element or
// a mutator anywhere in the module whose axis has no choice. Upstream makes that check before it
// knows what the roots reach; this port makes it for reached keys only.
func UpstreamModuleWideFailure(m *Model, t *Translation, act solver.Activation) bool {
	for i, b := range m.Binds {
		if b.Kind == Plain {
			continue
		}
		if st, _ := solver.Eval(t.Problem.Bindings[i].Tags, act); st == solver.Undetermined {
			return true
		}
	}
	return false
}
