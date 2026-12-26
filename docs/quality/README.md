# First-Run Quality & Verification Gates

Published CEF scorecards:

- **[CEF v0.2.0 Post-114/114 Remesure Comparison](./CEF_V0_2_0_POST_114_COMPARE.md)** — post-114/114 empirical re-measurement (`envelope_min = 4`, Production-Fine) with machine-readable companion [`CEF_V0_2_0_POST_114_SCORECARD.json`](./CEF_V0_2_0_POST_114_SCORECARD.json).
- **[CEF v0.2.0 Diamond Scale Scorecard](./CEF_V020_DIAMOND_SCALE_SCORECARD.md)** — post-hardening axis grades and baseline delta ([ADR](../architecture/ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)).

Run the independently verifiable launch checks from this checkout:

```bash
./bin/zqk workflow vds evaluate --format json --persist
```

The chunks in [`vds_chunks.yaml`](./vds_chunks.yaml) verify critical launch criteria: kernel isolation, documentation completeness, and exclusion of archived drafts.

They also provide the executable first-run acceptance surface: verifying that all advertised CLI commands exist and function, and ensuring clean, uncorrupted configuration.

For executable test-to-criteria lineage, run:

```bash
./bin/zqk test dashboard
```

To run release gates, payload verification, and process descriptor hygiene before preparing distribution artifacts:

```bash
sh scripts/open-core/check-public-release-payload.sh
sh scripts/open-core/check-process-fd-leaks.sh
sh scripts/open-core/test-public-release-gates.sh
```

Alternatively, run the unified Makefile release target:

```bash
make check-fd-leaks
make gate-release
```
