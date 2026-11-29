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
