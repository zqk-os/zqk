# ADR: Bounded `zqk object park` Cluster Closure at Lineage Hubs and Oversize-Cluster Refusal

- **Status:** Accepted
- **Date:** 2026-12-26
- **Scope:** `pkg/lifecycle/stage_membrane.go`, `pkg/lifecycle/stage_membrane_bounds.go`, `cmd/zqk/object/park.go`, `.zqk/cli/specs/object/park_command.yaml`
- **Related ADRs:** [ADR_OBJECT_PARK_DRYRUN_REASON_AND_BOOTSTRAP_SPEC_PARITY.md](./ADR_OBJECT_PARK_DRYRUN_REASON_AND_BOOTSTRAP_SPEC_PARITY.md)

---

## Context

A dry-run park of three stale grooming plans computed a frozen tree of about 800 objects, including the in_progress lead plan. The plans' backlog items shared one epic and one milestone with many other plans. `lifecycle.PlanStageMembraneHop` admitted the epic as a prune member, and prune mode expanded the reverse dependents of every object it loaded, members or not. The walk therefore fanned out from the hubs to every sibling plan. The hop was refused only because one sibling backlog item sat under the in_progress lead plan. Without that impediment, park would have archived unrelated live work.

---

## Decision

1. **Hubs are traversal boundaries.** Outside `shared` mode, a non-seed goal, milestone, mission, vision, epic, workstream, roadmap, strategic plan, persona, or policy is never a member and is never traversed through. It is reported under `boundaries` with reason `lineage_hub`. Lineage kinds still produce `lineage_parents` rollups.
2. **Only members are bridges.** A loaded object that is not a hop member (for example a sibling plan in prune mode, or a lineage trunk in cluster mode) is no longer expanded.
3. **Shared story objects stay.** After each walk, every traversed non-seed object is checked for a *live owner outside the hop*. An owner is a linked object (in either direction) of a higher story rank: plan > backlog item > requirement > criteria > test case. It is live unless it is archived or already at the target status. A shared object is excluded, the walk is redone without traversing through it, and the loop repeats until no new exclusions appear. Exclusions only grow, so the loop terminates. Excluded objects that the final walk reaches are reported under `boundaries` with reason `shared_with_live_owner` and the `owner_id` that keeps them.
4. **Deferred read failures.** A required ref that cannot be read fails the hop only if the final bounded walk still reaches it. The smallest failing id is reported, so the result is deterministic.
5. **Size guard.** `object park` reports `cluster_size` (members that change status), `cluster_limit`, `blast_radius`, and `boundaries`. When `cluster_size` exceeds `--max-cluster` (default `lifecycle.DefaultMembraneClusterLimit` = 100), dry-run and apply both refuse with a wrapped `*lifecycle.MembraneClusterLimitError` unless `--confirm-cluster` is passed. A non-positive `--max-cluster` is rejected.

Complete plans of BLIs pulled in through a cluster are still co-seeded on archive (the complete↔complete deadlock fix). `shared` mode (workstream, roadmap, strategic plan seeds) keeps its seed-only walk and live-lane guard.

---

## Invariants & Fail-Closed Boundaries

1. Parking a set of plans never changes the status of a hub, a sibling plan, or a sibling plan's backlog item.
2. A requirement, criterion, or test case that a live owner outside the parked set still references keeps its status.
3. Dry-run and apply compute the same plan and return the same typed error for oversize clusters, blocked hops, and missing required refs.
4. Behaviour of existing lifecycle, park, and promote hops is otherwise unchanged. The exception is prune from a goal, which no longer archives the milestones beneath it because milestones are hubs.

---

## Verification

- `go test -race -count=2 ./pkg/lifecycle/` includes the three-stale-plan over-sweep fixture, per-hub boundary tables, shared-owner tables, and cluster-limit tables.
- `go test -race -count=1 ./cmd/zqk/object/ -run 'Park'` covers `--max-cluster` and `--confirm-cluster` refusal and admission with no mutation on refusal.
