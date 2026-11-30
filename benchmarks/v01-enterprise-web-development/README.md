# Enterprise Web V01 development corpus

This visible development corpus exercises a complete Enterprise Web Agent. It
is not a Coding Agent benchmark. Every case starts a fresh product process and
uses only its public HTTP boundary.

`suite.unsealed.json` freezes the live-probed `gpt-6-sol` Responses route and
its hash-pinned official price derivation, but it is not runnable until the
complete product artifacts are present. Provide two product adapter
executables under `bin/`, build `domainry-enterprise-web-verifier` into the
same directory, review the pricing evidence, then run
`domainry-evaluation seal`.

The evaluation-owned implementation lives in `product/enterprise-web`. Run
`product/enterprise-web/build-comparison.sh <bin-directory>` to build both arms
from the same current adapter source. The script restores the previous arm's
pinned Agent and Runtime behavior, while using the minimal interface-only SDK
revision that can express the candidate's interactive output contract. That
SDK revision declares the contract but predates the durable correction state;
the previous Agent therefore receives the same product definition and still
cannot enforce or repair it. This keeps the product adapter, task, model and
budget identical without adding a legacy source branch or attributing an
adapter difference to the Harness. Freeze all three executable hashes.
Building the products is configuration validation, not a benchmark run.

The product adapter receives a public fixture directory through
`DOMAINRY_EVALUATION_PRODUCT_FIXTURE`. The separately pinned files under
`expectations/` are evaluator-only gold data and are never copied into that
directory or passed to the product process.

The long-context case also owns a hash-pinned, evaluator-only pressure file
under `inputs/`. Five legal same-session turns establish history below the
frozen boundary; the final turn injects the same 3,300-byte no-fact payload and
must report exactly one `context_compactions` event. After compaction the Agent
must retain the public task intent, re-read the currently authorized business
record, and return only its current fact with source evidence. The product
contract test reads this exact file, so changing its byte pressure requires an
explicit suite reseal and revalidation of the threshold behavior.

For the local SQLite adapter, the suite host credential must bootstrap
`admin@example.com` with `Domainry!123` and persist
`must_change_password=false`. Case-specific actor credentials are additional
principals; they do not replace that fixed administrator.

Efficiency is gated on joint-success pairs rather than all attempts. The
complete joint-success aggregate allows at most 5% growth in calls, tokens and
cost and 10% in p95 task-Harness latency. Each three-repetition category
uses a predeclared 15% ceiling (20% for model-issued function calls and p95)
plus a practical-significance allowance equivalent to at most one additional
model/tool call, 5,000 input tokens, 5,500 total tokens, 5 seconds p95 or
10,000 cost micros per joint-success task. A category fails only if it exceeds
both limits. This catches material local regressions without treating one
stochastic extra model round as a release failure. These limits are frozen
identically in the holdout template before holdout execution; raw all-attempt
ratios remain diagnostic and cannot make an early failure look efficient.

The seven cases describe the Enterprise contract exercised by the
evaluation-owned product adapter. Only a sealed record-mode matrix is a
measured product result; source inspection, adapter builds and unit tests are
not benchmark evidence.
