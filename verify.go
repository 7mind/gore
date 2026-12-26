package distage

import (
	"errors"
	"fmt"
	"strings"

	"github.com/7mind/gore/internal/solver"
)

type verifyConfig struct {
	roots       []Key
	exclusions  [][]Choice
	provided    map[Key]bool
	budget      int
	budgetSet   bool
	allowUnused bool
}

// VerifyOption configures [Injector.Verify].
type VerifyOption func(*verifyConfig)

// Roots names the components whose construction is verified. Verification needs at least one.
func Roots(keys ...Key) VerifyOption {
	return func(c *verifyConfig) { c.roots = append(c.roots, keys...) }
}

// Exclude forbids a combination of choices: activations that have all of them are not verified.
// Each use of the option forbids one combination, so
//
//	Exclude(Repo.Is("dummy"), World.Is("real"))
//
// forbids the dummy repository together with the real world, and leaves both choices permitted
// otherwise. To forbid a choice altogether, exclude it alone.
func Exclude(conjunction ...Choice) VerifyOption {
	return func(c *verifyConfig) { c.exclusions = append(c.exclusions, append([]Choice(nil), conjunction...)) }
}

// Provided names keys that the surroundings will supply when the module is used, in addition to
// what the parent locator of the injector has. A provided key that nothing binds is not missing.
func Provided(keys ...Key) VerifyOption {
	return func(c *verifyConfig) {
		for _, k := range keys {
			c.provided[k] = true
		}
	}
}

// Budget bounds the work of verification: the number of pairs of a key and a partial activation
// it examines. When the budget is exhausted the report is incomplete, which is not a success. The
// default suffices for modules of thousands of keys over tens of axes.
func Budget(pairs int) VerifyOption {
	return func(c *verifyConfig) { c.budget, c.budgetSet = pairs, true }
}

// AllowUnused keeps bindings that no permitted activation ever selects from failing verification.
// They are still listed in the report.
func AllowUnused() VerifyOption {
	return func(c *verifyConfig) { c.allowUnused = true }
}

// Failure is a defect of the dependency graph together with the activations under which it shows.
type Failure struct {
	// Issue is the defect, as planning reports it under the counterexample.
	Issue
	// Under is the part of the activation that causes the failure: it has a choice only on the
	// axes that matter. Every permitted activation that agrees with it fails.
	Under Activation
	// Counterexample is one complete activation, permitted by the exclusions, under which
	// planning the roots fails with this issue.
	Counterexample Activation
	// Regions counts the partial activations under which the defect was found. Under is the
	// first of them; when there are more, correcting the defect there can leave it elsewhere.
	Regions int
}

// String renders the failure over several lines.
func (f Failure) String() string {
	more := ""
	if f.Regions > 1 {
		more = fmt.Sprintf(" (and under %d more)", f.Regions-1)
	}
	return fmt.Sprintf("%s\n    under: %s%s\n    counterexample: %s", f.Issue, f.Under, more, f.Counterexample)
}

// Report is the outcome of [Injector.Verify].
type Report struct {
	// Invalid tells why verification could not run: mistakes in definitions, as [Module.Validate]
	// reports them, or unusable options. It is nil when verification ran.
	Invalid error
	// Failures lists the defects found, each once, with a counterexample.
	Failures []Failure
	// Unused lists the bindings that no permitted activation selects although they could apply:
	// a default that more specific bindings always override, or a binding whose condition never
	// holds where its key is needed. Bindings of keys the roots never need are not looked at;
	// weak elements, bindings whose condition the exclusions forbid, and bindings named in a
	// failure are left out. Unless AllowUnused was given, an unused binding makes the report fail.
	Unused []Binding
	// Incomplete is set when the budget was exhausted. Nothing is proved then, whatever the
	// other fields say.
	Incomplete bool
	// Examined is the number of pairs of a key and a partial activation that were examined.
	Examined int

	unusedAllowed bool
}

// OK reports whether every permitted activation gives a valid plan for the roots: verification
// ran to the end, found no failure and, unless AllowUnused was given, no unused binding.
func (r *Report) OK() bool {
	return r.Invalid == nil && !r.Incomplete && len(r.Failures) == 0 && (r.unusedAllowed || len(r.Unused) == 0)
}

// Err returns nil when the report is OK, the definition errors when verification could not run,
// and otherwise a [VerificationError] that carries the report.
func (r *Report) Err() error {
	switch {
	case r.OK():
		return nil
	case r.Invalid != nil:
		return r.Invalid
	}
	return &VerificationError{Report: r}
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// String renders the report: a verdict line, then every failure and every unused binding.
func (r *Report) String() string {
	var s strings.Builder
	switch {
	case r.Invalid != nil:
		return "verification did not run: " + r.Invalid.Error()
	case r.Incomplete:
		fmt.Fprintf(&s, "verification is incomplete: the budget was exhausted after %d pairs of a key and a partial activation; nothing is proved", r.Examined)
	case r.OK():
		fmt.Fprintf(&s, "verification passed: every permitted activation gives a plan (%d pairs of a key and a partial activation examined)", r.Examined)
	default:
		fmt.Fprintf(&s, "verification failed: %s, %s", plural(len(r.Failures), "failure"), plural(len(r.Unused), "unused binding"))
	}
	for _, f := range r.Failures {
		s.WriteString("\n\n" + f.String())
	}
	if len(r.Unused) > 0 {
		s.WriteString("\n\nnever selected under any permitted activation:")
		for _, b := range r.Unused {
			s.WriteString("\n    " + b.String())
		}
	}
	return s.String()
}

// VerificationError is the error of a report that is not OK.
type VerificationError struct {
	Report *Report
}

func (e *VerificationError) Error() string { return e.Report.String() }

// Verify decides, without constructing anything, whether the module gives a valid plan for the
// roots under every activation: under every combination of choices of the axes that the bindings
// mention, minus the combinations that Exclude forbids. The choices of an axis are those of its
// declaration, whether or not a binding mentions them.
//
// Verification does not try the activations one by one. It follows the roots through the
// bindings and keeps, for every key, the partial activations under which the key is needed, so
// its cost depends on how the conditions of the bindings interact and not on the number of
// activations. See docs/activation-semantics.md.
//
// A failure comes with a counterexample: a complete activation under which [Injector.Plan] fails
// in the way the failure says. A key that the module does not bind is missing unless the parent
// locator of the injector has it or Provided names it.
//
// Verify concerns complete activations. Planning under an activation that leaves an axis open can
// fail where every completion succeeds, because a decision may depend on the open axis.
func (inj *Injector) Verify(m Module, options ...VerifyOption) *Report {
	cfg := &verifyConfig{provided: map[Key]bool{}}
	for _, o := range options {
		o(cfg)
	}
	report := &Report{unusedAllowed: cfg.allowUnused}

	space := newAxisSpace()
	errs := m.definitionErrors(space)
	for _, conj := range cfg.exclusions {
		space.add(conj)
	}
	errs = append(errs, space.errs...)
	for i, conj := range cfg.exclusions {
		switch err := checkChoices(conj); {
		case len(conj) == 0:
			errs = append(errs, fmt.Errorf("Exclude %d has no choices: it would forbid every activation", i))
		case err != nil:
			errs = append(errs, fmt.Errorf("Exclude %d: %w", i, err))
		}
	}
	if len(cfg.roots) == 0 {
		errs = append(errs, errors.New("Verify needs at least one root: use the Roots option"))
	}
	for i, r := range cfg.roots {
		if err := keyError(r); err != nil {
			errs = append(errs, fmt.Errorf("root %d: %w", i, err))
		}
	}
	if cfg.budgetSet && cfg.budget <= 0 {
		errs = append(errs, fmt.Errorf("Budget must be positive, got %d", cfg.budget))
	}
	if len(errs) > 0 {
		report.Invalid = errors.Join(errs...)
		return report
	}

	outside := inj.outside()
	cm, err := compile(m, cfg.roots, space, func(k Key) bool { return cfg.provided[k] || (outside != nil && outside(k)) })
	if err != nil {
		report.Invalid = err
		return report
	}
	opts := solver.VerifyOptions{Budget: cfg.budget}
	for _, conj := range cfg.exclusions {
		opts.Excluded = append(opts.Excluded, cm.points(uniqueChoices(conj)))
	}
	verdict, err := cm.c.Verify(opts)
	if err != nil {
		report.Invalid = fmt.Errorf("distage: internal error: %w", err)
		return report
	}
	report.Incomplete, report.Examined = verdict.Incomplete, verdict.Examined

	named := map[int32]bool{} // bindings that a failure names
	for _, f := range verdict.Findings {
		for _, b := range f.Bindings {
			named[b] = true
		}
		report.Failures = append(report.Failures, Failure{
			Issue:          cm.counterexampleIssue(f),
			Under:          cm.activationOf(f.Cube),
			Counterexample: cm.activationOf(f.Example),
			Regions:        f.Regions,
		})
	}
	// One module can serve several subcontexts, and then a binding is in the problem several
	// times: it is unused if it is selected in none of them.
	used := map[*Binding]bool{}
	for b, yes := range verdict.Used {
		if yes {
			used[cm.bindings[b]] = true
		}
	}
	listed := map[*Binding]bool{}
	for _, b := range verdict.Unused {
		if binding := cm.bindings[b]; !named[b] && !used[binding] && !listed[binding] {
			listed[binding] = true
			report.Unused = append(report.Unused, binding.view())
		}
	}
	return report
}

// counterexampleIssue plans under the example of a finding and returns the issue as planning
// reports it there, with the path from a root and the bindings concerned.
func (cm *compiledModule) counterexampleIssue(f solver.Finding) Issue {
	sol, err := cm.c.Solve(f.Example)
	if err == nil {
		same := func(a, b []int32) bool {
			if len(a) != len(b) {
				return false
			}
			for i := range a {
				if a[i] != b[i] {
					return false
				}
			}
			return true
		}
		var cycle *solver.Issue
		for i, is := range sol.Issues {
			switch {
			case is.Kind != f.Kind:
			case is.Kind == solver.Cycle:
				// planning may close the same circle at another key, or meet another circle first
				if cycle == nil {
					cycle = &sol.Issues[i]
				}
			case is.Key == f.Key && same(is.Bindings, f.Bindings):
				return cm.issue(sol, is)
			}
		}
		if cycle != nil {
			return cm.issue(sol, *cycle)
		}
	}
	// not reached if the verifier is right; say what it found, without a path
	sol = &solver.Solution{Parent: make([]int32, len(cm.keys)), Def: make([]int32, len(cm.keys)), Mutators: make([][]int32, len(cm.keys)), Members: make([][]int32, len(cm.keys))}
	for i := range sol.Parent {
		sol.Parent[i], sol.Def[i] = solver.None, solver.None
	}
	return cm.issue(sol, f.Issue)
}
