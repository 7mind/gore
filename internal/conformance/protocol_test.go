package conformance

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// What Protocol writes, ParseCorpus reads back: the same models and the same activations.
func TestProtocolRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	var in, out strings.Builder
	var models []*Model
	var acts [][]Activation
	for i := 0; i < 200; i++ {
		m := Generate(r, fmt.Sprintf("m%d", i), GenOptions{Sets: true, Mutators: true, MaxKeys: 8, MaxAxes: 4})
		as := m.Activations(true)
		models, acts = append(models, m), append(acts, as)
		in.WriteString(m.Protocol(as, nil))
		for j := range as {
			if j%2 == 0 {
				fmt.Fprintf(&out, "PLAN %s a%d ERR ConflictResolutionFailed\n", m.ID, j)
			} else {
				fmt.Fprintf(&out, "PLAN %s a%d OK calls= sets= imports=\n", m.ID, j)
			}
		}
	}
	c, err := ParseCorpus(strings.NewReader("# a header\n== INPUT\n" + in.String() + "== OUTPUT\n" + out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Models) != len(models) || !reflect.DeepEqual(c.Header, []string{"a header"}) {
		t.Fatalf("models %d, header %v", len(c.Models), c.Header)
	}
	n := 0
	for i, m := range models {
		got := c.Models[i]
		// an axis is known to the parser only through the tags that mention it, which is all a generated model declares
		if got.ID != m.ID || !reflect.DeepEqual(got.Axes, m.Axes) || !reflect.DeepEqual(got.Sets, m.Sets) ||
			!reflect.DeepEqual(got.Roots, m.Roots) || len(got.Binds) != len(m.Binds) {
			t.Fatalf("model %s read back differently:\n%+v\n%+v", m.ID, got, m)
		}
		for j, b := range m.Binds {
			g := got.Binds[j]
			if g.ID != b.ID || g.Kind != b.Kind || g.Key != b.Key || tagsString(g.Tags) != tagsString(b.Tags) || listString(g.Deps) != listString(b.Deps) {
				t.Fatalf("model %s binding %s read back as %+v", m.ID, b.ID, g)
			}
		}
		for j, a := range acts[i] {
			cs := c.Cases[n]
			n++
			want := "OK calls= sets= imports="
			if j%2 == 0 {
				want = "ERR"
			}
			if cs.Model != got || cs.Activation.String() != a.String() || cs.Upstream != want {
				t.Fatalf("case %d of model %s read back as %+v", j, m.ID, cs)
			}
		}
	}
	if n != len(c.Cases) {
		t.Fatalf("%d cases expected, %d parsed", n, len(c.Cases))
	}
}

func TestParseCorpusRejectsWhatItCannotRepresent(t *testing.T) {
	bad := map[string]string{
		"answer missing":          "== INPUT\nMODEL m\nROOTS k\nACT a0 -\nEND\n== OUTPUT\n",
		"shared implementation":   "== INPUT\nMODEL m\nSET s\nSETEL e1 other s - -\nEND\n== OUTPUT\n",
		"line outside a section":  "MODEL m\n",
		"binding outside a model": "== INPUT\nBIND b k - -\n",
		"oracle threw":            "== INPUT\nMODEL m\nROOTS k\nACT a0 -\nEND\n== OUTPUT\nPLAN m a0 THROW RuntimeException\n",
		"malformed point":         "== INPUT\nMODEL m\nBIND b k novalue -\nEND\n== OUTPUT\n",
	}
	for name, text := range bad {
		if _, err := ParseCorpus(strings.NewReader(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
