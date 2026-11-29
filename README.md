# Domainry Evaluation

`domainry-evaluation` is the source-owned, independent black-box benchmark for
Domainry Agent releases. It does not import Agent implementation internals and
does not modify or depend on a private evaluation platform.

The first contract freezes:

- the complete task corpus and prompt hashes;
- candidate and baseline executable hashes;
- one shared model identity, reasoning level and execution budget;
- a frozen repetition count applied to every case/Agent arm;
- independent verifier requirements and evidence;
- every failed attempt in the denominator;
- detached observations that can be mechanically rescored without a model;
- release gates for success, omissions, incorrect completion, unsafe or
  repeated effects, failure recovery, latency, token use and cost.

Holdout suites must be marked `frozen` and carry the exact dataset and method
hashes calculated by the package. Credentials are named by environment variable
only; credential values are never valid manifest or report fields.

The runner now:

- verifies every Agent binary, verifier binary, repository tree and prompt
  before execution;
- copies a new workspace for each case/Agent arm and rejects symlinks or
  special files;
- runs `domainry-agent-headless` or a generic JSON command adapter with the
  model credential scoped only to the Agent process;
- runs the Agent and verifier with separate private home and temporary
  directories, and runs the verifier without the model credential;
- gives generic comparison adapters the exact frozen model identity and budget
  through `DOMAINRY_EVALUATION_*` environment variables;
- injects declared transient model failures from an evaluator-owned local
  proxy, so the Agent cannot self-report whether a failure happened or whether
  it recovered;
- records sanitized model-response tapes with request hashes and replays them
  only when every normalized request matches in sequence;
- gives every repetition an independent workspace, session and model tape, and
  includes every repetition in the scoring denominator;
- records changed paths, rejects changes outside declared prefixes, seals each
  observation and evaluates the complete comparison matrix.

All executable, repository and prompt paths in a suite are relative to the
suite file's directory. A suite is therefore a self-contained, hash-pinned
package rather than a reference to mutable host tools.

Commands:

```bash
go run ./cmd/domainry-evaluation seal \
  -input suite.unsealed.json -output suite.json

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
```

Output paths are exclusive: the CLI refuses to overwrite an existing suite,
observation file, report or artifact root. `run` requires an explicit outer
sandbox attestation for Domainry's headless Agent.

Record mode is the CLI default. Model tapes never persist request headers,
model credentials or host paths; request content is represented by a
normalized SHA-256, and response paths are remapped for the new isolated
workspace during replay. A suite whose `require_live_model` gate is enabled
cannot pass its release gate from replay results.

`gate` is stricter than detached `score`: it accepts only a frozen holdout with
`require_live_model`, positive frozen input/output pricing, non-placeholder
model routing, and record-mode tapes. Invalid release provenance exits 2; valid
evidence that misses a mechanical gate exits 1.

`seal` is the package-freezing step, not just a JSON checksum command. It
calculates every declared binary, repository and prompt digest before sealing
the dataset and method. If an already-recorded asset hash has drifted, sealing
fails; the suite author must explicitly clear that one hash to acknowledge and
freeze the intentional change.

`repetitions` is part of the sealed method identity. A value of `3` means that
every case runs three times for every Agent arm; it never means "retry until a
pass." All three observations are required, independently sealed and counted.

## V01 live coding corpus

[`benchmarks/v01-development`](benchmarks/v01-development) contains the first
seven-category live split: local repair, cross-file feature work, repository
navigation, behavior-preserving refactoring, security boundaries, injected
failure recovery and long-context navigation. Public fixture tests start
green, while verifier-owned hidden acceptance tests start red. A run is not a
published result until real model routing and pricing replace the deliberately
non-routable values in `suite.unsealed.json` and the sealed candidate/baseline
matrix has completed.

[`benchmarks/v01-holdout`](benchmarks/v01-holdout) contains a distinct frozen
case for every category, different hidden assertions, and a failure injected at
a different model request. Development and holdout therefore share the scoring
method without sharing task solutions. Once a holdout result has been viewed,
changing any asset requires a new version rather than resealing in place.
