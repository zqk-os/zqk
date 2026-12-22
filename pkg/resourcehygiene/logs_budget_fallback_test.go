package resourcehygiene

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func buildActiveLogLines(prefix string, lineCount, payloadLen int) []byte {
	var buf bytes.Buffer
	pad := strings.Repeat("x", payloadLen)
	for i := 1; i <= lineCount; i++ {
		fmt.Fprintf(&buf, "[info] %s seq=%05d payload=%s\n", prefix, i, pad)
	}
	return buf.Bytes()
}

func buildActiveJSONLLines(prefix string, lineCount, payloadLen int) []byte {
	var buf bytes.Buffer
	pad := strings.Repeat("j", payloadLen)
	for i := 1; i <= lineCount; i++ {
		fmt.Fprintf(&buf, `{"stream":%q,"seq":%d,"payload":%q}`+"\n", prefix, i, pad)
	}
	return buf.Bytes()
}

func TestSweepFileBudgets_LogsTotalBudgetTailTruncation(t *testing.T) {
	t.Parallel()

	t.Run("static_floor_invariants", testLogsFallbackStaticFloorInvariants)
	t.Run("operational_multi_file_over_16mib_and_dry_run_parity", testLogsFallbackOperational16MiB)
	t.Run("operational_pass2_residual_and_protected_headroom", testLogsFallbackPass2AndProtectedHeadroom)
	t.Run("negative_symlinks_protected_and_fail_closed_boundaries", testLogsFallbackNegativeBoundaries)
	t.Run("negative_helper_and_io_error_propagation", testLogsFallbackHelperFailClosed)
}

func testLogsFallbackStaticFloorInvariants(t *testing.T) {
	t.Parallel()

	if got := logsFallbackTargetBytes(0); got != 0 {
		t.Fatalf("logsFallbackTargetBytes(0) = %d, want 0", got)
	}
	if got := logsFallbackTargetBytes(-100); got != 0 {
		t.Fatalf("logsFallbackTargetBytes(-100) = %d, want 0", got)
	}
	if got := logsFallbackTargetBytes(1); got != 1 {
		t.Fatalf("logsFallbackTargetBytes(1) = %d, want 1", got)
	}
	if got := logsFallbackTargetBytes(defaultDirBudget16MB); got != 12*1024*1024 {
		t.Fatalf("logsFallbackTargetBytes(16MiB) = %d, want 12MiB", got)
	}

	for _, eligible := range []string{"app.log", "events.jsonl", "run.TXT", "job.stdout", "job.stderr", "job.stdio", "job.out", "job.err"} {
		if !isTailTruncatableLogFile(eligible) {
			t.Errorf("isTailTruncatableLogFile(%q) = false, want true", eligible)
		}
	}
	for _, ineligible := range []string{"issues.json", "reports_index.json", "blob.bin", "daemon.pid", "worker.lock", "README"} {
		if isTailTruncatableLogFile(ineligible) {
			t.Errorf("isTailTruncatableLogFile(%q) = true, want false", ineligible)
		}
	}
	if !isProtectedStewardFile("/repo/.zqk/logs/ide-hooks/"+paths.AgentChatChannelEventsFile, paths.AgentChatChannelEventsFile) {
		t.Fatalf("expected %s to be protected by isProtectedStewardFile", paths.AgentChatChannelEventsFile)
	}

	cands := []logFallbackCandidate{
		{relSlash: "b/second.log", size: 500},
		{relSlash: "a/first.log", size: 500},
		{relSlash: "z/biggest.log", size: 1000},
		{relSlash: "c/small.log", size: 100},
	}
	sortLogFallbackCandidates(cands)
	wantOrder := []string{"z/biggest.log", "a/first.log", "b/second.log", "c/small.log"}
	for i, want := range wantOrder {
		if cands[i].relSlash != want {
			t.Fatalf("sorted[%d] = %q, want %q", i, cands[i].relSlash, want)
		}
	}

	assertSelectNewlineAlignedTailCases(t)
	assertLogsFallbackASTFloor(t)
}

func assertSelectNewlineAlignedTailCases(t *testing.T) {
	t.Helper()

	sample := []byte("line1\nline2\nline3\n")
	if got := selectNewlineAlignedTail(sample, 0); got != nil {
		t.Fatalf("maxKeep=0: got %q, want nil", string(got))
	}
	if got := selectNewlineAlignedTail(nil, 10); got != nil {
		t.Fatalf("empty data: got %q, want nil", string(got))
	}
	if got := selectNewlineAlignedTail(sample, 100); !bytes.Equal(got, sample) {
		t.Fatalf("fits budget: got %q, want %q", string(got), string(sample))
	}
	if got := selectNewlineAlignedTail(sample, 12); string(got) != "line2\nline3\n" {
		t.Fatalf("exact boundary: got %q, want %q", string(got), "line2\nline3\n")
	}
	if got := selectNewlineAlignedTail(sample, 10); string(got) != "line3\n" {
		t.Fatalf("mid-line advance: got %q, want %q", string(got), "line3\n")
	}
	if got := selectNewlineAlignedTail(sample, 4); got != nil {
		t.Fatalf("single trailing line exceeds budget: got %q, want nil", string(got))
	}
	noTrailingNL := []byte("line1\nline2\nline3")
	if got := selectNewlineAlignedTail(noTrailingNL, 8); string(got) != "line3" {
		t.Fatalf("no trailing newline mid-line: got %q, want %q", string(got), "line3")
	}
	if got := selectNewlineAlignedTail(noTrailingNL, 3); got != nil {
		t.Fatalf("no newline in tail window: got %q, want nil", string(got))
	}
}

func assertLogsFallbackASTFloor(t *testing.T) {
	t.Helper()

	fset := token.NewFileSet()
	fileAST, parseErr := parser.ParseFile(fset, "logs_budget_fallback.go", nil, 0)
	if parseErr != nil {
		t.Fatalf("parse logs_budget_fallback.go: %v", parseErr)
	}
	for _, decl := range fileAST.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		lines := fset.Position(fn.End()).Line - fset.Position(fn.Pos()).Line + 1
		if lines > 100 {
			t.Errorf("function %s has %d lines, exceeds 100-line ceiling", fn.Name.Name, lines)
		}
	}
	ast.Inspect(fileAST, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, lhs := range assign.Lhs {
			if ident, isIdent := lhs.(*ast.Ident); isIdent && ident.Name == "_" {
				t.Errorf("blank-identifier assignment at line %d violates zero-swallowed-error invariant", fset.Position(assign.Pos()).Line)
			}
		}
		return true
	})
}

func testLogsFallbackOperational16MiB(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	now := time.Now().UTC()

	// Create 4 active log files, each ~5.2 MiB (< 10 MiB MaxFileBytes), summing ~20.8 MiB > 16 MiB MaxBytes.
	const lineCount = 5200
	const payloadLen = 960
	jsonlPath := filepath.Join(logsDir, paths.IDEHooksLogsSubdir, "events.jsonl")
	appLogPath := filepath.Join(logsDir, "app.log")
	jobLogPath := filepath.Join(logsDir, paths.SchedulerJobLogsSubdir, "job-a", "run.log")
	txtLogPath := filepath.Join(logsDir, "runtime.txt")

	jsonlOrig := buildActiveJSONLLines("ide-events", lineCount, payloadLen)
	writeTimedFixture(t, jsonlPath, jsonlOrig, now)
	writeTimedFixture(t, appLogPath, buildActiveLogLines("app", lineCount, payloadLen), now)
	writeTimedFixture(t, jobLogPath, buildActiveLogLines("job-a", lineCount, payloadLen), now)
	writeTimedFixture(t, txtLogPath, buildActiveLogLines("runtime", lineCount, payloadLen), now)

	protectedFixtures := map[string][]byte{
		filepath.Join(logsDir, paths.IDEHooksLogsSubdir, paths.AgentChatChannelEventsFile): []byte(`{"seq":1,"msg":"keep-chat"}` + "\n" + `{"seq":2,"msg":"cursor-intact"}` + "\n"),
		filepath.Join(logsDir, "issues.json"):                                              []byte(`{"issues":[{"id":"1"}]}`),
		filepath.Join(logsDir, "daily-summary.json"):                                       []byte(`{"summary":"ok"}`),
		filepath.Join(logsDir, "daemon.pid"):                                               []byte("12345\n"),
		filepath.Join(logsDir, "worker.lock"):                                              []byte(`{"pid":12345}`),
		filepath.Join(logsDir, paths.LogsReportsSubdir, paths.ReportsIndexFile):            []byte(`{"reports":["r1"]}`),
	}
	for p, content := range protectedFixtures {
		writeTimedFixture(t, p, content, now)
	}

	const maxBytes = defaultDirBudget16MB
	policies := []FileBudgetPolicy{{
		Directory:    paths.LogsDir,
		MaxBytes:     maxBytes,
		MaxFileBytes: 10 * 1024 * 1024,
		MaxAge:       48 * time.Hour,
		Policy:       "rotate_and_prune",
	}}

	drySummary, err := SweepFileBudgets(root, policies, true)
	if err != nil {
		t.Fatalf("dry-run SweepFileBudgets: %v", err)
	}
	dryTel := drySummary.Directories[paths.LogsDir]
	if dryTel.BytesBefore <= maxBytes || dryTel.OverBudget || dryTel.BytesAfter > maxBytes || dryTel.BytesReclaimed <= 0 || dryTel.FilesReclaimed != 4 {
		t.Fatalf("unexpected dry-run telemetry: %+v", dryTel)
	}
	afterDryJSONL, err := fileutil.ReadFile(jsonlPath)
	if err != nil || !bytes.Equal(afterDryJSONL, jsonlOrig) {
		t.Fatalf("dry-run must not mutate events.jsonl (err=%v)", err)
	}

	liveSummary, err := SweepFileBudgets(root, policies, false)
	if err != nil {
		t.Fatalf("live SweepFileBudgets: %v", err)
	}
	liveTel := liveSummary.Directories[paths.LogsDir]
	if liveTel.OverBudget || len(liveSummary.OverBudgetDirs) != 0 || liveTel.BytesAfter > maxBytes {
		t.Fatalf("expected logs within 16 MiB budget, got tel=%+v over=%v", liveTel, liveSummary.OverBudgetDirs)
	}
	if liveTel.BytesReclaimed != dryTel.BytesReclaimed || liveTel.FilesReclaimed != dryTel.FilesReclaimed {
		t.Fatalf("dry-run parity mismatch: dry=(files=%d bytes=%d) live=(files=%d bytes=%d)",
			dryTel.FilesReclaimed, dryTel.BytesReclaimed, liveTel.FilesReclaimed, liveTel.BytesReclaimed)
	}

	assertTrimmedLogsIntegrity(t, jsonlPath, len(jsonlOrig), lineCount, map[string]string{
		appLogPath: "app",
		jobLogPath: "job-a",
		txtLogPath: "runtime",
	}, protectedFixtures)

	secondSummary, err := SweepFileBudgets(root, policies, false)
	if err != nil {
		t.Fatalf("second SweepFileBudgets: %v", err)
	}
	if secondTel := secondSummary.Directories[paths.LogsDir]; secondTel.FilesReclaimed != 0 || secondTel.BytesReclaimed != 0 || secondTel.OverBudget {
		t.Fatalf("expected idempotent second sweep, got %+v", secondTel)
	}
}

func assertTrimmedLogsIntegrity(
	t *testing.T,
	jsonlPath string,
	jsonlOrigLen int,
	lineCount int,
	textLogs map[string]string,
	protectedFixtures map[string][]byte,
) {
	t.Helper()

	trimmedJSONL, err := fileutil.ReadFile(jsonlPath)
	if err != nil {
		t.Fatalf("read trimmed jsonl: %v", err)
	}
	if len(trimmedJSONL) == 0 || len(trimmedJSONL) >= jsonlOrigLen {
		t.Fatalf("expected trimmed jsonl size in (0, %d), got %d", jsonlOrigLen, len(trimmedJSONL))
	}
	seqs := parseJSONLSeqs(t, trimmedJSONL)
	if len(seqs) == 0 || seqs[len(seqs)-1] != lineCount {
		t.Fatalf("expected newest JSONL seq=%d, got %v", lineCount, seqs)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] != seqs[i-1]+1 {
			t.Fatalf("expected contiguous JSONL sequence at idx %d: prev=%d curr=%d", i, seqs[i-1], seqs[i])
		}
	}

	for path, prefix := range textLogs {
		data, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			t.Fatalf("read trimmed %s: %v", path, readErr)
		}
		lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
		if len(lines) == 0 {
			t.Fatalf("expected retained lines in %s", path)
		}
		wantPrefix := fmt.Sprintf("[info] %s seq=", prefix)
		if !strings.HasPrefix(string(lines[0]), wantPrefix) {
			t.Fatalf("%s first retained line is not newline-aligned: %q", path, string(lines[0]))
		}
		wantLast := fmt.Sprintf("[info] %s seq=%05d ", prefix, lineCount)
		if !strings.HasPrefix(string(lines[len(lines)-1]), wantLast) {
			t.Fatalf("%s last retained line mismatch: got %q, want prefix %q", path, string(lines[len(lines)-1]), wantLast)
		}
	}

	for p, want := range protectedFixtures {
		got, readErr := fileutil.ReadFile(p)
		if readErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("protected file %s must remain untouched (err=%v)", p, readErr)
		}
	}
}

func testLogsFallbackPass2AndProtectedHeadroom(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	now := time.Now().UTC()

	// Protected file consumes > 75% of MaxBytes, shifting effectiveTarget to MaxBytes.
	protectedChat := filepath.Join(logsDir, paths.IDEHooksLogsSubdir, paths.AgentChatChannelEventsFile)
	chatPayload := []byte(strings.Repeat(`{"seq":1,"text":"protected-chat-line-0123456789"}`+"\n", 64))
	writeTimedFixture(t, protectedChat, chatPayload, now)

	writeTimedFixture(t, filepath.Join(logsDir, "alpha.jsonl"), buildActiveJSONLLines("alpha", 15, 60), now)
	writeTimedFixture(t, filepath.Join(logsDir, "beta.jsonl"), buildActiveJSONLLines("beta", 15, 60), now)
	writeTimedFixture(t, filepath.Join(logsDir, "oversized.log"), buildActiveLogLines("over", 35, 60), now)

	maxBytes := int64(len(chatPayload)) + 900
	policies := []FileBudgetPolicy{{
		Directory:    paths.LogsDir,
		MaxBytes:     maxBytes,
		MaxFileBytes: 2048,
		MaxAge:       48 * time.Hour,
		Policy:       "rotate_and_prune",
	}}

	drySummary, err := SweepFileBudgets(root, policies, true)
	if err != nil {
		t.Fatalf("dry-run SweepFileBudgets: %v", err)
	}
	if drySummary.Directories[paths.LogsDir].OverBudget {
		t.Fatalf("expected dry-run within budget %d, got %+v", maxBytes, drySummary.Directories[paths.LogsDir])
	}

	liveSummary, err := SweepFileBudgets(root, policies, false)
	if err != nil {
		t.Fatalf("live SweepFileBudgets: %v", err)
	}
	if liveTel := liveSummary.Directories[paths.LogsDir]; liveTel.OverBudget || liveTel.BytesAfter > maxBytes {
		t.Fatalf("expected live logs <= %d bytes, got %+v", maxBytes, liveTel)
	}
	gotChat, err := fileutil.ReadFile(protectedChat)
	if err != nil || !bytes.Equal(gotChat, chatPayload) {
		t.Fatalf("agent_chat_channel.jsonl must never be modified (err=%v)", err)
	}

	// Pass 2 residual hard-ceiling convergence when long lines prevent Pass 1 fairShare convergence.
	root2 := t.TempDir()
	logsDir2 := filepath.Join(root2, paths.ProjectDataDir, paths.LogsDir)
	for _, name := range []string{"long_a.jsonl", "long_b.jsonl", "long_c.jsonl"} {
		writeTimedFixture(t, filepath.Join(logsDir2, name), buildActiveJSONLLines(name, 4, 220), now)
	}

	tightMax := int64(700)
	tightSummary, err := SweepFileBudgets(root2, []FileBudgetPolicy{{
		Directory:    paths.LogsDir,
		MaxBytes:     tightMax,
		MaxFileBytes: 4096,
		MaxAge:       48 * time.Hour,
		Policy:       "rotate_and_prune",
	}}, false)
	if err != nil {
		t.Fatalf("tight SweepFileBudgets: %v", err)
	}
	if tightSummary.Directories[paths.LogsDir].BytesAfter > tightMax {
		t.Fatalf("expected Pass 2 residual trim <= %d, got %+v", tightMax, tightSummary.Directories[paths.LogsDir])
	}
	for _, name := range []string{"long_a.jsonl", "long_b.jsonl", "long_c.jsonl"} {
		data, readErr := fileutil.ReadFile(filepath.Join(logsDir2, name))
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
			if len(line) > 0 && !json.Valid(line) {
				t.Fatalf("%s contains invalid JSON line after Pass 2 trim: %q", name, string(line))
			}
		}
	}
}

func testLogsFallbackNegativeBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	now := time.Now().UTC()

	outsideTarget := filepath.Join(root, "outside_secret.log")
	outsideContent := buildActiveLogLines("secret", 80, 128)
	writeTimedFixture(t, outsideTarget, outsideContent, now)

	symlinkLog := filepath.Join(logsDir, "evil_escape.log")
	if err := os.Symlink(outsideTarget, symlinkLog); err != nil {
		t.Fatalf("symlink evil_escape.log: %v", err)
	}
	danglingLink := filepath.Join(logsDir, "dangling.log")
	if err := os.Symlink(filepath.Join(root, "does_not_exist.log"), danglingLink); err != nil {
		t.Fatalf("symlink dangling.log: %v", err)
	}

	outsideDir := filepath.Join(root, "outside_dir")
	outsideNested := filepath.Join(outsideDir, "nested.log")
	writeTimedFixture(t, outsideNested, outsideContent, now)
	if err := os.Symlink(outsideDir, filepath.Join(logsDir, "linked_dir")); err != nil {
		t.Fatalf("symlink linked_dir: %v", err)
	}

	writeTimedFixture(t, filepath.Join(logsDir, "empty.log"), nil, now)
	nonLogBin := filepath.Join(logsDir, "artifact.bin")
	binPayload := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 512)
	writeTimedFixture(t, nonLogBin, binPayload, now)
	protectedIssues := filepath.Join(logsDir, "issues.json")
	issuesPayload := []byte(`{"issues":["must-not-truncate"]}`)
	writeTimedFixture(t, protectedIssues, issuesPayload, now)

	summary, err := SweepFileBudgets(root, []FileBudgetPolicy{{
		Directory:    paths.LogsDir,
		MaxBytes:     256,
		MaxFileBytes: 128,
		MaxAge:       48 * time.Hour,
		Policy:       "rotate_and_prune",
	}}, false)
	if err != nil {
		t.Fatalf("SweepFileBudgets negative fixture: %v", err)
	}
	if tel := summary.Directories[paths.LogsDir]; tel.FilesReclaimed != 0 || tel.BytesReclaimed != 0 {
		t.Fatalf("expected 0 reclaimed for symlinks/empty/non-log/protected fixtures, got %+v", tel)
	}

	for path, want := range map[string][]byte{
		outsideTarget:   outsideContent,
		outsideNested:   outsideContent,
		nonLogBin:       binPayload,
		protectedIssues: issuesPayload,
	} {
		got, readErr := fileutil.ReadFile(path)
		if readErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("protected/external path %s was unexpectedly mutated (err=%v)", path, readErr)
		}
	}
	if _, err := fileutil.Lstat(symlinkLog); err != nil {
		t.Fatalf("symlinkLog must remain intact: %v", err)
	}
	if _, err := fileutil.Lstat(danglingLink); err != nil {
		t.Fatalf("danglingLink must remain intact: %v", err)
	}
}

func testLogsFallbackHelperFailClosed(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	outsideDir := filepath.Join(root, "outside_dir")
	now := time.Now().UTC()
	writeTimedFixture(t, filepath.Join(outsideDir, "secret.log"), buildActiveLogLines("s", 10, 64), now)
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir logs: %v", err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "secret.log"), filepath.Join(logsDir, "link.log")); err != nil {
		t.Fatalf("symlink link.log: %v", err)
	}

	if f, b, fbErr := enforceLogsTotalBudgetFallback("", 1024, false, nil, nil); fbErr != nil || f != 0 || b != 0 {
		t.Fatalf("blank logsDir: got (%d, %d, %v), want (0, 0, nil)", f, b, fbErr)
	}
	if f, b, fbErr := enforceLogsTotalBudgetFallback(logsDir, 0, false, nil, nil); fbErr != nil || f != 0 || b != 0 {
		t.Fatalf("zero maxBytes: got (%d, %d, %v), want (0, 0, nil)", f, b, fbErr)
	}
	symLogsDir := filepath.Join(root, "sym_logs_root")
	if err := os.Symlink(outsideDir, symLogsDir); err != nil {
		t.Fatalf("symlink sym_logs_root: %v", err)
	}
	if f, b, fbErr := enforceLogsTotalBudgetFallback(symLogsDir, 64, false, nil, nil); fbErr != nil || f != 0 || b != 0 {
		t.Fatalf("symlinked logsDir must fail closed: got (%d, %d, %v)", f, b, fbErr)
	}

	if _, mutated, trErr := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "../outside_dir/secret.log", size: 100}, 10, false); trErr != nil || mutated {
		t.Fatalf("traversal relSlash must fail closed: mutated=%v err=%v", mutated, trErr)
	}
	if _, mutated, trErr := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "link.log", size: 100}, 10, false); trErr != nil || mutated {
		t.Fatalf("symlink candidate must fail closed: mutated=%v err=%v", mutated, trErr)
	}
	if sz, mutated, trErr := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "missing.log", size: 100}, 10, false); trErr != nil || mutated || sz != 0 {
		t.Fatalf("missing candidate: got (%d, %v, %v), want (0, false, nil)", sz, mutated, trErr)
	}

	writeTimedFixture(t, filepath.Join(logsDir, "small.log"), []byte("ok\n"), now)
	if sz, mutated, trErr := tailTruncateLogFile(logsDir, logFallbackCandidate{relSlash: "small.log", size: 3}, 100, false); trErr != nil || mutated || sz != 3 {
		t.Fatalf("targetBytes >= file size: got (%d, %v, %v), want (3, false, nil)", sz, mutated, trErr)
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		assertLogsFallbackUnixIOErrors(t, now)
	}
}

func assertLogsFallbackUnixIOErrors(t *testing.T, now time.Time) {
	t.Helper()

	// 1. Unreadable log file propagates read error fail-closed.
	errRoot := t.TempDir()
	lockedLog := filepath.Join(errRoot, paths.ProjectDataDir, paths.LogsDir, "unreadable.log")
	writeTimedFixture(t, lockedLog, buildActiveLogLines("locked", 50, 64), now)
	if err := os.Chmod(lockedLog, 0o000); err != nil {
		t.Fatalf("chmod unreadable.log: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(lockedLog, paths.FilePerm600); err != nil {
			t.Errorf("restore chmod unreadable.log: %v", err)
		}
	})

	pol := []FileBudgetPolicy{{
		Directory:    paths.LogsDir,
		MaxBytes:     256,
		MaxFileBytes: 10 * 1024 * 1024,
		MaxAge:       48 * time.Hour,
		Policy:       "rotate_and_prune",
	}}
	if _, sweepErr := SweepFileBudgets(errRoot, pol, false); sweepErr == nil {
		t.Fatal("expected SweepFileBudgets to propagate fail-closed read error on unreadable log file")
	}

	// 2. Read-only directory propagates atomic-write error fail-closed.
	roRoot := t.TempDir()
	roLogsDir := filepath.Join(roRoot, paths.ProjectDataDir, paths.LogsDir)
	writeTimedFixture(t, filepath.Join(roLogsDir, "readonly_dir.log"), buildActiveLogLines("ro", 50, 64), now)
	if err := os.Chmod(roLogsDir, 0o555); err != nil {
		t.Fatalf("chmod roLogsDir: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(roLogsDir, paths.DirPerm755); err != nil {
			t.Errorf("restore chmod roLogsDir: %v", err)
		}
	})
	if _, sweepErr := SweepFileBudgets(roRoot, pol, false); sweepErr == nil {
		t.Fatal("expected SweepFileBudgets to propagate fail-closed write error in read-only logs dir")
	}

	// 3. Unreadable nested directory propagates WalkDir error fail-closed.
	walkRoot := t.TempDir()
	walkLogsDir := filepath.Join(walkRoot, paths.ProjectDataDir, paths.LogsDir)
	lockedSub := filepath.Join(walkLogsDir, "locked_sub")
	writeTimedFixture(t, filepath.Join(lockedSub, "hidden.log"), buildActiveLogLines("sub", 20, 64), now)
	if err := os.Chmod(lockedSub, 0o000); err != nil {
		t.Fatalf("chmod lockedSub: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(lockedSub, paths.DirPerm755); err != nil {
			t.Errorf("restore chmod lockedSub: %v", err)
		}
	})
	if _, _, walkErr := collectLogsFallbackCandidates(walkLogsDir, nil, nil); walkErr == nil {
		t.Fatal("expected collectLogsFallbackCandidates to propagate WalkDir error on unreadable subdirectory")
	}
}
