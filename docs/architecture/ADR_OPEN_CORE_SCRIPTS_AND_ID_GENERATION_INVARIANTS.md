# ADR: Open-Core Release Script Hardening & ID Generation Safety Invariants

**Status**: Accepted  
**Date**: 2026-12-06  
**Related PRs**: `#2594` (`pkg/storage/id_generation`), `#2595` (`pkg/mcp/mcp_helpers`), `#2597` (`build-bootstrap-archive.sh`, `generate_code_readme_index.py`), `#2600` (`g13-cross-platform-hammer.sh`, `check-doc-links.sh`)

---

## Context

Security and reliability audits across core ID generation (`pkg/storage/id_generation`), MCP tool-name sanitization (`pkg/mcp/mcp_helpers`), and open-core build/release/validation scripts (`scripts/build-bootstrap-archive.sh`, `scripts/open-core/*.sh`, `scripts/open-core/*.py`) identified recurring boundary classes that must hold as permanent engineering invariants:

1. **Path Traversal & Symlink Escapes**: Unsanitized prefixes passed to `AllocateSequenceRange` could escape the sequence directory via `..` or path separators; module rewrite scripts (`rewrite-community-module-path.sh`) and README index generators (`generate_code_readme_index.py`) traversed symlinks and AppleDouble (`._*`) sidecars without filtering.
2. **Predictable Temporary Directories (CWE-377)**: Shell scripts constructing `${TMPDIR:-/tmp}/...$$` or static `/tmp/zqk-docs-*` paths with `mkdir -p` are susceptible to local symlink/TOCTOU races and stale-artifact pollution.
3. **Code/Command Injection Across Script Boundaries**: Unvalidated semver tags, SHA-256 digests, and `owner/repo` slugs interpolated into Ruby (`Formula/zqk.rb`), GitHub API URLs (`repos/${REPO}/...`), or inline `python3 -c "..."` strings create injection surfaces. Unquoted shell expansions (`for file in $MD_FILES`, `words=($doc_cmd)`) expose scripts to word-splitting and glob expansion.
4. **Truncation, Encoding, and Determinism Defects**: Integer division `s.length/2` in `UUIDStrategy` produced zero random bytes for length 1 and truncated odd lengths; byte-slicing in `SanitizeToolName` could split multibyte UTF-8 runes and failed to enforce the 53-rune MCP limit when the first segment exceeded 53 runes; `dirScanCache` fast-path lookups used `g.kindDir` instead of `cacheKey`; retry loops leaked `time.After` timers.

---

## Decision

We codify the following fail-closed invariants across Go storage/MCP primitives and open-core automation scripts:

### 1. ID Generation & MCP Sanitization (`pkg/storage/id_generation`, `pkg/mcp/mcp_helpers`)
- **Sequence File Containment**: `AllocateSequenceRange` must reject blank directories, reject prefixes containing `..`, `/`, `\`, or NUL bytes, and resolve the sequence file through `safepath.JoinUnderRoot`.
- **Exact Odd/Zero-Length UUID Entropy**: `UUIDStrategy.GenerateNextID` must default non-positive lengths to 8, allocate `(length + 1) / 2` random bytes, hex-encode, and slice to `[:length]`.
- **Cache Key & Timer Hygiene**: `BatchIDGenerator.scanDirectory` must use the same `kindDir:prefix` key for both fast-path reads and writes, and replace loop-scoped `time.After` calls with explicitly stopped `time.NewTimer` instances.
- **Deterministic & Nil-Safe Surfaces**: `ListStrategies` must sort keys via `slices.Sort`; `NewIDQueue` must fall back to a system context when `ctx == nil`; `IDQueue.Pop` must zero the popped slice slot before reslicing; `SanitizeToolName` must precompile package-level regexes and enforce the 53-rune MCP limit on UTF-8 rune boundaries regardless of segment lengths.

### 2. Open-Core Build, Validation, and Release Scripts (`scripts/`)
- **Exclusive `mktemp -d` Staging**: All temporary staging/log/build directories must be created with `mktemp -d` and cleaned up via `EXIT` traps. Static `/tmp/...` or `$$`-suffixed paths with `mkdir -p` are prohibited.
- **Fail-Closed Input Validation**:
  - Release tags/versions must match strict semver (`^v?[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$`).
  - GitHub repository slugs must match `^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$` and reject `..`.
  - Checksum extractors must require exactly one match per platform target and validate digests against `^[0-9a-fA-F]{64}$`.
  - `SOURCE_DATE_EPOCH` must be validated as a non-negative integer.
- **Zero Shell-to-Python Interpolation**: Inline Python helpers must use single-quoted heredocs (`python3 - "$arg" <<'PY'`) and read arguments from `sys.argv` rather than interpolating shell variables into `-c "..."`.
- **Safe Iteration, Symlink Hygiene, and Atomic Writes**:
  - File loops in Bash must use `find ... -print0` with `while IFS= read -r -d '' file`.
  - Doc link validators must match `http://*` and `https://*` explicitly (never `http*`) and fail closed on `javascript:` and `data:` URIs.
  - Python/shell tree walkers must skip symlinks and `._*` AppleDouble files, sort entries deterministically, and write output files atomically (`mktemp`/`tempfile.mkstemp` + `chmod 0644` + `mv`/`os.replace`).

---

## Consequences

- **Positive**: Eliminates path traversal, CWE-377 temp races, Ruby/Python/API injection vectors, UTF-8 rune corruption, and nondeterministic README/manifest generation across all open-core release and validation surfaces.
- **Verification**: Enforced via Go `-race` unit tests (`pkg/storage/id_generation`, `pkg/mcp/mcp_helpers`), Python `unittest` (`scripts/open-core/test_generate_code_readme_index.py`), and shell syntax + negative boundary tests across release scripts.
