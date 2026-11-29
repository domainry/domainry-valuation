# V01 development corpus

This is the visible development split for the live, black-box coding-agent
benchmark. It contains seven repository tasks. The Agent sees only each copied
repository and its prompt; hidden tests are embedded in
`domainry-evaluation-verifier` and run after the Agent exits.

Before sealing, place these three binaries in `bin/`:

- `domainry-current`: the candidate `domainry-agent-headless` build;
- `domainry-previous`: the frozen baseline build;
- `domainry-evaluation-verifier`: built from
  `cmd/domainry-evaluation-verifier` at the same evaluator commit.

The first packaged comparison uses Runtime commit `152b5be3` as the candidate
and Runtime commit `e2cac274` (which pins Agent commit `8b39ce48a953`) as the
baseline. Build with `-trimpath -buildvcs=false`; obtain the historical source
with `git archive`, not a branch or worktree. The sealed executable hashes, not
these human-readable commit labels, are the run authority.

The checked-in suite freezes the live-probed `gpt-6-sol` Responses route,
budget and hash-pinned price derivation. Review that evidence, place the three
binaries, then run `domainry-evaluation seal`. Blank executable and corpus
hashes still prevent the source template from being mistaken for an executed
benchmark.
