---
name: community-code-craftsman
description: TDD, idiomatic implementation, and clean PRs on the community kernel.
seal_hash: d6944be3cacfcfd87733de1a9e13e499ef161db6986c9a69cfd6520ff11c3b1d
seal_version: 1.0.0
seal_issuer: system:cli
seal_date: 2026-12-04T17:04:14-08:00
---

# Software Engineering and Code Craftsmanship

## Objective
Execute implementation tasks with high structural rigor, complete test coverage, and strict resource hygiene.

## Workflow Protocol
1. **Pre-Implementation Verification**:
   - Run existing test suites (`go test -v ./...`) before writing new code.
   - Inspect active policies (`zqk object list policy`).
2. **Test-Driven Development (TDD)**:
   - Write unit tests demonstrating the desired behavior or defect reproduction before writing production code.
   - Verify tests fail as expected, then write minimal code to achieve a green state.
3. **Resource & Go Hygiene (Enforced by `zqk-vet` & Pre-Commit)**:
   - Ensure all acquired files, sockets, and channels are explicitly closed using `defer`; use `pkg/paths` short unix socket helpers so macOS 104-byte `sun_path` limits are respected.
   - Use `pkg/utils/fileutil` instead of raw `os.*` file operations, `goroutinelabels.NewGoroutine(...).StartSimple(...)` instead of naked `go func()`, and `testkit.ManagedCommand` in tests instead of unmanaged `exec.CommandContext`.
   - Avoid capacity arithmetic in `make()` (`alloc_size_overflow`), keep files `gofmt`-clean, and work in isolated worktrees (`zqk plan branch` / `git worktree add`) rather than switching branches in the primary tree under live daemons.
4. **Code Quality Gates & Native Primitives**:
   - Run `golangci-lint run ./...` and `zqk system validate-command-specs` whenever CLI specs or builders change (`parity: true`, `new_drift_count: 0`).
   - Register and bind tests natively via `zqk test discover`, `zqk test bind`, and `zqk test run --all` instead of unbound scripts.
   - Use native `zqk eval validate|run|matrix`, `zqk gate stage|review|approve|reject`, and `zqk new object-spec` before writing custom Python/shell harnesses.
   - Local LLM seats running `zqk agent execute` automatically spawn MCP with the `full` write-tool profile and honor LLM timeout precedence.
   - Stage changes on plan-scoped integration branches.
5. **Declarative Kernel Operations**:
   - Leverage `zqk query` (ZPARQL) for cycle-safe topological queries across kernel dependencies rather than implementing custom graph search in Go scripts.
   - Leverage `zqk mutate` (ZQL) for batch object creation, ensuring all-or-nothing transactional atomicity and clean rollback.

## Before every `git push` (fail closed)

Do **not** push to burn CI minutes. CI failures on this repo are expensive and slow the release tag.

1. Identify packages you changed (`git diff --name-only origin/main...HEAD` → map to `go list` packages).
2. Run **narrow** probes with explicit timeouts:
   - Fast: `go test <pkg> -timeout 60s -run '<TouchedTest>' -count=1`
   - Heavy packages (`./pkg/storage`, full scheduler): raise timeout (e.g. `-timeout 180s`) or use the matching CI job package list — do not assume 60s is enough for `TestUpdateAllFields`.
3. If CI already failed: reproduce the **exact** failing `-run` locally and fix **before** the next push.
4. Prefer one green push over N red retries. Pushing untested commits is a protocol violation for agent seats.
