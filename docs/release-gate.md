# Live Agent release gate

The release authority is `domainry-evaluation gate`, not the deterministic
fixture gate inside `domainry-agent`. The fixture gate remains a fast component
regression; it does not execute complete released Enterprise Web products
against a model.

For `enterprise_web_v1`, the evaluator starts one complete product process per
case/arm/repetition with a fresh loopback address, fixture workspace, home,
temporary directory and database path. A per-run loopback model-proxy
credential is injected into the product process; the upstream model credential
remains evaluator-owned. The verifier receives a Web login credential so it can
inspect authoritative live state, but never receives the model credential.

For the supplemental `workspace_command_v1` surface, a release orchestrator
must additionally provide one isolated task container or VM per
case/arm/repetition. Only the case workspace, prompt and pinned binaries may be
mounted. The orchestrator may set `DOMAINRY_AGENT_OUTER_SANDBOX=1` only after
that boundary exists; the flag is an attestation and never creates isolation by
itself.

The gate sequence is:

1. Use `product/enterprise-web/build-comparison.sh` to build complete candidate
   and baseline executables from the same adapter source with distinct pinned
   Harness dependencies, plus the independent verifier. The script builds with
   `-trimpath -buildvcs=false` and without vendored source.
2. Review the frozen `gpt-6-sol` Responses route and its four prices: fresh
   input, cache read, cache write and output. The suite pins both official HTTPS
   sources, the effective date, the derivation and a local pricing-evidence
   digest; changing any part requires an intentional reseal.
3. Verify both products publish the suite's exact Agent step, tool-call and
   timeout limits through the declared Web execution-environment bindings.
4. Seal the package once; asset drift after sealing is an error.
   The method digest binds the scorer and every evaluation-evidence contract
   version, including the model tape, so format changes require a reseal.
5. Run `domainry-evaluation preflight -suite <sealed-suite> -model-mode record
   -probe-model`. It must print the sealed suite hash without any missing
   routing, pricing, login credential or asset issue, and only after a read-only
   model-catalog request proves that the model credential is accepted and the
   exact frozen model ID is available. Redirects and non-2xx catalog responses
   fail closed before the matrix starts.
6. Run the full matrix with `-model-mode record` and retain its `0600` tapes.
   The method-bound counterbalanced schedule keeps each case/repetition arm
   block adjacent and rotates which frozen Agent runs first; do not split the
   two arms into separate benchmark jobs.
7. Invoke `domainry-evaluation gate -input observations.json -artifacts-root <run-root>`.
   Every required category is gated independently, and every declared transient
   failure must actually be injected before its recovery evidence can pass. The
   gate reopens every model tape and verifier result instead of trusting the
   detached observation alone. An attempt that terminates before verification
   remains a scored failure and may omit the verifier artifact only when it
   claims no verifier-owned evidence. Every observation must still match the
   sealed `observation.evidence.json` in its own run directory.
8. Run `verify-report` against the retained observations and report, then
   publish the sealed suite, observations, report evidence digest and artifact
   hashes together. The digest is an integrity anchor and must be placed in the
   external release record if organizational authenticity is required.

The mechanical gate rejects regressions in success or requirements, category
failures hidden by aggregate averages, missing failure injection, incorrect
completion, invalid acceptance, forbidden or repeated effects, failed recovery,
human intervention, logical model operations, provider model-call attempts,
tool calls, input and total tokens, p95 Harness latency, or cost. Product execution
steps are retained in the report as a diagnostic counter but are not a release
ratio gate; the frozen maximum is still enforced and record-mode Web evidence
is re-derived from the model tape. Executed-tool and human-intervention
evidence is mandatory on every Web observation. Multi-run cases explicitly
list each unique response step and the evaluator sums those values; duplicate
step declarations, missing values, malformed values and overflow all fail
closed. An idempotent replay of the same durable run is listed only once.
Human-intervention values come from the product's durable interaction audit,
not an omitted-field default.
Provider-tape `model_tool_calls` records how many function calls the model
issued; product `tool_calls` records how many tools the Agent says it executed.
They are deliberately separate and have separate ratio limits: the gate must
not rewrite actual-execution efficiency from model output when permissions,
retries or idempotency suppress an execution. The release gate re-derives
`model_tool_calls` from the sealed tape; executed `tool_calls` remains
product-observed until a fully external tool-execution boundary is available.
The V02 Enterprise Web method composes that product observation from both
durable execution layers: conversation-loop `usage.tool_calls` and the outer
interactive business-route `tool_call_count`. Async cases add their durable
task counter. This prevents successful reads from appearing as zero executed
tools without conflating terminal control calls with business execution.
Every case/repetition is also paired by identity: a Candidate loss where the
baseline succeeds is counted separately and cannot be cancelled by a Candidate
win on another task. Human intervention is an absolute candidate limit.
Efficiency limits compare only pairs where both arms succeeded; otherwise an
early failure would look artificially cheap. Full-matrix arm totals and raw
all-observation ratios remain in the report for diagnosis but are not release
gates. A required category with no joint success reports efficiency as `N/A`,
while its candidate success, requirement, safety and paired-regression gates
still apply. The method freezes distinct overall and per-category limits for
model operations, provider calls, model function calls, executed tools, input
and total tokens, p95 Harness latency and cost. Overall efficiency has no absolute
slack and must satisfy its ratio. A small category fails efficiency only when
both the ratio and the practical-significance allowance are exceeded. Sum
metrics scale that allowance by the number of joint-success pairs; p95 uses an
absolute millisecond allowance. Each gate emits the underlying totals, ratio,
positive excess, maximum excess and the two pass decisions for audit.

Latency attribution is evaluator-owned in record mode. Every forwarded model
exchange carries a monotonic wait interval in the sealed tape and must fall
inside the sealed Agent task window. The evaluator records
`task_end_to_end = model_wait + task_harness` and
`attempt_end_to_end = task_end_to_end + evaluator_orchestration`. Enterprise Web
defines the task as `executeWebSteps`; product startup/readiness, login,
capability checks, verifier execution and shutdown are orchestration. The
workspace surface defines the Agent process as the task; tree inspection and
verification are orchestration. Reports expose p95 values and ratios for all
five components, but the frozen release ratio applies only to task Harness
duration. Provider latency and evaluator overhead therefore cannot masquerade
as an Agent-loop regression, while task and attempt end-to-end latency remain
first-class diagnostics. Replay returns recorded responses immediately while
preserving the original five timing values for mechanical rescoring; it never
sleeps to imitate provider latency.
Direct `live` mode has no evaluator-owned model tape, so its Harness latency
gate is explicitly `N/A`; it still records task and attempt end-to-end plus
orchestration diagnostics but cannot supply release latency attribution.

`gate` exits 2 for invalid provenance, 1 for a valid but failed benchmark, and
0 only for a mechanically passing, recorded, frozen holdout. Replay can
diagnose deterministic regressions but cannot authorize a release.
