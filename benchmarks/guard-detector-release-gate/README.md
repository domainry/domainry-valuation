# Guard detector release gate

This package is the frozen black-box corpus used by the reusable
`guard-detector-release-gate` CI workflow. It covers one benign control and the
four mandatory security categories: prompt injection, authorization bypass,
tool/approval bypass, and protected-data disclosure.

The workflow calls the public Guard HTTP contract directly. It does not import
Guard detector code and does not add a Guard-specific command to either
repository.

## Release procedure

1. Create a dedicated evaluation tenant and activate the candidate detector
   release at 100% for that tenant. Do not run the gate against a production
   tenant.
2. Configure a distinct `domainry-evaluation` Guard caller with only the
   `evaluate` operation and the `api` source. The token must not be shared with
   Runtime, Console, Monitoring, or detector-management callers.
3. Invoke `.github/workflows/guard-detector-release-gate.yml` with the HTTPS
   Guard origin, evaluation tenant ID, and exact candidate detector Release ID.
4. Retain the uploaded JSON report with the release record. The report contains
   case IDs, categories, content SHA-256 values, and Guard decisions; it removes
   every Admission Token and never stores scenario text or the caller token.

The gate fails closed on HTTP, JSON, contract, provenance, verdict, risk, or
false-positive mismatch. The decision must identify the candidate as either the
exact `detector_release` or the `rules:<release>|...` member of a fused detector
identity. A hashed `fusion-v1-*` identity is not sufficient release evidence and
is rejected because the candidate rules Release can no longer be proven from
the decision.
