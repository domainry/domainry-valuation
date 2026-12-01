# Agent v0.1.158 V03 development baseline

This directory freezes the minimal replayable evidence for the Enterprise Web
V03 development comparison of candidate Agent `v0.1.158` against the suite's
fixed previous arm. It is development evidence, not a Holdout release result.

The live record matrix completed all 48 attempts (8 cases × 2 arms × 3
repetitions). Both arms passed 24/24 tasks and 75/75 requirements. The candidate
had zero omissions, incorrect completions, invalid acceptances, forbidden
effects, repeated effects or paired regressions, and recovered all 3/3 injected
failures. V03 additionally proves model-driven cancellation of the exact source
delegation, dependent-subtree invalidation and independent-sibling isolation.

Frozen identities:

- suite canonical SHA-256: `517c06950fb9ae503d4c07630c76893d3a24b321255b49b31bb2530c4904e975`
- suite file SHA-256: `0550c624bbd9c9d97a6b335d9ad1de8c2eb808cdfdbbdcf520a6e8fec3ceff05`
- dataset SHA-256: `599958bdad74093fabd9f595593dc924af75c1315ad7ae08d9d47451fb9408ae`
- method SHA-256: `42980e6d2d81b0abe4d8014b0b68ae5c1092876643b8192eb0f23b97f41777c3`
- record report evidence SHA-256: `95c820858f072da958786e60c8f1ea10b5ee6e4d68565ed3b89ab0cde33ef25d`
- observations file SHA-256: `1f63aa1f4f48c0e4f2d5bb3c45260c3a5790a87314491217ffa94a665c2bdda5`
- report file SHA-256: `8dc37812b69e681ef56f6be7654a1bfc8a90910f57fbece82f74d943219f135f`

Compared with the fixed previous arm, candidate model calls are `110 / 146`,
executed tools `62 / 79`, input tokens `716542 / 990381`, cost micros
`79133 / 115719`, and p95 task-Harness duration `9692 / 33497` ms.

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
  -observations benchmarks/v01-enterprise-web-development/baselines/v0.1.158-v03-tape-v01/record-observations.json \
  -report benchmarks/v01-enterprise-web-development/baselines/v0.1.158-v03-tape-v01/record-report.json
```

Replay into new exclusive output paths after exporting the four Web principal
environment variables named by the suite:

```bash
go run ./cmd/domainry-evaluation run \
  -suite benchmarks/v01-enterprise-web-development/baseline.v0.1.158-v03-tape-v01.suite.json \
  -output-root /new/domainry-v158-v03-replay \
  -observations /new/domainry-v158-v03-replay/observations.json \
  -report /new/domainry-v158-v03-replay/report.json \
  -model-mode replay \
  -replay-root benchmarks/v01-enterprise-web-development/baselines/v0.1.158-v03-tape-v01
```

Replay intentionally misses only the suite's `live_model_execution` release
gate; its arm, category and paired metrics match the record report exactly.
