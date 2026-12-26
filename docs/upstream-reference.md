# Upstream references

The Scala implementation is the authority for planning semantics. This file pins what was read and
what the conformance corpus was recorded against.

| Project | Revision | Date | Used for |
| --- | --- | --- | --- |
| [7mind/izumi](https://github.com/7mind/izumi), branch `develop` | `27fc6cf79369bbf5250b7c84c34304b51b33a75a` | 2026-11-23 | reading of sources and tests |
| 7mind/izumi, tag `v1.2.25` | `054d536d9d55e2c588ad33fb08d576b64adb3e46` | 2026-04-05 | released artifact `io.7mind.izumi:distage-core_2.13:1.2.25`, the oracle of the corpus |
| [PlayQ/dics](https://github.com/PlayQ/dics) | `1968461fbf87cfd5c0b5cf6616cbf68e3f9705fe` | 2026-11-11 | precedent for factories and for planning against a parent locator |
| [7mind/izumi-chibi-py](https://github.com/7mind/izumi-chibi-py) | `01462a2a6d18a18aca023a064a74594f4c9f3a3a` | 2025-11-06 | precedent only; its axis resolution is a filter |
| [7mind/izumi-chibi-ts](https://github.com/7mind/izumi-chibi-ts) | `394e24fa36ea7dab2dbc28319bdf35e823702652` | 2026-08-17 | precedent only; its axis resolution counts tags |

The directories `distage/distage-core/src/main/scala/izumi/distage/planning/solver` of `v1.2.25` and
of `develop` at the revision above differ only in imports and `@nowarn` annotations, so the
released artifact has the semantics that were read.

## Sources read in izumi

Paths are relative to the repository root.

| Subject | Path |
| --- | --- |
| Activation, axes, tags | `distage/distage-core-api/src/main/scala/izumi/distage/model/definition/{Activation,Axis,BindingTag,StandardAxis}.scala`, `.../model/planning/{ActivationChoices,AxisPoint}.scala` |
| Conflict resolution and mutators | `distage/distage-core/src/main/scala/izumi/distage/planning/solver/{SemigraphSolver,PlanSolver,GraphQueries}.scala` |
| Verifier | `.../planning/solver/{PlanVerifier,GenericSemigraphTraverse}.scala`, `.../model/planning/PlanIssue.scala` |
| Planner, translation of bindings, subcontexts | `distage/distage-core/src/main/scala/izumi/distage/planning/{PlannerDefaultImpl,BindingTranslator,SubcontextHandler}.scala` |
| Bindings and modules | `distage/distage-core-api/src/main/scala/izumi/distage/model/definition/{Binding,ImplDef,ModuleBase,Bindings}.scala`, `.../definition/dsl/{ModuleDefDSL,AbstractBindingDefDSL}.scala` |
| Functoid, provider, keys | `fundamentals/fundamentals-functoid/src/main/scala/izumi/distage/model/providers/{AbstractFunctoid,SimpleFunctoids}.scala`, `.../model/reflection/{Provider,DIKey,LinkedParameter,SafeType}.scala` |
| Plan and operations | `distage/distage-core-api/src/main/scala/izumi/distage/model/plan/{Plan,ExecutableOp,Wiring,Roots}.scala`, `.../model/PlannerInput.scala` |
| Provisioning | `distage/distage-core/src/main/scala/izumi/distage/provisioning/PlanInterpreterNonSequentialRuntimeImpl.scala`, `.../provisioning/strategies/*.scala` |
| Background workers | `fundamentals/fundamentals-bio/src/main/scala/izumi/functional/lifecycle/Lifecycle.scala` (`fork`) |
| Subcontexts | `distage/distage-core-api/src/main/scala/izumi/distage/Subcontext.scala`, `distage/distage-core/src/main/scala/izumi/distage/SubcontextImpl.scala` |

| Command-line parser | `fundamentals/fundamentals-platform/src/main/scala/izumi/fundamentals/platform/cli/{CLIParser,CLIParserImpl,MultiModalArgsParserImpl,SubArgsParser,ParserFailureHandler}.scala`, `.../cli/model/{RoleAppArgs,MultiModalArgs}.scala`, `.../cli/model/schema/{ParserDef,ParserSchema,ParserSchemaFormatter}.scala` |
| Roles and the launcher | `distage/distage-framework-api/src/main/scala/izumi/distage/roles/model/{AbstractRole,RoleDescriptor}.scala`, `.../roles/model/definition/{RoleModuleDef,RoleTag}.scala`, `.../roles/model/meta/{RoleBinding,RolesInfo}.scala`, `distage/distage-framework/src/main/scala/izumi/distage/roles/{RoleAppMain,RoleAppBootModule,RoleAppBootArgsModule}.scala`, `.../roles/launcher/{RoleProvider,RoleAppEntrypoint,AppShutdownStrategy,RoleAppActivationParser,ActivationParser,AppArgsInterceptor,CLILoggerOptions,AppFailureHandler}.scala`, `.../roles/bundled/{Help,RunAllTasks,RunAllRoles,BundledRolesModule}.scala`, `.../framework/services/{RoleAppPlanner,ModuleProvider,ActivationChoicesExtractor}.scala` |
| Plan check of role applications | `distage/distage-framework/src/main/scala/izumi/distage/framework/{PlanCheck,PlanCheckConfig,CheckableApp}.scala` |

The directory `fundamentals/fundamentals-platform/src/main/scala/izumi/fundamentals/platform/cli` of
`v1.2.25` differs from `develop` at the revision above by four convenience methods and an import.
The released artifact `io.7mind.izumi:fundamentals-platform_2.13:1.2.25` is the oracle of the
command-line corpus (`internal/conformance/clicorpus`): 34,425 command lines and the help of six
schemas.

## Tests transcribed or consulted

`fundamentals/fundamentals-platform/src/test/scala/izumi/fundamentals/platform/cli/CliParserTest.scala`,
`distage/distage-framework/.jvm/src/test/scala/izumi/distage/roles/test/RoleAppTest.scala` and the
fixtures under `distage/distage-framework/src/test/scala/izumi/distage/roles/test/fixtures`.


`distage/distage-core/src/test/scala/izumi/distage/injector/{AxisTest,PlanVerifierTest,SubcontextTest}.scala`,
`.../gc/{GcBasicTests,GcCases}.scala` and `.../fixtures/PlanVerifierCases.scala`. Every Go
test derived from one of them names the upstream test in a comment.

izumi is distributed under the BSD 2-Clause licence, this repository under the MIT licence.
