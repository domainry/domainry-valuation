# V01 frozen holdout corpus

This split is distinct from the visible development tasks while preserving the
same seven capability categories and mechanical method. Do not edit a case,
prompt, verifier, budget or gate after inspecting a result. Any intentional
change creates a new holdout version and new dataset/method hashes.

Before sealing, place `domainry-current`, `domainry-previous`, and
`domainry-evaluation-verifier` in `bin/`, using the same reproducible build
procedure documented by the development split. The suite already freezes the
live-probed `gpt-6-sol` route and its hash-pinned official price derivation;
review that evidence and then seal once. A release report must come from
`record` mode; replay is diagnostic and fails the frozen
`require_live_model` gate.
