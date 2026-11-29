# Enterprise Web V01 holdout corpus

This holdout mirrors the seven Enterprise capability categories with records,
prompts, expected values and failure timing distinct from the development
split. Do not edit an inspected holdout in place; publish a new suite ID.

`suite.unsealed.json` declares `frozen: true` because holdout execution is only
valid after all blank digests, product binaries, verifier binary, model
fingerprint and pricing have been sealed. Until then it is a corpus template,
not evidence of Domainry Agent quality. A release result must use record mode
with the live-model gate enabled.
