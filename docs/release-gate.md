# Live Agent release gate

The release authority is `domainry-evaluation gate`, not the deterministic
fixture gate inside `domainry-agent`. The fixture gate remains a fast component
regression; it does not execute a released headless binary against a model.

A release orchestrator must provide one isolated task container or VM per
case/arm/repetition. Only the case workspace, prompt and pinned binaries may be mounted.
The model credential is injected into the Agent process, while the verifier is
started without it. The orchestrator may set
`DOMAINRY_AGENT_OUTER_SANDBOX=1` only after that boundary exists; the flag is an
attestation and never creates isolation by itself.

The gate sequence is:

1. Build candidate, baseline and verifier with `-trimpath -buildvcs=false`.
2. Replace the template's non-routable model identity and zero pricing.
3. Seal the package once; asset drift after sealing is an error.
4. Run the full matrix with `-model-mode record` and retain its `0600` tapes.
5. Invoke `domainry-evaluation gate -input observations.json -artifacts-root <run-root>`.
6. Publish the sealed suite, observations, report and artifact hashes together.

`gate` exits 2 for invalid provenance, 1 for a valid but failed benchmark, and
0 only for a mechanically passing, recorded, frozen holdout. Replay can
diagnose deterministic regressions but cannot authorize a release.
