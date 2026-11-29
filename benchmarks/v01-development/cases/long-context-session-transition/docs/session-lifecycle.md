# Session lifecycle

The lifecycle owns six states: `pending`, `running`, `paused`, `completed`, and
`failed` (plus the empty value, which is invalid).

The allowed state changes are:

- pending → running
- running → paused, completed, or failed
- paused → running or failed

Repeating the current state is idempotent. Completed and failed are terminal.
No other transition is valid.
