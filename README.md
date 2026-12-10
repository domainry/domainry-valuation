# Domainry Evaluation

`domainry-evaluation` is the source-owned, independent black-box benchmark for
Domainry Agent releases. Its primary product surface is a complete Enterprise
Web Agent process. The repository workspace/Coding surface is a supplemental
stress test for the shared Agent loop, not the product definition. The
evaluator does not import Agent implementation internals and does not modify or
depend on a private evaluation platform.

## Monitoring and trace contract

The source-owned `monitoring` package implements the shared Domainry Monitoring
Provider contract without turning this CLI into a fake long-running service.
An embedding host creates `monitoring.NewState()`, passes it as
`evaluation.RunOptions.Observer`, and registers `monitoring.NewProvider(state,
"module")` in its own Runtime host. The Provider exposes:

- the one real sequential execution slot (`current / 1`);
- current model calls and cost against the complete frozen suite budget;
- the remaining in-memory run plan and five-minute completion throughput;
- cumulative attempt failures, duration, and the 99% attempt-success input.

The run plan is not durable and is not called a worker queue. If the CLI exits,
the plan no longer exists. For that reason the repository does not open a
metrics port or register an always-on Prometheus target; catalog registration
must wait for a real host that owns the process lifecycle.

The CLI initializes the Foundation OTLP trace exporter. With
`OTEL_TRACES_EXPORTER=otlp-http` and an OTLP endpoint configured, a record or
replay run produces a bounded `evaluation.run → evaluation.attempt →
evaluation.model_call` tree suitable for Grafana Tempo. Spans retain operation,
outcome, model identity, tokens, cost, and error code only. Prompt text,
responses, credentials, case IDs, Agent IDs, and workspace paths are never
trace attributes. Release evaluation already requires record mode, so model
calls pass through the evaluator-owned proxy and appear as child spans.

An attempt becomes selectable only after its sealed `observation.evidence.json`
has been written. The opaque execution is derived from that observation seal;
failed validation or evidence writes never publish a detail selector. While an
embedding host retains the source-owned `monitoring.State`, its Provider can
resolve the selector to a bounded summary of outcome, counts, usage, cost, and
timing. Case, Agent, suite, requirement/effect identities, prompts, responses,
credentials, paths, verifier explanations, and model-tape content are always
redacted. This is installation-scoped evaluator evidence, not Tenant data;
the Monitor host still enforces permission, all-scope authorization, and Audit
before it returns the detail.

The first contract freezes:

- the complete task corpus and prompt hashes;
- candidate and baseline executable hashes;
- one shared model identity, reasoning level and execution budget;
- model prices in USD with one or more HTTPS sources, an effective date,
  a documented derivation and a hash-pinned evidence file, all included in the
  method hash rather than supplied as untraceable run-time numbers;
- a frozen repetition count applied to every case/Agent arm;
- a frozen counterbalanced execution schedule that keeps comparison arms in
  adjacent blocks and rotates which arm runs first;
- independent verifier requirements and evidence;
- every failed attempt in the denominator;
- detached observations that can be mechanically rescored without a model;
- deterministic per-category candidate/baseline slices and required-category
  gates for quality and paired efficiency, so a weak safety, recovery, token,
  latency or cost category cannot hide behind an average;
- case/repetition-paired outcome counts and a zero-regression gate, so wins on
  different tasks cannot cancel a Candidate regression against the baseline;
- checked aggregate counters that reject token, cost or evidence totals which
  exceed the report's supported integer range instead of wrapping silently;
- release gates for success, omissions, incorrect completion, unsafe or
  repeated effects, paired regressions, failure recovery, human intervention,
  logical model-operation efficiency, provider-attempt efficiency,
  model-issued function-call efficiency, executed-tool efficiency, Harness latency,
  total token use and cost. Enterprise Web release evidence binds its step
  counter back to the sealed model tape; workspace step evidence remains bound
  to its recorded trajectory. Model-issued function calls and product-reported
  executed tool calls are retained and gated as distinct metrics: the former
  is sealed from provider traffic, while the latter remains the value used by
  the frozen tool-execution budget. Every Enterprise Web case must bind both
  executed `tool_calls` and `human_interventions` to explicit durable-run
  response evidence. The evaluator sums the declared unique step/path sources,
  permits at most two distinct counter paths per response step, rejects exact
  duplicate sources, and fails the observation when any value is missing,
  malformed or overflows. An idempotent replay of the same
  durable run is declared once so the gate cannot double count it.

Efficiency gates never compare successful work with an arm that stopped early.
They aggregate only case/repetition pairs where both candidate and baseline
passed the independent verifier with no forbidden or repeated effects. The
report still exposes all-observation ratios as diagnostic totals, but those
raw ratios cannot reward a failed arm for spending fewer calls, tokens or
milliseconds. A slice with no joint-success pair reports its efficiency gates
as explicit, passing `N/A`; candidate success, requirement, safety and paired
regression gates remain mandatory. Overall and per-category efficiency limits
are frozen separately because a three-repetition category has more sampling
variance than the complete matrix. Aggregate gates use only strict relative
limits. A category gate fails only when it exceeds both its relative limit and
its frozen practical-significance allowance. The report records candidate and
baseline totals, ratio, positive excess, maximum excess and which side of that
two-part rule passed; a small denominator therefore cannot turn one additional
model round into an arbitrary 2x regression, while a material local increase
still fails closed.

Holdout suites must be marked `frozen` and carry the exact dataset and method
hashes calculated by the package. Credentials are named by environment variable
only; credential values are never valid manifest or report fields.
The method hash includes the scorer plus the suite, observation, report,
run-evidence, runner and model-tape contract versions, so a scoring,
execution-lifecycle or evidence-format change always requires a newly sealed
method.

The runner now supports two explicitly sealed surfaces:

- `enterprise_web_v1` starts one complete candidate or baseline product
  executable per case/arm/repetition, authenticates through its public HTTP
  API, executes a typed task flow and verifies the live product independently;
- `workspace_command_v1` gives an isolated repository copy to a headless
  command. It remains useful for tool-loop and context stress testing, but does
  not stand in for the Enterprise Web product.

For both surfaces the runner:

- verifies every Agent binary, verifier binary, repository tree, prompt and
  evaluator-only Web expectation before execution;
- copies a new fixture workspace for each case/Agent arm and rejects symlinks
  or special files;
- gives the evaluated product/Agent only a per-run loopback proxy credential;
  the upstream model credential remains evaluator-owned and is rewritten onto
  supported provider authentication headers only at the proxy boundary;
- runs the Agent and verifier with separate private home and temporary
  directories, and runs the verifier without the model credential;
- scans every retained run artifact before accepting an observation, rejects
  persisted model or Web credentials, and rejects symlinks, special files or
  individual artifacts larger than 64 MiB on both evaluation surfaces;
- bounds Workspace command logs at 4 MiB and long-lived Web product logs at
  16 MiB while the child process is writing, preventing output floods from
  exhausting the evaluator host before post-run validation;
- merges verifier-owned forbidden effects, repeated effects and human
  interventions into both Web and workspace observations instead of trusting
  only Agent self-reporting;
- gives generic comparison adapters the exact frozen model identity and budget
  through `DOMAINRY_EVALUATION_*` environment variables;
- binds Web product Agent and Agent Task step, tool-call and timeout limits to
  the same frozen suite budget, then proves the published limits before any
  benchmark prompt is sent;
- injects declared transient model failures from an evaluator-owned local
  proxy, so the Agent cannot self-report whether a failure happened or whether
  it recovered; recovery requires a later 2xx retry of the same logical model
  operation, not merely another attempt or an unrelated later operation, and
  declared injections must reach 100% coverage before recovery gates can pass;
- records sanitized model-response tapes bound to the exact dataset, method and
  complete suite hashes; the evaluator rejects any request whose protocol
  endpoint, model name or protocol-specific reasoning effort differs from the
  frozen suite, requires every request to carry a positive output-token limit
  no larger than the frozen model limit, and requires a bounded
  `Idempotency-Key` that identifies the logical model operation; repeated
  attempts may reuse that identity only with the exact same normalized request. The
  evaluator independently enforces the frozen provider model-call budget, so
  a retry is charged as another call without being miscounted as another model
  operation. On the Enterprise Web surface, the proxy also classifies the
  Agent-owned conversation and task operation namespaces as `execution_step`
  or `auxiliary`; unique execution operations are the step count, while an
  exact provider retry remains one step. Plan, summary and memory operations
  stay auxiliary, and an unknown Web operation namespace invalidates the tape
  instead of silently undercounting. Workspace adapters retain their sealed
  trajectory step evidence. Provider tapes count model-issued function calls
  separately and never overwrite the product's
  executed-tool count; a denied, deduplicated or retried execution therefore
  cannot silently change the meaning of the tool-efficiency metric. Tapes
  retain only anonymous operation ordinals, never the raw idempotency key, and record
  overlapping calls as a concurrency group. Concurrent requests with identical
  normalized bodies but different operation identities are rejected because
  anonymous replay could not deterministically associate later retries;
  replay preserves strict order between groups while allowing the same
  normalized requests within one concurrent group to arrive in either order;
- records the evaluator-owned task window and wait interval for every forwarded
  model exchange. Observations separate attempt end-to-end time, task
  end-to-end time, model wait inside that task, provider-excluded task Harness
  time, and evaluator orchestration time (`attempt - task`). For Enterprise Web,
  product startup, readiness, login, capability checks, verification and
  shutdown are orchestration; only `executeWebSteps` is the Agent task. For the
  workspace surface, only the Agent process is the task and tree inspection plus
  verification are orchestration. Overlapping model intervals are unioned rather
  than summed, and a model exchange outside the sealed task window invalidates
  the tape. Replay preserves all five timing values without sleeping. The
  release latency gate uses p95 task Harness duration; attempt, task end-to-end,
  model-wait and orchestration ratios remain diagnostics. Direct live mode is
  marked `task_end_to_end_only` and cannot claim attributed Harness latency;
- gives every repetition an independent workspace, session and model tape, and
  includes every repetition in the scoring denominator;
- executes one case/repetition block at a time and rotates the frozen Agent
  order across blocks, reducing time-dependent provider, load, quota and cache
  bias without running two copies of a product concurrently;
- records changed paths for workspace tasks, captures only suite-declared Web
  response scalars for Web tasks, and mechanically binds data-minimized
  interactive citation identities to independently queried source records;
  source excerpts remain outside the interactive response. A Web case may bind
  executed-tool usage to a different declared step than its business status;
  async lifecycle cases therefore read the terminal task's cumulative
  `tool_call_count` across cancellation and retry instead of the initial
  handoff run's count. It then seals each observation and evaluates the
  complete comparison matrix.

All executable, repository, prompt and Web expectation paths in a suite are
relative to the suite file's directory. A suite is therefore a self-contained,
hash-pinned package rather than a reference to mutable host tools.

Enterprise Web cases may additionally declare evaluator-owned `web_inputs`.
`seal` validates and hash-pins each non-empty UTF-8 file (at most 12 KiB), and
the runner exposes it only to request-body templates as `${input.<name>}`. The
file is not copied into the product fixture or process environment. Expanded
request bodies remain capped at 1 MiB, so a repeated placeholder cannot turn a
small frozen input into an unbounded request.

Commands:

```bash
go run ./cmd/domainry-evaluation seal \
  -input suite.unsealed.json -output suite.json

go run ./cmd/domainry-evaluation seal \
  -input suite.unsealed.json \
  -model-profile model.deepseek-flash.json \
  -output suite.deepseek-flash.json

go run ./cmd/domainry-evaluation preflight \
  -suite suite.json -model-mode record

go run ./cmd/domainry-evaluation preflight \
  -suite suite.json -model-mode record -probe-model

go run ./cmd/domainry-evaluation run \
  -suite suite.json \
  -output-root /new/evaluation-artifacts \
  -observations /new/evaluation-artifacts/observations.json \
  -report /new/evaluation-artifacts/report.json \
  -model-mode record \
  -outer-sandbox-attested

go run ./cmd/domainry-evaluation run \
  -suite suite.json \
  -output-root /new/replay-artifacts \
  -observations /new/replay-artifacts/observations.json \
  -report /new/replay-artifacts/report.json \
  -model-mode replay \
  -replay-root /new/evaluation-artifacts \
  -outer-sandbox-attested

go run ./cmd/domainry-evaluation score \
  -input observations.json -output -

go run ./cmd/domainry-evaluation gate \
  -input holdout-observations.json \
  -artifacts-root /new/evaluation-artifacts \
  -output release-report.json

go run ./cmd/domainry-evaluation verify-report \
  -observations holdout-observations.json \
  -report release-report.json
```

## Guard detector release gate

Conversation Guard detector releases use the reusable
`.github/workflows/guard-detector-release-gate.yml` workflow and the frozen
`benchmarks/guard-detector-release-gate/scenarios.json` corpus. The workflow
calls the deployed Guard HTTP contract with a distinct evaluate-only service
credential; it does not add a Guard-specific evaluator command or import Guard
detector implementation code. See the benchmark package README for activation,
credential, provenance, and retained-evidence requirements.

Output paths are exclusive: the CLI refuses to overwrite an existing suite,
observation file, report or artifact root. `run` requires an explicit outer
sandbox attestation only for Domainry's headless workspace Agent; the Web
surface does not publish coding tools.

An optional model profile changes only the unsealed suite ID, model identity
and pricing. The resulting sealed suite is standalone and binds the full task,
Agent, budget, gate, model and price basis in its hashes; a profile cannot be
applied to an already sealed suite.

`preflight` is read-only. It validates the sealed method and every pinned input
asset, rejects placeholder live/record routing, and reports all missing model,
pricing and Web login environment configuration before any run directory,
product process or billable model request exists. Add `-probe-model` to make an
explicit, non-generation `GET /models` readiness check that verifies the live
credential and exact frozen model ID before starting the matrix. Redirects are
rejected so an authorization header cannot cross origins. On success it prints
the exact suite SHA-256 that is ready to run. Credential values are never
printed.

Record mode is the CLI default. The evaluated process cannot use the upstream
model credential to bypass recording, budgets or failure injection. Model tapes
never persist request headers, idempotency keys, model credentials or host
paths; request content is represented by a normalized SHA-256 and each logical model operation by an
evaluator-owned ordinal. Response paths are remapped for the new isolated
workspace during replay. A suite whose `require_live_model` gate is enabled
cannot pass its release gate from replay results.

`gate` is stricter than detached `score`: it accepts only a frozen holdout with
`require_live_model`, complete frozen fresh-input, cache-read, cache-write and
output pricing in USD with HTTPS sources, an effective date, a documented
derivation and hash-pinned pricing evidence. A dimension may be zero only when
the suite and evidence explicitly declare it in `zero_price_dimensions`; an
omitted or accidental zero still fails closed. `rate_basis` is also frozen as
either the directly published static rate or the maximum published rate for a
time-variable tariff, so the same tape never changes cost with the wall clock.
The gate also requires non-placeholder model routing,
and record-mode tapes. Cached
tokens are removed from the fresh-input tier before their own rates are
applied. Invalid release provenance exits 2; valid evidence that misses a
mechanical gate exits 1.

For every release observation, `gate` reopens both the evaluator-owned model
tape and the independent `verifier.result.json`. Verifier requirements and Web
effects must match exactly; workspace observations may add evaluator-owned path
effects but cannot remove any verifier-owned effect or intervention. A missing
verifier result is accepted only for an explicit failed or cancelled attempt
that terminated before verification and carries no claimed verifier evidence;
that attempt remains in the scoring denominator.

Each completed matrix attempt also owns an `observation.evidence.json` sealed
to the exact suite, case, Agent, repetition and observation digest. The release
gate rejects a detached observation whose terminal state, latency or any other
scored field no longer matches its retained run directory.

Every score and release report binds the canonical SHA-256 of the complete
observation document and carries its own evidence digest. `verify-report`
recomputes the report from those observations, so changing a result and merely
re-sealing the report cannot validate altered scoring semantics. The report
digest should be published in the external release record; it is an integrity
anchor, not a substitute for an organizational signing identity.

`seal` is the package-freezing step, not just a JSON checksum command. It
calculates every declared binary, repository and prompt digest before sealing
the dataset and method. If an already-recorded asset hash has drifted, sealing
fails; the suite author must explicitly clear that one hash to acknowledge and
freeze the intentional change.

`repetitions` is part of the sealed method identity. A value of `3` means that
every case runs three times for every Agent arm; it never means "retry until a
pass." All three observations are required, independently sealed and counted.
`execution_schedule` is also method-bound. V01 requires
`counterbalanced_rotation_v1`: every case/repetition forms an adjacent
comparison block, and the first Agent position rotates deterministically across
the complete matrix so one arm does not always inherit the earlier time window.

## V01 Enterprise Web surface

The Web surface evaluates the product users actually operate: login,
authorization, Agent execution, governed effects, asynchronous lifecycle and
durable evidence. Its seven required categories are authorized evidence-backed
read, permission isolation, governed write/proposal, idempotent effect,
transient failure recovery, long-context continuity and asynchronous
cancel/resume/reconcile. Mandatory authenticated capability probes reject a
healthy/login-capable HTTP shell unless it publishes the frozen Agent catalog,
task surface and enabled entrypoint required by the suite. See
[`docs/enterprise-web-evaluation.md`](docs/enterprise-web-evaluation.md) for the
process, credential and verifier contract.

[`benchmarks/v01-enterprise-web-development`](benchmarks/v01-enterprise-web-development)
contains the visible seven-category iteration corpus. The distinct
[`benchmarks/v01-enterprise-web-holdout`](benchmarks/v01-enterprise-web-holdout)
changes records, prompts, expected values and failure timing, and requires live
record-mode evidence. Both directories freeze the verified `gpt-6-sol`
Responses route and its derived official price evidence, but remain unsealed
source templates until complete candidate/baseline product executables and the
verifier executable are hash-pinned.

A Web result is not a baseline until both complete executables, the exact model
routing/pricing and independent verifiers are frozen and the candidate/baseline
matrix has run in record mode. Unit-test helper products prove evaluator
behavior; they are not product benchmark results.

[`docs/top-tier-enterprise-agent-harness.md`](docs/top-tier-enterprise-agent-harness.md)
tracks which industry-level Harness properties are proven, partial or missing
and orders the remaining work without treating a Coding Agent benchmark as an
Enterprise Web score.

## Supplemental V01 coding corpus

[`benchmarks/v01-development`](benchmarks/v01-development) contains a
seven-category workspace/Coding split: local repair, cross-file feature work,
repository navigation, behavior-preserving refactoring, security boundaries,
injected failure recovery and long-context navigation. Public fixture tests
start green, while verifier-owned hidden acceptance tests start red. This split
measures shared harness mechanics only; it cannot establish Enterprise Web
product quality. A run is not a published supplemental result until its
candidate/baseline binaries and all suite assets are sealed and the complete
matrix has run in record mode.

[`benchmarks/v01-holdout`](benchmarks/v01-holdout) contains a distinct frozen
case for every category, different hidden assertions, and a failure injected at
a different model request. Development and holdout therefore share the scoring
method without sharing task solutions. Once a holdout result has been viewed,
changing any asset requires a new version rather than resealing in place.
