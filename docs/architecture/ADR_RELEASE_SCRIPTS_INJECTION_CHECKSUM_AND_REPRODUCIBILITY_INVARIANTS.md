# ADR: Release Scripts Injection, Checksum Ordering, and Cross-Platform Reproducibility Invariants

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** `scripts/install.sh`, `scripts/package-community.sh`, `scripts/generate-openvex.sh`, `scripts/build-bootstrap-archive.sh`, `scripts/scan-secrets.sh`, `scripts/open-core/*.sh`, `scripts/open-core/*.py`

## Context

Release distribution, container entrypoints, and CI verification scripts execute in privileged developer, CI runner, and end-user (`curl | sh`) environments. A systematic audit across the `scripts/` and `scripts/open-core/` fleet uncovered recurring classes of shell and Python defects:

1. **Inline Interpreter Injection (`python3 -c "... '$VAR' ..."`):** Interpolating shell variables (file paths, output paths) directly inside double-quoted `python3 -c` strings allows single quotes or `$` expansions in paths to inject arbitrary Python code (`generate-openvex.sh`, `flip-public-launch.sh`).
2. **Manifest Trust Ordering & Checksum Filename Mismatches:** Saving fallback community archives under the primary archive filename (`zqk_...`) breaks `_verify_archive_sha256` lookup against `checksums.txt`, and verifying archive SHA-256 digests before verifying the Cosign signature of `checksums.txt` trusts unsigned manifest contents (`install.sh`). Similarly, broad wildcard matching in `update-homebrew-formula.sh` can capture multi-line SHA-256 values from dual-archive manifests.
3. **Predictable Temp Paths & Environment Clobbering:** Using predictable `/tmp/zqk-*` or `/tmp/...$$` paths risks collision/symlink races, and overwriting the POSIX `TMPDIR` variable in `install.sh` corrupts downstream tool invocations (`mktemp`, `go build`, `tar`).
4. **Word-Splitting, Missing `--` Terminators, and Sidecar Orphaning:** Unquoted `$MD_FILES` / `$PATHS` expansions break on spaces and expand globs (`check-doc-links.sh`, `check-doc-cli-coherency.sh`, `check-g15-studio-id-scrub.sh`), `grep` calls without `--` allow leading-dash flag injection (`scan-secrets.sh`), and `exec` in `entrypoint-standalone.sh` discards the `EXIT` trap that cleans up `llama-server`.
5. **Cross-Platform Reproducibility & Coverprofile Deduplication:** BSD-only `date -u -r "$SOURCE_DATE_EPOCH"` silently falls back to wall-clock time on GNU/Linux CI runners (`package-community.sh`, `generate-openvex.sh`), and naive coverprofile summation double-counts statements across merged multi-package profiles (`generate-coverage-summary.py`).

## Decision

All shell and Python automation under `scripts/` MUST enforce the following fail-closed invariants:

### 1. Zero Inline Interpreter Variable Interpolation
- Never interpolate shell variables into `python3 -c "..."`.
- Always pass arguments via `sys.argv` into a single-quoted heredoc (`python3 - "$ARG1" <<'PY'`).

### 2. Signature-First, Strict-Hex Checksum Verification
- When verifying release artifacts, verify the Cosign signature of `checksums.txt` **before** trusting its hashes (`_verify_checksums_signature` before `_verify_archive_sha256`).
- Save every downloaded candidate archive under its own basename so manifest lookup matches the exact downloaded file.
- Validate all extracted SHA-256 digests against `^[0-9a-fA-F]{64}$` and reject missing manifests fail-closed.
- Use `curl -sSLf` (`--fail`) on all artifact downloads so HTTP 4xx/5xx error responses are never written as archives.

### 3. Isolated Temp Directories & Clean Sidecar Teardown
- Always allocate scratch directories with `mktemp -d` and clean them up via `trap 'rm -rf ...' EXIT`.
- Never overwrite the standard POSIX `TMPDIR` environment variable; use a script-scoped variable (e.g. `WORK_DIR`).
- Never use `exec` after registering an `EXIT` trap intended to terminate a background sidecar process.

### 4. Quoting, NUL-Delimited Iteration, and Option Terminators
- Iterate `find` results with `-print0` and `while IFS= read -r -d ''` in Bash, or POSIX positional parameters (`set --` / `"$@"`) in `/bin/sh`.
- Pass `--` before variable patterns/paths in `grep` and `rg` invocations.
- Enforce directory-boundary trailing slashes (`"$ROOT"/*`) when matching workspace process prefixes to prevent sibling-directory false matches.

### 5. Cross-Platform Reproducibility & Exact Metric Deduplication
- Support both BSD `date -u -r "$SOURCE_DATE_EPOCH"` and GNU `date -u -d "@$SOURCE_DATE_EPOCH"`, and both `sha256sum` and `shasum -a 256`.
- Deduplicate Go coverprofile blocks by `file:start.col,end.col` (`loc.rsplit(":", 1)[0]`) before aggregating statement counts.

## Consequences

- **Positive:** Eliminates shell/Python code-injection vectors, fixes fallback community archive installer checksum verification, guarantees reproducible Linux CI builds, and prevents broken doc/CI gates on workspaces with spaces or sidecar processes.
- **Trade-off:** Scripts fail closed earlier on malformed inputs (invalid semver tags, non-numeric UID/RAM overrides, missing checksum manifests), requiring callers to supply valid arguments.
