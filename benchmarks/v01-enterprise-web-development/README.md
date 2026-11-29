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
complete pinned Agent/SDK/Runtime dependency boundary, then builds the
independent verifier. This prevents a transitive dependency upgrade or
adapter-contract change from being misreported as a Harness regression or
improvement. Freeze all three executable hashes. Building the products is
configuration validation, not a benchmark run.

The product adapter receives a public fixture directory through
`DOMAINRY_EVALUATION_PRODUCT_FIXTURE`. The separately pinned files under
`expectations/` are evaluator-only gold data and are never copied into that
directory or passed to the product process.

For the local SQLite adapter, the suite host credential must bootstrap
`admin@example.com` with `Domainry!123` and persist
`must_change_password=false`. Case-specific actor credentials are additional
principals; they do not replace that fixed administrator.

The seven cases deliberately describe a target Enterprise contract. The
current Verdent Enterprise composition has conversations disabled and no Agent
entrypoint, so these files must not be presented as a measured product result.
