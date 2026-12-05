---
name: community-arch-design
description: Package boundaries and layering for community kernel work.
seal_hash: e34994db927eae986f55cf81ed4e892c80dfb7ea99dfda799ad9918b595d4b17
seal_version: 1.0.0
seal_issuer: system:cli
seal_date: 2026-12-04T17:04:14-08:00
---

# System Architecture and Package Boundary Design

## Objective
Govern architectural evolution, maintain clean package boundaries, and prevent cyclic dependencies.

## Architectural Guidelines
1. **3-Tier Layering Model**:
   - Layer 1 (Microkernel): Pure graph, plane routing, IPC, scheduler (`pkg/kernel`).
   - Layer 2 (Standard Library): Core DNA governance schema (`pkg/dna`).
   - Layer 3 (Profiles/Apps): Domain specializations (`pkg/profiles`).
2. **Quarantine Enforcement**:
   - AST compilers, macros, and spec-driven generators must reside exclusively in `internal/codegen`.
   - Runtime packages must never import quarantined internal packages.
3. **Vendor-Neutral Core & Thin Adapter Boundary**:
   - Core/generic kernel packages (`pkg/scheduler/`, `pkg/community/`, `pkg/primaryorch/primaryorch.go`, `pkg/workflow/`, `pkg/storage/`) MUST remain 100% vendor-neutral and MUST NOT hardcode AI host/vendor-specific logic, flags, or binary names (e.g., `claude`, `cursor`, `antigravity`).
   - All vendor-specific interoperability (CLI flags, hook JSON schemas, wake transports, permission postures) MUST live in thin, registered adapter modules (e.g., `pkg/primaryorch/claude_code_adapter.go`, `pkg/agentonboard/prime.go`) that implement generic core interfaces/bindings.
4. **Architectural Decision Records (ADRs)**:
   - Document significant architectural changes with permanent epistemic lineage.
