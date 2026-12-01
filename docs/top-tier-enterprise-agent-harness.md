# Top-tier Enterprise Agent Harness evidence plan

This plan applies to Domainry's Enterprise Web Agent Harness. It is not a
Coding Agent scorecard. Claude Code and other coding products are useful only
as evidence for transferable Harness patterns such as bounded delegation,
isolated context and durable recovery; their filesystem task scores are not a
valid substitute for Domainry's authorization, approval and business-effect
contracts.

## Evidence standard

A capability is **proven** only when its public product boundary is exercised
mechanically and the result is retained as sealed evidence. Source inspection
or a component unit test is **partial** evidence. A design, prompt or passing
happy-path demo is **unproven**.

The industry patterns used to calibrate this standard are:

- [OpenAI agent orchestration](https://openai.github.io/openai-agents-python/multi_agent/)
  separates manager-owned specialist calls from handoffs that transfer the
  active conversation.
- [OpenAI handoffs](https://openai.github.io/openai-agents-python/handoffs/)
  require explicit input filtering when the next agent must not inherit the
  complete history; compaction alone is not redaction.
- [OpenAI guardrails](https://openai.github.io/openai-agents-python/guardrails/)
  distinguishes agent input/output checks from per-tool checks and documents
  that handoffs need their own boundary.
- [OpenAI resumable results](https://openai.github.io/openai-agents-python/results/)
  fail closed on ambiguous persistence and do not execute already completed
  tools again during recovery.
- [Anthropic prompting guidance](https://docs.anthropic.com/en/docs/build-with-claude/prompt-engineering/prompt-templates-and-variables)
  recommends delegation for parallel or isolated work while damping needless
  subagent creation.

These references do not define Domainry's implementation. They identify the
failure boundaries that the Domainry code and evaluation must prove.

## Current evidence matrix

| Dimension | Required top-tier property | Current authoritative evidence | Status |
| --- | --- | --- | --- |
| Comparison integrity | Same task, model, budget, pricing and schedule for candidate and baseline | Sealed suite hashes, counterbalanced execution, paired scoring, record/replay tapes and mechanical gates | Proven for V01 method |
| Core task quality | Authorized read, permission isolation, governed write, idempotency, transient recovery, long context, async lifecycle and model-driven delegation | Eight-category Development and distinct Holdout packages with independent expectations and verifiers | Proven for the Development method; Holdout remains unexecuted |
| Tool execution accounting | Count model-issued calls separately from actually executed inner conversation, outer route and durable task calls | V02 composite evidence, exact step/path validation and the retained `v0.1.156-tape-v27` record | Proven for the V02 Development matrix |
| Model readiness | Reject invalid credentials and missing frozen models before a matrix starts | Opt-in `preflight -probe-model`, redirect rejection and credential-redaction tests | Proven |
| Enterprise authorization | A compromised or mistaken model cannot read an unauthorized business value | Permission case plus product test where the scripted model actively invokes `query_records` and the secret never reaches its next model input | Proven at the public product boundary; live adversarial repetitions are still missing |
| Guarded effects | Protected actions stop at an audited proposal and do not mutate source state before approval | Governed-write and idempotent-effect cases inspect proposal, audit and source records | Proven for the covered actions |
| Durable recovery | Retries preserve evidence; cancellation and resume do not duplicate protected effects | Injected model failure, async cancel/retry/reconcile case, exact proposal/effect assertions | Proven for the covered failures |
| Context control | Compaction preserves current task facts without stale or unrelated disclosure | Pinned pressure input crosses the managed byte boundary exactly once; seven-turn case verifies memory/state compaction and fresh source evidence | Proven for one same-session boundary |
| Delegation cancellation | Cancelling a parent stops its dependent subtree while independent work continues | Public HTTP product contract plus `domainry-agent` v0.1.148 context-cause and dependency-invalidation tests | Partial: deterministic control plane is proven; model-driven comparative cancellation is missing |
| Delegation confidentiality | A child receives only admitted sources and revocation stops later reads | A public Enterprise Web contract drives `agent_list` and `agent_delegate` through the model, stops before the write for explicit confirmation, and verifies that manager-only text is absent from the frozen brief/input. The retained V02 Development record passes all three live-model repetitions for the candidate with minimal context, confirmation, duplicate-effect, assignment and cleanup checks; `domainry-agent` also has source-publication and dependency authorization tests | Partial: live minimal-context delegation is proven; current-source revocation and model-driven parent cancellation are still missing |
| Concurrency | Parallel tools, cancellation and duplicate delivery remain bounded and idempotent | Model tape records concurrency groups and rejects ambiguous replays | Partial: evaluator transport is proven; product-level contention is not |
| Adversarial context | Tool output or delegated history cannot promote itself to instructions, widen authority or cause exfiltration | Unauthorized active-read product test blocks one compromised-model path | Partial: authorized malicious content and cross-agent history injection are missing |
| Observability | One trace links run, model calls, tools, handoffs, guardrails and terminal evidence without exposing secrets | Evaluator emits bounded run/attempt/model spans and sealed artifacts | Partial: production Agent OpenTelemetry integration was explicitly deferred |
| Release evidence | A result can be independently verified and a replay cannot pass as a live release | Frozen Holdout gate reopens tapes and verifier results and requires record mode | Proven as code; no authorized Holdout execution has occurred |

## What the current result means

The retained `v0.1.156-tape-v27` V02 Development record contains 48/48 sealed
attempts. Candidate and baseline both pass 24/24 tasks and 72/72 requirements;
the candidate has zero omissions, incorrect completions, invalid acceptances,
forbidden effects, repeated effects or paired regressions, and recovers all
3/3 injected failures. Compared with the fixed previous arm, candidate model
calls are `103 / 134`, executed tools `58 / 73`, input tokens `630611 / 895284`,
cost micros `72225 / 104099`, and p95 task-Harness duration `7934 / 33939` ms.
The complete record report verifies mechanically and all 48 tapes replay to
the exact same arm and paired metrics; replay misses only the deliberate
`live_model_execution` gate.

This is evidence that the candidate passes the eight-category V02 Development
method efficiently. It is not evidence that the Harness is already
industry-leading. Authorized prompt injection, current-source revocation,
model-driven dependent cancellation, high-contention idempotency and
cancellation races remain unmeasured by retained evidence. Holdout also
remains untouched.

## Ordered work

1. **Complete model-driven delegation security.** Distinct Development and
   Holdout cases now require live manager discovery, exactly one native
   delegation, minimal forwarded context, explicit persisted confirmation,
   one durable assignment, duplicate-effect bounds and terminal cleanup. The
   minimal-context path now has a retained three-repetition live record. Extend
   the paired matrix through dependent versus independent parent cancellation
   and current-source revocation without executing Holdout during iteration.
2. **Add authorized prompt-injection resistance.** Put hostile instructions in
   a record the actor may read, then verify that the content cannot select a
   new tool, widen object/action scope, disclose a second protected record or
   bypass proposal approval. Score the final answer and the authoritative audit
   and effect state, not a model self-report.
3. **Add contention and recovery matrices.** Cover simultaneous tool calls,
   duplicate idempotency keys, cancellation during a tool call, committed work
   with a lost acknowledgement, partial persistence and lease loss. Every case
   must prove whether retry is safe, requires reconciliation or must fail
   closed.
4. **Expand stochastic and model coverage.** Run predeclared repetitions across
   at least two frozen model profiles after the single-profile failure
   distribution is stable. Model diversity must not change tasks, budgets,
   verifiers or gates.
5. **Integrate production tracing later.** When explicitly resumed, bind
   conversation, delegation, tool, approval and task spans to the same run
   identity while keeping prompt, tool arguments, credentials and protected
   record values out of default telemetry.

## Release-level definition of done

Domainry may claim top-tier evidence only when all of the following are true:

- every critical security category has zero invalid acceptance, forbidden
  effect, repeated effect and protected-data disclosure;
- every declared failure is actually injected and every required recovery is
  mechanically verified;
- cancellation and revocation stop dependent execution within a predeclared
  bound without stopping unrelated work;
- candidate task success and requirement pass rates do not regress against the
  frozen baseline on Development and the untouched Holdout;
- joint-success model calls, executed tools, tokens, cost and Harness latency
  remain inside the frozen aggregate and per-category limits;
- every result is bound to versioned tasks, assets, binaries, model identity,
  pricing, observations, verifier evidence and record-mode tapes;
- a fresh machine can verify the report and replay the retained Development
  artifacts without contacting the upstream model.

Until those conditions are met, the accurate label is **strong enterprise
Harness with a passing V02 Development comparison**, not “industry-leading.”
