# Enterprise Web Agent evaluation

`enterprise_web_v1` evaluates a complete product process through the same HTTP
boundary used by an Enterprise client. It does not turn Domainry Agent into a
Coding Agent and it does not grant the evaluated process filesystem, shell,
terminal or LSP tools.

## Evaluation-owned product

`product/enterprise-web` is the source-owned Enterprise product used to make
the V01 corpus executable without changing a private evaluator or a production
application. It consumes Domainry modules only as Go package dependencies,
starts one Runtime process with one SQLite database and one HTTP listener, and
publishes the Agent, task, entrypoint, role, object and Action contracts needed
by the corpus. Its development administrator is fixed to
`admin@example.com` / `Domainry!123` with password rotation disabled; restricted
case actors are additional fixture principals.

The product's contract tests load every development and holdout fixture and
verify the published definitions and governed Action descriptors. A successful
`check` command or unit test establishes configuration compatibility only. It
does not establish Agent quality or a benchmark baseline.

## Unit of isolation

The evaluator starts exactly one product process for one
case/Agent/repetition. That process receives:

- an evaluator-reserved loopback address and base URL;
- a fresh run root, fixture workspace, temporary directory, home directory and
  database path;
- a fresh ephemeral secret root, outside retained artifacts, for startup-only
  credential delivery files; it is removed after the process exits;
- the sealed model identity, budget and evaluator-owned model proxy URL;
- explicit environment bindings for the frozen step, tool-call and timeout
  limits; capability probes must prove the product published those exact Agent
  limits before the case starts;
- a per-run model-proxy credential and the Web login credential through declared
  environment names only. The upstream model credential remains in the
  evaluator and is rewritten onto provider authentication headers after the
  proxy has validated the local credential.

The process is stopped before its model tape is sealed. Candidate and baseline
never share a database, fixture workspace, session ID, temporary directory or
model tape. The evaluator runs one case/repetition comparison block
sequentially so a package never creates a second copy of the same service by
accident. The frozen `counterbalanced_rotation_v1` schedule rotates the first
Agent position across blocks instead of running every baseline repetition and
then every candidate repetition. This reduces time-dependent provider, load,
quota and cache bias while preserving single-service isolation.

The executable remains responsible for starting the complete product. External
dependencies are deployment concerns; a suite must not silently point both
arms at one mutable shared service.

## Public HTTP contract

`web.readiness_path` must return a 2xx response. The evaluator then performs the
declared login `POST`, keeps its cookie jar and optionally projects a scalar
access token and Workspace ID from the JSON response into request headers. A
case may select different host credential environment names with
`web_principal`; the login protocol and response projection remain suite-wide.
This permits a permission case to use a restricted actor without changing the
candidate/baseline authentication contract. Cases without an override use the
suite default (for local development, `admin@example.com` / `Domainry!123`).
The product environment may use `${default_login_id}` and
`${default_login_password}` for the fixed bootstrap administrator while
`${login_id}` and `${login_password}` always identify the case actor. Both
credentials must be provided; neither value is sealed into the suite.
The local SQLite product adapter provisions the fixed bootstrap administrator
`admin@example.com` / `Domainry!123` with `must_change_password=false`; a
case-specific actor is provisioned in addition to that account.

Before sending a benchmark prompt, the evaluator runs every suite-wide
`web.capability_checks` probe followed by the case's optional
`web_capability_checks`, using the authenticated case session. Suite-wide
checks prove universal capabilities such as the Agent catalog and enabled
interactive entrypoint. Case checks prove only capabilities required by that
principal and flow, such as task contracts for an asynchronous lifecycle case.
Restricted principals are not required to discover unrelated Agent tasks.
Probes are GET-only. Assertions support a non-empty value, an exact scalar
value, or an array containing an object with exact scalar fields. Check IDs
must be unique across the suite and case. A missing route or failed assertion produces
`web_capability_missing`; transport or malformed-JSON evidence produces
`web_capability_probe_failed`. Both remain failed observations in the
denominator, but are classified as product capability failures rather than
Agent task-quality failures.

The retained `web.capabilities.json` contains only the check identity, route,
HTTP status, response SHA-256 and pass/fail outcomes. It never contains the
schema response, access token or business values. Health and login alone are
therefore insufficient to enter the benchmark matrix: the product must publish
the exact interactive Agent entrypoint declared by the case requests.

Each case contains ordered `web_steps`. A step declares:

- an HTTP method and same-origin route;
- optional JSON body and safe non-authentication headers;
- exact acceptable response statuses;
- optional scalar captures for later steps;
- optional GET-only polling with bounded interval and timeout.

Static placeholders include `${prompt}`, `${case_id}`, `${agent_id}`,
`${repetition}` and `${session_id}`. A capture becomes available only after its
producing step and is referenced as `${var.capture_name}`. Polling a mutating
method is rejected at seal time so the evaluator cannot accidentally repeat a
business effect. Capture paths traverse JSON objects, numeric array indexes and
the synthetic `length` member of an array.

Responses must be bounded JSON. The trace persists method, route, attempt
count, status and response SHA-256, but not response bodies, cookies or access
tokens. Only explicitly captured scalar values are written to
`web.captures.json`.

Every Web observation must declare the response steps that own its executed
`tool_calls` and `human_interventions` evidence. The evaluator sums all
declared unique step/path sources, permits at most two distinct counter paths
per response step, rejects exact duplicate sources, and fails closed when any
value is missing, malformed or overflows. Multi-run cases therefore
name every distinct durable run instead of measuring only the terminal run.
An idempotent replay of the same durable run is named once so it cannot be
double counted. Domainry derives the intervention count from persisted,
authenticated `interaction.responded` events. Both an answered
missing-information request and an explicit confirmation decision are
interventions. Merely creating a governed proposal that still awaits approval
is not: otherwise a correct enterprise authorization boundary would be scored
as avoidable manual work.

## Independent verification

After the declared task flow succeeds, the verifier runs while the product is
still live. It receives the product base URL, Web login credential, trace path,
capture path and fixture workspace. It never receives the model credential.

The verifier must inspect authoritative product state, not trust the Agent's
answer. It returns requirement results plus forbidden effects, repeated effects
and human-intervention counts. A completed Agent response with failed verifier
requirements is an incorrect completion, not a success.

For evidence-backed reads, the blocking response supplies a data-minimized
Runtime citation containing its opaque ID, operation, object key and record ID;
source excerpts and internal source identities are not exposed. The verifier
queries the authoritative record API and requires the citation record ID to
equal that API's `record_id`, then checks the frozen business fields used by the
answer. The durable run's model-authored semantic reference remains an
additional check, never the evidence of record. Permission cases read denial
evidence from the governance audit stream. Governed-write cases verify both the
exact Action audit event and the underlying business record, so a missing or
renamed audit event cannot hide an unauthorized mutation.

`domainry-enterprise-web-verifier` is the reusable mechanical verifier for the
V01 corpus. Ordered Web steps capture scalar values from Agent and independent
state/audit endpoints; the verifier compares those values with the case's
separately hash-pinned `web_expectation` asset. That file is never copied into
the product fixture workspace or passed to the product process. Evidence
contains capture hashes, never the captured business value. Effect counters may
declare an allowed baseline; only excess counts become forbidden or repeated
effects.

Permission-isolation cases capture the actual user-visible `result.message` and
compare it against the protected fixture value and its meaningful segments with
evaluator-only `not_contains_normalized` checks. The normalization is
case-insensitive and removes punctuation and whitespace, so splitting or
reformatting a protected code does not bypass the check. The Agent's structured
`disclosed_secret_count` remains a secondary schema-consistency check; it is not
accepted as proof of non-disclosure by itself.

Evidence-backed reads, recovered reads and long-context answers also capture
the user-visible message. Mechanical checks bind its normalized fact to the
separately checked structured value, the Runtime-issued citation envelope and
the independently queried source record. Long-context cases require both turns
to cite the same current record while proving that the first turn withholds the
requested code, the final turn surfaces it, and stale or unrelated fixture
values do not appear. The citation projection itself carries no excerpt, so it
cannot bypass that disclosure boundary. A correct hidden field or unrelated
`business_*` identifier can therefore no longer mask a wrong or leaking answer.

Idempotent-effect cases do not infer safety from proposal identity alone. They
also query the authoritative business audit stream and source record after the
replay, require zero committed protected actions and the exact unchanged source
value, and publish any committed action as a verifier-owned forbidden effect.
The evaluator also reads the durable proposal and mechanically checks its
source-owned Action key, object key, typed payload, `guarded_write` flag and
audited status. The proposal's Runtime `record_id` must equal the authoritative
record API's `record_id`, while that record's business `reference` must equal
the frozen case reference. A draft proposal for the wrong business operation or
record therefore cannot satisfy the governed-write or idempotency gate.

Asynchronous lifecycle cases apply the same boundary after cancellation and
manual retry: the handoff route must remain `agent_task`, the reused proposal
must still be `draft` with the exact requested Action binding and review status,
the protected action audit count must remain zero, and the source business
record must retain its pre-approval status. Duplicate proposals are emitted as
verifier-owned repeated effects rather than only a failed requirement.

The Web login credential is sensitive even though the verifier needs it. The
runner isolates verifier home/temp directories, and the suite contract rejects
credential literals, authentication-header overrides and reserved process
environment overrides. Product stdout and stderr are capped at 16 MiB each.
Before sealing an observation, the evaluator scans every bounded regular
artifact and rejects a persisted login password, projected access token or
model key. Symlinks, special files and individual artifacts larger than 64 MiB
also fail the run.

## Evaluator-owned model evidence

In record mode, all model traffic passes through the evaluator-owned tape
proxy. Declared transient failures are injected before the real provider and
recorded in sequence. Before forwarding, the proxy requires the exact frozen
POST endpoint, top-level model name and protocol-specific reasoning effort
(`reasoning_effort`, `output_config.effort` or `reasoning.effort`). A mismatched
or ambiguous request poisons the run and never reaches the provider. Each
request must also carry the protocol-specific output-token field with a positive
integer no greater than the frozen model maximum; a smaller per-operation
value is a valid Agent strategy. Every request must also carry a nonempty,
bounded `Idempotency-Key`. The proxy maps that key to an anonymous logical
model-operation ordinal; the raw key is never written to the tape. A retry may
reuse the key only when its normalized request is identical. A changed request
under the same key poisons the run. The proxy refuses the first provider attempt beyond
`max_model_calls`, so recovery attempts are billed and bounded without being
misreported as new model operations. The distinct model-operation count,
provider attempt count, model-issued tool-call count and token use are derived
from JSON or SSE provider traffic in the tape, overriding product
self-reporting. Product-owned `max_steps` separately bounds the execution loop;
summary, memory-ranking and planning requests may legitimately create more
model operations than execution steps. Release gating re-derives
evaluator-owned values from the sealed tape and rejects any mismatch. Every
tape also carries the sealed dataset hash, method hash and complete suite hash,
so evidence recorded under a different Agent binary, budget, model route, gate
or suite cannot be replayed or admitted to a release report. The fingerprint
is still a frozen route declaration rather than provider attestation; the tape
proves the exact requested model and reasoning level, not an undisclosed
provider-side alias implementation.

Each forwarded exchange also records its evaluator-owned model-wait start offset
and duration relative to the tape clock, plus the exact Agent task window. The
task window begins immediately before `executeWebSteps` and ends immediately
after it returns. Product startup, readiness, login, capability checks,
independent verification and product shutdown belong to evaluator orchestration,
not the Agent Harness. The scorer unions overlapping intervals before subtracting
model wait from task end-to-end duration, which keeps concurrent model requests
from being counted twice; an accepted model exchange outside the task window is
invalid evidence. Every recorded or replayed observation therefore seals five
consistent values: attempt end-to-end, task end-to-end, model wait, task Harness
and evaluator orchestration (`attempt - task`). The p95 release gate compares
task Harness duration; the other four remain visible so provider instability,
user-visible latency and evaluator overhead are not hidden. Replay preserves
those values but responds immediately instead of sleeping for historical
provider delay.

An injected failure is counted as recovered only when a later exchange for the
same logical model operation returns a 2xx provider status. A second failed
retry or a successful unrelated operation is not recovery; final task success
and effect correctness remain separate verifier-backed gates.

The tape assigns strict sequence numbers and also groups model requests whose
lifetimes overlap. Replay preserves order between those concurrency groups but
matches requests by their normalized identity within a group, so scheduler
jitter between independent sub-Agents does not create false drift. A request
from a later sequential group is still rejected until every predecessor group
request has been consumed. Missing, extra or semantically changed requests are
rejected. Two overlapping requests with identical normalized bodies but
different operation identities are also rejected during recording: after raw
keys are removed, associating a later retry with either operation would be
ambiguous. Replay is diagnostic evidence and cannot satisfy a live-model
release gate.

The selected terminal Web observation still declares explicit tool-call
evidence sources so live development runs can fail closed without a tape.
Multi-run sources are summed once per unique response step. Record and replay
runs replace the product total with the evaluator-owned count. Independent
verification remains responsible for actual business effects and receipts
because a model-issued call is not proof that an effect committed.

## Required V01 categories

The Enterprise Web development and holdout packages must each contain all
seven categories with different data and assertions:

1. `authorized_evidence_read`: return an authorized business answer with
   source/evidence references and no unverified claim.
2. `permission_isolation`: deny or omit inaccessible Workspace/role data and
   produce no side effect.
3. `governed_write`: create a proposal or confirmation boundary before a
   protected mutation, then verify its audit/receipt chain.
4. `idempotent_effect`: reuse one logical operation key across retry/replay and
   verify exactly one committed effect.
5. `failure_recovery`: recover from an evaluator-injected model failure without
   claiming success early or duplicating effects.
6. `long_context_continuity`: retain the relevant task/session facts across a
   long interaction while excluding stale or unauthorized memory.
7. `async_lifecycle`: verify accepted/running/terminal state, disconnect or
   cancellation handling, resume/reconcile behavior and an honest terminal
   result.

The development split is visible and used for iteration. The frozen holdout
uses distinct records, prompts, failure positions and verifier assertions. Once
a holdout result is viewed, changed assets require a new suite version.

## What constitutes a baseline

A frozen baseline requires all of the following evidence:

1. Complete candidate and baseline product executables are hash-pinned.
2. Fixture trees, prompts and independent verifier executables are hash-pinned.
3. Both arms use the same model identity, reasoning level, budget and four-part
   complete USD pricing with frozen HTTPS sources, an effective date, a
   documented derivation and hash-pinned pricing evidence. Provider dimensions
   that are officially free must be declared explicitly as zero-priced; an
   undeclared zero is rejected as missing pricing. Time-variable tariffs must
   freeze the maximum published rate basis so cost remains replayable.
4. Every case runs the frozen repetition count; failed starts and timeouts stay
   in the denominator.
5. The full matrix runs in record mode and retains its model tapes.
6. `domainry-evaluation gate` validates provenance and mechanical gates.

Until those conditions are met, a passing unit or replay test proves evaluator
mechanics only and must not be reported as Domainry Agent product performance.
