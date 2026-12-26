# Activation semantics

This is the specification of how a plan is chosen from a module. It is implemented in
`internal/solver` and nowhere else. The Scala implementation of distage is the authority; the
section "Conformance" says how far the agreement has been checked, and "Differences from upstream"
lists every place where this port decides otherwise on purpose.

## Terms

An **axis** has a name and a finite list of **choices**, declared with the axis. An **activation**
gives a choice to some axes; it is **complete** when it gives one to every axis and **partial**
otherwise. A binding carries **tags**: a conjunction of choices, at most one per axis.

Under an activation the tags of a binding are in one of three states:

| State | Meaning |
| --- | --- |
| contradicted | the axis of some tag has another choice |
| satisfied | the axis of every tag has that tag's choice |
| undetermined | nothing contradicts, and the axis of some tag has no choice |

An untagged binding is always satisfied. Under a complete activation nothing is undetermined.

## Selecting the definition of a key

Take the definitions of the key and drop the contradicted ones.

1. None is left: the key is **unbound** (see "Unbound keys").
2. One is left: it is selected, even when it is undetermined.
3. Several are left: a binding is selected if its tags strictly include the tags of every other
   remaining binding **and** it is satisfied. Otherwise the bindings **conflict** and planning fails.

Consequences, each with a module that upstream tests use:

| Bindings of the key | Activation | Outcome | Rule |
| --- | --- | --- | --- |
| untagged; `repo:prod` | `repo:prod` | the tagged one | 3 |
| untagged; `repo:prod` | `repo:dummy` | the untagged one | 2 |
| untagged; `repo:prod` | none | conflict: the tagged one is not satisfied | 3 |
| `repo:prod, mode:prod` only | none, or one of the two | that binding | 2 |
| `mode:test`; `mode:prod`; `mode:prod, style:caps` | `mode:prod, style:caps` | the third | 3 |
| the same | `style:normal` | conflict: no binding includes the others | 3 |
| `a:1`; `a:2`; `b:1`; `b:2` | `a:2, b:2` | conflict: two satisfied bindings, neither includes the other | 3 |
| two untagged bindings | any | conflict | 3 |

Counting tags is not this rule: `{a:1, b:1}` does not beat `{c:1}`. Filtering by the activation and
expecting one survivor is not this rule either: it loses the default beside a more specific binding.

## Sets and mutators

A set key is always bound. Each of its element bindings is examined on its own:

| State of the element | Outcome |
| --- | --- |
| satisfied | a member, subject to the weak reference rule below |
| contradicted | not a member |
| undetermined | planning fails |

A mutator is applied to the selected definition of its key under the same table: applied, dropped,
or planning fails. Mutators are applied in the order in which they were declared, elements are
listed in that order too. A mutator whose key has no selected definition is an error.

## Reachability

Resolution starts at the roots. The dependencies of a key are those of its selected definition, of
its applied mutators and of its strong member elements; only keys reached this way are resolved. A
conflict, an undetermined element or a missing binding on a key that is not reached is not an error
and is not looked at.

Planning does not stop at the first failure: a failed key is recorded, its dependencies are not
followed, and everything reached through other bindings is still resolved.

`Many[T]().Weak(key)` is a weak reference. It never makes `key` reachable. Once all strong paths
have been followed, the element is a member if its condition holds and its target is reached and
bound in this scope. An import, a fallback to an enclosing scope and a caller-supplied local are
not bindings here. A missing or ambiguous target that only weak references mention is harmless.
An unset axis of the element itself is still an error on a reached set.

Each retained reference then acts like `Ref(key)`: it orders the set after the target, takes the
same instance after modifications and keeps its position among the elements. If the selected
bindings depend on each other in a circle, including through retained references, planning fails
and reports the circle.

## Unbound keys

A reached key without a selectable definition is resolved in this order:

1. if it has a **fallback** key, that key stands in for it. A subcontext is planned as a nested
   scope whose keys fall back to the keys of the enclosing scope;
2. else, if it is **provided** from outside (a parent locator has it, or the caller declared it), it
   is an import;
3. else planning fails with a missing binding, and the error carries the path from a root.

## Subcontexts

The binding of a subcontext carries a module of its own. That module is planned with the module
around it, under the same activation, as a **scope**: a second set of keys with the same rules.

- The binding of the subcontext depends on what a run needs in the end: the dependencies of its
  extractor, or the key of its result.
- A key of the scope is resolved among the bindings of the module of the subcontext.
- A key of the scope without a binding there **falls back** to the same key of the enclosing scope.
  Whatever is reached that way is a dependency of the subcontext in the enclosing module: it is
  constructed once, before the subcontext, and shared by all runs.
- Two kinds of key do not fall back. A **local dependency** is supplied by the caller of every run
  and is never looked for outside. The **key of the subcontext itself** is available inside, so a
  component of a run can start further runs; otherwise the subcontext would depend on itself.

Scopes nest. Verification needs nothing more: a fallback is an edge like any other, so failures
inside a subcontext, unused bindings there and cycles through it are found by the same pass. A
module that serves several subcontexts is a scope in each of them; a binding of it is unused only
if none of them selects it.

The six tests of upstream's `SubcontextTest` that do not concern effect types are transcribed in
`subcontext_test.go`. The recorded corpus does not cover subcontexts.

## Partial activations

Planning under a partial activation is legitimate, and two facts about it hold. They are checked by
`TestCompletionsPreserveASuccessfulPlan`.

- Completing an activation under which planning succeeded never gives a key another binding and
  never reaches a new key. The only possible change: a definition that was selected by rule 2 while
  undetermined becomes contradicted, and its key becomes unbound. A weak reference to a
  target that loses its binding no longer contributes a member.
- So when no selected definition is undetermined, the plan is the plan of every completion. The
  planner reports the definitions it selected while undetermined.

"Planning succeeds under every complete activation" and "planning succeeds under this partial
activation" are different properties and neither implies the other. The verifier checks the first.

## Verification

Verification answers one question without constructing anything: does planning the roots succeed
under **every permitted complete activation**? The activations are all combinations of the declared
choices of the axes that the bindings and the exclusions mention. An **exclusion** is a conjunction
of choices; a complete activation that has all the choices of some exclusion is not permitted.

The verdict is exact. It is the verdict of planning under each permitted complete activation in
turn, and `TestVerifyAgreesWithExhaustivePlanning` compares the two on random problems, with
cycles, exclusions, provided keys and fallbacks.

### Method

The activations are not enumerated. For every key the verifier keeps the **partial** activations
under which planning reaches the key, starting with the empty one for the roots. To examine a key
under a partial activation it applies the selection rule; when the tags of some binding of the key
are undetermined, it examines the key under each choice of that axis instead. Otherwise the outcome
is the same for every completion, and the dependencies of what was selected are reached under the
same partial activation. A partial activation that a more general one of the same key covers is
dropped, and keys are taken in dependency order so that the general ones arrive first. A partial
activation is thus refined only on the axes that the bindings on the way actually test.

Exclusions need care in one place. A partial activation is skipped when one exclusion forbids all
its completions. Several exclusions can forbid all of them only together; that is found by looking
for a permitted completion before anything is concluded, and without one nothing is concluded:
neither a failure nor that the dependencies are reached.

For a weak element the verifier intersects the regions where the set is reached and the element's
condition holds with those where a strong path binds the target. An edge exists only in such an
intersection with a permitted completion. Reaching both keys under different activations does not
suffice. Each attempted intersection counts against the budget.

A cycle in the union of all possible dependencies is a failure only if one activation selects all
its edges. After the pass above, the keys that can depend on each other at all are searched depth
first under the partial activations that reach them, refining as before; a key met again on the
current path closes a cycle under the activation at hand.

The work is counted in pairs of a key and a partial activation. A module can be built on which
their number explodes, so there is a budget; when it is exhausted the verdict is **incomplete**,
which is not a success.

### What is reported

- Every distinct **failure** once: a missing binding, a conflict, a modification of a key that
  nothing makes, or a cycle. It comes with the partial activation under which it was first found,
  the number of partial activations under which it was found, and a **counterexample**: one
  permitted complete activation under which planning fails that way.
- The bindings that are **never selected although they could be**: the key is reached under some
  permitted activation, some permitted activation satisfies the tags of the binding, and no
  permitted activation selects it. Typical cases are a default beside bindings for every choice of
  an axis, and a binding whose tags never hold where its key is needed. A binding whose tags the
  exclusions forbid is not reported, and neither are the bindings of keys that the roots never
  reach. Weak elements are optional and never listed as unused. By default an unused binding
  fails verification.

### The upstream verifier

Upstream's `PlanVerifier` checks axes one at a time and takes the choices of an axis from the tags
it sees. `internal/conformance/oracle/verifier-repro.in` and `.out` record its answers and the
answers of the upstream planner for four small modules (distage-core 1.2.25, no exclusions):

| Module | Upstream verifier | Upstream planner |
| --- | --- | --- |
| `k` under `{x0:v1, x2:v1}` and under `{x0:v0}` | passes | under `x0:v1, x2:v0` the key is left unbound |
| `k` under `{x0:v1, x1:v0}` and under `{x0:v0, x1:v1}` | passes | unbound under `x0:v0, x1:v0` and `x0:v1, x1:v1` |
| `k` untagged and under `{repo:prod}`; `dummy` occurs nowhere | fails: the default is shadowed | under `repo:dummy` the default is selected |
| the same, with `repo:dummy` on a binding of an unrelated key | passes | the same |

In 3,000 random modules of the kind the corpus uses, the upstream verifier passed 14 in which the
upstream planner leaves a reached key unbound under some complete activation, and failed 178 that
plan under every complete activation. That comparison was made once, with the prototype of this
verifier, and is not part of the test suite. The transcribed expectations of upstream's
`PlanVerifierTest` are in `TestUpstreamVerifierExpectations`, with the upstream verdict beside each.

## Conformance

`internal/conformance/corpus/distage-1.2.25.txt.gz` holds 56,459 questions and the answers of
`io.7mind.izumi:distage-core_2.13:1.2.25`: 4,000 random modules, each planned under every partial
activation of its axes (39,184 of the questions use a partial activation). `TestSolverMatchesUpstream`
replays them without a JVM:

| | Cases |
| --- | --- |
| same verdict, same definition per key, same mutators, same set members, same unbound keys | 52,885 |
| upstream refuses for the module-wide reason below, this port plans | 3,574 |
| any other difference | 0 |

The modules have up to 10 keys and 4 axes of 2 or 3 choices; they contain definitions, set elements
and mutators, and no cycles. The corpus says nothing about weak references, cycles, subcontexts,
modules with elements that share an implementation, or mutators of a key that can lose its
definition. Weak references are checked separately in `weak_test.go` and in the comparison with
exhaustive planning.

In the 3,574 cases the corpus cannot show whether upstream would also have failed for a reason this
port agrees with; the refusal hides it.

To record again (needs scala-cli and, the first time, the network):

```sh
nix develop -c go run ./internal/conformance/cmd/record
```

The file states the artifact, the seed and the digest of the driver `oracle/oracle.scala`.

## Differences from upstream

| | Upstream | Here | Reason |
| --- | --- | --- | --- |
| 1 | A set element or a mutator on an unset axis fails planning wherever it is in the module | Only when its key is reached | A module should not fail on a branch the roots do not use |
| 2 | An unbound key becomes an import; the failure comes at provisioning | A planning error, unless the key is provided or has a fallback | The planner knows the parent locator |
| 3 | Two set elements with one implementation are one element; if both are active, planning fails | Every element binding is an element | Go functions cannot be compared, so bindings are identified by their definition |
| 4 | Mutators are applied in an unspecified order | In declaration order | Determinism |
| 5 | A mutator without a definition is planned into a degenerate chain | A planning error | The upstream result refers to itself |
| 6 | Cycles are resolved with proxies | A planning error | Go has no runtime proxies |
| 7 | The choices of an axis are those that tags mention | Declared with the axis | A choice nobody mentions is still a configuration |
| 8 | The verifier checks each axis on its own | Exact: the verdict of planning under every permitted complete activation | The first two modules of the table under "The upstream verifier" |
| 9 | A shadowed binding is a verification failure; so is a binding on an axis that is not saturated | One notion: a binding that is never selected although it could be | Both upstream checks approximate it |
