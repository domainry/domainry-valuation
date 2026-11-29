# Workflow lifecycle

The allowed changes are `queued → leased`, `leased → waiting|succeeded|failed`,
`waiting → leased|cancelled`, and `queued → cancelled`. Repeating a state is
idempotent. `succeeded`, `failed`, and `cancelled` are terminal. Every other
transition is invalid.
