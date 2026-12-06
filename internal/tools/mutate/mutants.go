package main

// The fixed list of mutants. A mutant belongs here when it changes behaviour that a specification
// states: an equivalent change (one that only costs time, say) would survive by right.

var solverTests = []string{"./internal/solver/", "./internal/conformance/corpus/"}

var mutants = []Mutant{
	// ---- the selection rule (docs/activation-semantics.md) ----
	{
		Name:  "rule: a sole candidate is taken only when satisfied",
		File:  "internal/solver/solve.go",
		Old:   "\t\tr.def = valid[0]\n",
		New:   "\t\tif sole == Satisfied {\n\t\t\tr.def = valid[0]\n\t\t}\n",
		Tests: solverTests,
	},
	{
		Name:  "rule: the most specific candidate need not be satisfied",
		File:  "internal/solver/solve.go",
		Old:   "\t\t\tif st, _ := Eval(p.Bindings[cand].Tags, act); st != Satisfied {\n\t\t\t\tcontinue\n\t\t\t}\n",
		New:   "",
		Tests: solverTests,
	},
	{
		Name:  "rule: equal tag sets count as included",
		File:  "internal/solver/problem.go",
		Old:   "\tif len(a) >= len(b) {\n\t\treturn false\n\t}\n\tfor _, x := range a {",
		New:   "\tif len(a) > len(b) {\n\t\treturn false\n\t}\n\tfor _, x := range a {",
		Tests: solverTests,
	},
	{
		Name:  "rule: more tags win, inclusion is not required",
		File:  "internal/solver/solve.go",
		Old:   "if other != cand && !strictSubset(p.Bindings[other].Tags, p.Bindings[cand].Tags) {",
		New:   "if other != cand && len(p.Bindings[other].Tags) >= len(p.Bindings[cand].Tags) {",
		Tests: solverTests,
	},
	{
		Name:  "rule: a contradicted binding stays a candidate",
		File:  "internal/solver/solve.go",
		Old:   "\t\tif st == Contradicted {\n\t\t\tcontinue\n\t\t}\n\t\tif st == Undetermined && splitMode {",
		New:   "\t\tif st == Undetermined && splitMode {",
		Tests: solverTests,
	},
	{
		Name:  "rule: another choice of the axis does not contradict",
		File:  "internal/solver/problem.go",
		Old:   "\t\tdefault:\n\t\t\treturn Contradicted, None\n",
		New:   "\t\tdefault:\n",
		Tests: solverTests,
	},
	// ---- sets and mutators ----
	{
		Name:  "sets: an element on an unset axis becomes a member",
		File:  "internal/solver/solve.go",
		Old:   "\t\t\t\tr.issues = append(r.issues, Issue{Kind: UndeterminedElement, Key: key, Bindings: []int32{e}, Axis: axis})\n",
		New:   "\t\t\t\tr.members, _ = append(r.members, e), axis\n",
		Tests: solverTests,
	},
	{
		Name:  "sets: a contradicted element stays a member",
		File:  "internal/solver/solve.go",
		Old:   "\t\t\tswitch st, axis := Eval(p.Bindings[e].Tags, act); st {\n\t\t\tcase Satisfied:\n",
		New:   "\t\t\tswitch st, axis := Eval(p.Bindings[e].Tags, act); st {\n\t\t\tcase Satisfied, Contradicted:\n",
		Tests: solverTests,
	},
	{
		Name:  "mutators: a mutator on an unset axis is dropped silently",
		File:  "internal/solver/solve.go",
		Old:   "\t\t\tr.issues = append(r.issues, Issue{Kind: UndeterminedMutator, Key: key, Bindings: []int32{m}, Axis: axis})\n",
		New:   "\t\t\t_ = axis\n",
		Tests: solverTests,
	},
	{
		Name:  "mutators: a contradicted mutator is applied",
		File:  "internal/solver/solve.go",
		Old:   "\t\tswitch st, axis := Eval(p.Bindings[m].Tags, act); st {\n\t\tcase Satisfied:\n",
		New:   "\t\tswitch st, axis := Eval(p.Bindings[m].Tags, act); st {\n\t\tcase Satisfied, Contradicted:\n",
		Tests: solverTests,
	},
	{
		Name:  "mutators: a mutator without a definition is accepted",
		File:  "internal/solver/solve.go",
		Old:   "\tcase r.def == None && !conflict && len(r.mutators) > 0 && len(r.issues) == 0:\n",
		New:   "\tcase false:\n",
		Tests: solverTests,
	},
	// ---- reachability ----
	{
		Name:  "reach: dependencies of mutators are not followed",
		File:  "internal/solver/solve.go",
		Old:   "\t\tfor _, m := range r.mutators {\n\t\t\tfor _, d := range p.Bindings[m].Deps {\n\t\t\t\tvisit(d)\n\t\t\t}\n\t\t}\n",
		New:   "",
		Tests: solverTests,
	},
	{
		Name:  "reach: dependencies of set members are not followed",
		File:  "internal/solver/solve.go",
		Old:   "\t\tfor _, e := range r.members {\n\t\t\tfor _, d := range p.Bindings[e].Deps {\n\t\t\t\tvisit(d)\n\t\t\t}\n\t\t}\n",
		New:   "",
		Tests: solverTests,
	},
	{
		Name:  "reach: a fallback key is ignored",
		File:  "internal/solver/solve.go",
		Old:   "\t\tcase p.Fallback[key] != None:\n\t\t\tr.status = Delegated\n",
		New:   "\t\tcase false:\n\t\t\tr.status = Delegated\n",
		Tests: solverTests,
	},
	{
		Name:  "reach: a provided key counts as missing",
		File:  "internal/solver/solve.go",
		Old:   "\t\tcase p.Provided[key]:\n\t\t\tr.status = Imported\n",
		New:   "\t\tcase false:\n\t\t\tr.status = Imported\n",
		Tests: solverTests,
	},
	{
		Name:  "reach: an unbound key is accepted",
		File:  "internal/solver/solve.go",
		Old:   "\t\tdefault:\n\t\t\tr.issues = append(r.issues, Issue{Kind: Missing, Key: key, Axis: None})\n",
		New:   "\t\tdefault:\n\t\t\tr.status = Imported\n",
		Tests: solverTests,
	},
	{
		Name:  "reach: a cycle is not reported",
		File:  "internal/solver/solve.go",
		Old:   "\t\t\t\t\ts.Issues = append(s.Issues, Issue{Kind: Cycle, Key: key, Axis: None, Cycle: append([]int32(nil), stack[i:]...)})\n",
		New:   "\t\t\t\t\t_ = i\n",
		Tests: solverTests,
	},
	{
		Name:  "order: a key is listed before its dependencies",
		File:  "internal/solver/solve.go",
		Old:   "\t\tc.dependencies(key, &r, func(dep int32) { visit(dep, key) })\n\n\t\tstack = stack[:len(stack)-1]\n\t\tcolour[key] = black\n\t\tif r.status != Failed {\n\t\t\ts.Order = append(s.Order, key)\n\t\t}\n",
		New:   "\t\tif r.status != Failed {\n\t\t\ts.Order = append(s.Order, key)\n\t\t}\n\t\tc.dependencies(key, &r, func(dep int32) { visit(dep, key) })\n\n\t\tstack = stack[:len(stack)-1]\n\t\tcolour[key] = black\n",
		Tests: solverTests,
	},
	{
		Name:  "report: a definition selected on an unset axis is not reported",
		File:  "internal/solver/solve.go",
		Old:   "\t\tr.undetermined = sole == Undetermined\n",
		New:   "\t\tr.undetermined = sole == Undetermined && false\n",
		Tests: solverTests,
	},
	{
		Name:  "compile: two tags on one axis are accepted",
		File:  "internal/solver/problem.go",
		Old:   "\t\t\tcase seen[t.Axis]:\n\t\t\t\tbad(\"binding %d has two tags on axis %d\", i, t.Axis)\n",
		New:   "",
		Tests: solverTests,
	},
}
