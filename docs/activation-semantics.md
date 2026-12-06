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
| satisfied | a member |
| contradicted | not a member |
| undetermined | planning fails |

A mutator is applied to the selected definition of its key under the same table: applied, dropped,
or planning fails. Mutators are applied in the order in which they were declared, elements are
listed in that order too. A mutator whose key has no selected definition is an error.

## Reachability

Resolution starts at the roots. The dependencies of a key are those of its selected definition, of
its applied mutators and of its member elements; only keys reached this way are resolved. A
conflict, an undetermined element or a missing binding on a key that is not reached is not an error
and is not looked at.

Planning does not stop at the first failure: a failed key is recorded, its dependencies are not
followed, and everything reached through other bindings is still resolved.

If the selected bindings depend on each other in a circle, planning fails and reports the circle.

## Unbound keys

A reached key without a selectable definition is resolved in this order:

1. if it has a **fallback** key, that key stands in for it. A subcontext is planned as a nested
   scope whose keys fall back to the keys of the enclosing scope;
2. else, if it is **provided** from outside (a parent locator has it, or the caller declared it), it
   is an import;
3. else planning fails with a missing binding, and the error carries the path from a root.

## Partial activations

Planning under a partial activation is legitimate, and two facts about it hold. They are checked by
`TestCompletionsPreserveASuccessfulPlan`.

- Completing an activation under which planning succeeded never gives a key another binding and
  never reaches a new key. The only possible change: a definition that was selected by rule 2 while
  undetermined becomes contradicted, and its key becomes unbound.
- So when no selected definition is undetermined, the plan is the plan of every completion. The
  planner reports the definitions it selected while undetermined.

"Planning succeeds under every complete activation" and "planning succeeds under this partial
activation" are different properties and neither implies the other. The verifier checks the first.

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
and mutators, and no cycles. The corpus says nothing about cycles, subcontexts, modules with
elements that share an implementation, or mutators of a key that can lose its definition: the port
defines those differently or upstream handles them by other means.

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

`internal/conformance/oracle/verifier-repro.in` and `.out` record four small modules on which the
upstream `PlanVerifier` and the upstream planner disagree; they motivate the verifier of this port
and are discussed with it.
