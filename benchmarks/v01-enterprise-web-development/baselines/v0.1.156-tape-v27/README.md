# Agent v0.1.156 development baseline

This directory freezes the minimal replayable evidence for the Enterprise Web
development comparison of candidate Agent `v0.1.156` against the suite's fixed
previous arm. It is development evidence, not a holdout release result.

The live record matrix completed all 48 attempts (8 cases × 2 arms × 3
repetitions). Both arms passed 24/24 tasks and 72/72 requirements. The candidate
had zero omissions, incorrect completions, invalid acceptances, forbidden
effects, repeated effects, or paired regressions, and recovered all 3/3
injected failures.

Frozen identities:

- suite canonical SHA-256: `26b361f7b2e73b44bb88ce468db02d3f504f587d0fe7deb05bab4f320200643e`
- suite file SHA-256: `2407a988a14d090039c156e3597d6688feb2d1e1a106d8609312bcd712925b8b`
- dataset SHA-256: `c231b96440e0df477aa494fec34d45c4db238fbd00a83c46ef416bf07fd0d1f9`
- method SHA-256: `d470c3926ba1d72792fcf4259ee768cf0a7df8bc4551500b99a213aaf3a39be0`
- record report evidence SHA-256: `03cd771a55b24fff40aebc6114f76f72463c82ca649bcbb252a29d70d03821fc`
- observations file SHA-256: `e486e853d5704216fe53f3e56b61fc8bc2e7857723695795e103c21dc791e6b3`
- report file SHA-256: `02833a90556b2e283db4c55320a8ae08d67bf35f18da4182899fbd1c9ff5c2ea`

`record-observations.json` and `record-report.json` are sufficient for detached
mechanical report verification. The 48 `runs/**/model.tape.json` files are the
credential-free provider tapes required for deterministic replay. Product
databases and logs are deliberately excluded.

From the repository root, rebuild the exact product binaries and verify the
record report:

```bash
./product/enterprise-web/build-comparison.sh \
  benchmarks/v01-enterprise-web-development/bin

go run ./cmd/domainry-evaluation verify-report \
  -observations benchmarks/v01-enterprise-web-development/baselines/v0.1.156-tape-v27/record-observations.json \
  -report benchmarks/v01-enterprise-web-development/baselines/v0.1.156-tape-v27/record-report.json
```

Replay into new exclusive output paths after exporting the four Web principal
environment variables named by the suite:

```bash
go run ./cmd/domainry-evaluation run \
  -suite benchmarks/v01-enterprise-web-development/baseline.v0.1.156-tape-v27.suite.json \
  -output-root /new/domainry-v156-replay \
  -observations /new/domainry-v156-replay/observations.json \
  -report /new/domainry-v156-replay/report.json \
  -model-mode replay \
  -replay-root benchmarks/v01-enterprise-web-development/baselines/v0.1.156-tape-v27
```

Replay intentionally misses only the suite's `live_model_execution` release
gate; its arm and paired metrics must match the record report exactly.
