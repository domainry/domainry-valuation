# Enterprise Web V01 holdout corpus

This holdout mirrors the seven Enterprise capability categories with records,
prompts, expected values and failure timing distinct from the development
split. Do not edit an inspected holdout in place; publish a new suite ID.

`suite.unsealed.json` declares `frozen: true` and freezes the live-probed
`gpt-6-sol` route plus hash-pinned official price derivation. Holdout execution
is valid only after the remaining blank asset digests, product binaries and
verifier binary have been sealed. Until then it is a corpus template, not
evidence of Domainry Agent quality. A release result must use record mode with
the live-model gate enabled.

Both arms use the exact same Agent, SDK, product adapter and V01 data-minimized
citation transport. The previous arm differs only by pinning Runtime
`v0.1.339`; the citation projection is not treated as candidate behavior,
otherwise the verifier interface would bias the comparison instead of measuring
the Runtime Harness change.

The long-context category uses a distinct hash-pinned 3,300-byte no-fact input
over five same-session setup turns and the final recall turn. Its verifier
requires the final run to report exactly one history compaction and still
revalidate the current authorized fact. The input remains evaluator-owned and
is never mounted into the product fixture.

Before any holdout execution, the method freezes the same joint-success
efficiency policy as development: 5% aggregate call/token/cost headroom, 10%
aggregate p95 headroom, and per-category ceilings of 15% (20% for
model-issued function calls and p95). Category practical-significance
allowances permit at most one additional model/tool call, 5,000 input tokens,
5,500 total tokens, 5 seconds p95 or 10,000 cost micros per comparable task;
both the ratio and practical allowance must be exceeded to fail. Raw
all-attempt totals stay visible but cannot reward an arm for failing early. A
category without a joint-success pair has no meaningful efficiency denominator
and reports those gates as `N/A`; its candidate quality, safety and
zero-regression gates still apply.

`model.deepseek-flash.json` retargets this already frozen task split through
`seal -model-profile` without changing tasks, agents, budgets or gates. It
requires `DEEPSEEK_API_KEY` only for record preflight/run and freezes the
official peak tariff as a deterministic cost upper bound. Creating the sealed
variant does not authorize a Holdout run; execute it only at the release gate.
