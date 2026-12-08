# ADR: `POL-CODE-006` Zero-Violation Filesystem Abstraction (`fileutil`) and AST Eval Predicate Precision

## Status

Accepted

## Context

The ZQK Knowledge Kernel enforces `POL-CODE-006` across all non-test production Go packages (`pkg/` and `cmd/zqk/`) so that filesystem reads, writes, directory creation, stat probes, and atomic file operations route exclusively through `pkg/utils/fileutil`. Routing I/O through a single audited boundary guarantees:

1. Consistent path-containment and symlink-safety checks across macOS, Linux, and Windows.
2. Atomic write-rename durability (`fileutil.WriteFileAtomic`) and uniform permission constants (`paths.FilePerm600`, `paths.DirPerm755`).
3. Zero unguarded `os.OpenFile`, `os.ReadFile`, `os.WriteFile`, `os.Stat`, `os.Remove`, or `os.MkdirAll` scatter across domain packages.

During repository-wide `zqk eval run --template .zqk/eval/templates/go-ast-hygiene.yaml` sweeps, two classes of defects surfaced:

- **Residual direct `os.*` I/O calls** in non-foundational `pkg/` and `cmd/zqk/` packages (for example, `os.OpenFile(os.DevNull, ...)`, `os.Stat(...)`, `os.Remove(...)`, and `os.Chmod(...)`).
- **AST evaluator false positives** where `POL-CODE-006` flagged non-I/O standard library predicates and process/environment helpers (`os.Exit`, `os.Executable`, `os.IsNotExist`, `os.Getenv`, `os.LookupEnv`, `os.UserHomeDir`) as filesystem I/O violations.

## Decision

1. **Mandatory `fileutil` Routing for All Non-Test Filesystem I/O:**
   Every non-test Go file outside foundational low-level wrappers (`pkg/utils/fileutil` itself) MUST use `pkg/utils/fileutil` for filesystem I/O operations (`ReadFile`, `WriteFile`, `WriteFileAtomic`, `OpenFile`, `OpenAppend`, `Stat`, `Lstat`, `MkdirAll`, `EnsureDir`, `Remove`, `RemoveAll`, `Rename`, `Chmod`, `UserCacheDir`).
2. **AST Evaluator Predicate Precision (`pkg/eval`):**
   `POL-CODE-006` in `pkg/eval` evaluates only genuine filesystem I/O calls and excludes non-I/O `os.*` predicates, process lifecycle controls, and environment/path queries (`os.Exit`, `os.Executable`, `os.IsNotExist`, `os.Getenv`, `os.LookupEnv`, `os.Environ`, `os.Getpid`, `os.Getuid`).
3. **Continuous Verification Gate:**
   Both `zqk-vet -suite hygiene` and `zqk eval run --template .zqk/eval/templates/go-ast-hygiene.yaml` MUST score `5.0 / 5.0` with `0` blocker violations on all audited `pkg/` and `cmd/zqk/` targets.

```mermaid
flowchart LR
    ProdCode["Production Go Code (pkg/, cmd/zqk/)"] -->|"Filesystem I/O"| FileUtil["pkg/utils/fileutil"]
    ProdCode -->|"Process / Env / Predicates"| StdOS["os.Exit / os.Executable / os.Getenv"]
    FileUtil -->|"Audited & Atomic OS Calls"| KernelFS["Host Filesystem"]
    EvalEngine["zqk eval (POL-CODE-006)"] -.->|"Blocks raw os.* I/O"| ProdCode
    EvalEngine -.->|"Allows non-I/O predicates"| StdOS
```

## Consequences

- **Positive:** 100% `POL-CODE-006` compliance across `pkg/` and `cmd/zqk/` with zero false-positive noise in `go-ast-hygiene` evaluations.
- **Positive:** Contributors and autonomous agents receive actionable, high-signal remediation diagnostics instead of spurious alerts on `os.Exit` or `os.Executable`.
- **Trade-off:** Adding new filesystem primitives requires exposing a thin audited helper in `pkg/utils/fileutil` rather than calling `os.*` directly.
