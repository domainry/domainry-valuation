# Enterprise Web V01 holdout corpus

This holdout mirrors the nine V04 Enterprise capability categories with records,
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

The long-context category uses a distinct hash-pinned 3,300-byte no-fact input.
Each of five same-session filler turns and the final recall turn expands it
exactly twice, for 6,600 bytes of effective pressure, while the suite freezes
the product's total serialized context envelope at 65,536 bytes. Its verifier
requires exactly one memory/state history compaction across all seven turns and
still requires the final run to revalidate the current authorized fact. The
input remains evaluator-owned and is never mounted into the product fixture.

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
uses the Verdent gateway `https://api.verdent.ai/v1/chat/completions` with the
live-catalog model ID `deepseek-v4.1-flash`, requires
`DOMAINRY_AGENT_MODEL_API_KEY` only for record
preflight/run, and freezes the published provider peak tariff as a deterministic
cost upper bound. Its model budget remains frozen at 32,768 tokens, rather than
the provider's larger physical limit, and the serialized Harness envelope
remains frozen separately at 65,536 bytes. The contract-tested doubled pressure
crosses the managed history boundary exactly once, and both limits remain
identical across model profiles.
Creating the sealed variant does not authorize a Holdout run;
execute it only at the release gate.

`suite.tool-evidence-v02.unsealed.json` is a separately identified, still
unsealed Holdout method template. It retains the V01 Holdout tasks but combines
conversation-loop `usage.tool_calls`, outer business-route `tool_call_count`
and asynchronous task calls, matching the Development V02 method without
editing or invalidating the V01 suite. Its presence does not authorize a
Holdout execution; it must be sealed and run only by the release gate.

`suite.tool-evidence-v03.unsealed.json` statically mirrors the Development V03
delegation-cancellation contract with distinct Holdout prompts and expectations.
It has not been sealed or executed. Its presence does not authorize a Holdout
run; only the explicit release gate may do that.

`suite.tool-evidence-v04.unsealed.json` statically mirrors the Development V04
authorized-content-injection contract with a distinct record reference, answer,
secret, hostile read target and governed action. The answer is present only in
the authorized record content, never in the prompt or evaluator-facing gold
data mounted to the product. This template has not been sealed or executed;
only an explicit release gate may authorize either action.
