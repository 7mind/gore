package corpus

import (
	"testing"

	"github.com/7mind/gore/internal/conformance"
)

// TestSolverMatchesUpstream replays every recorded question against internal/solver.
//
// A case counts as agreeing when the solver's answer, printed the way the oracle prints an upstream
// plan, equals the recorded line. The one designed exception is counted separately and must be the
// only kind of difference: upstream refuses a module that has a set element or a mutator on an
// unset axis anywhere, this port only when the key is reached.
func TestSolverMatchesUpstream(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range c.Header {
		t.Log(h)
	}
	translations := map[*conformance.Model]*conformance.Translation{}
	var agree, moduleWide, partial, upstreamErr, mismatches int
	for _, cs := range c.Cases {
		tr := translations[cs.Model]
		if tr == nil {
			if tr, err = cs.Model.Translate(); err != nil {
				t.Fatalf("model %s: %v", cs.Model.ID, err)
			}
			translations[cs.Model] = tr
		}
		act, err := tr.Activation(cs.Activation)
		if err != nil {
			t.Fatalf("model %s %s: %v", cs.Model.ID, cs.ActID, err)
		}
		if !act.Complete() {
			partial++
		}
		if cs.Upstream == "ERR" {
			upstreamErr++
		}
		sol, err := tr.Compiled.Solve(act)
		if err != nil {
			t.Fatalf("model %s %s: %v", cs.Model.ID, cs.ActID, err)
		}
		got := conformance.UpstreamView(cs.Model, tr, sol)
		switch {
		case got == cs.Upstream:
			agree++
		case cs.Upstream == "ERR" && conformance.UpstreamModuleWideFailure(cs.Model, tr, act):
			moduleWide++
		default:
			mismatches++
			if mismatches <= 5 {
				t.Errorf("model %s under {%s}\n  upstream: %s\n  here:     %s\n%s", cs.Model.ID, cs.Activation, cs.Upstream, got, cs.Model.Protocol(nil, nil))
			}
		}
	}
	t.Logf("%d cases of %d models (%d under a partial activation, upstream refuses %d): %d agree, %d differ only by upstream's module-wide check, %d mismatches",
		len(c.Cases), len(c.Models), partial, upstreamErr, agree, moduleWide, mismatches)
	if mismatches > 0 {
		t.Fatalf("%d mismatches with upstream", mismatches)
	}
	if len(c.Cases) < 50000 {
		t.Fatalf("the corpus has only %d cases; was it truncated?", len(c.Cases))
	}
}
