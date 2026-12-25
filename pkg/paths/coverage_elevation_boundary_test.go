package paths

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRuntimeAndAgentLayoutHelpers(t *testing.T) {
	root := filepath.Join(t.TempDir(), "proj")

	if got := WakeLeasesDir(root); got != filepath.Join(root, ProjectDataDir, AgentRuntimeDir, WakeLeasesSubdir) {
		t.Fatalf("WakeLeasesDir = %q", got)
	}
	if got := WakeLeasePath(root, 4242); got != filepath.Join(WakeLeasesDir(root), "4242.json") {
		t.Fatalf("WakeLeasePath = %q", got)
	}
	if got := ObserverStreamDirPath(root); got != filepath.Join(root, ProjectDataDir, StreamsDir, ObserverStreamsSubdir) {
		t.Fatalf("ObserverStreamDirPath = %q", got)
	}
	if got := ObserverStreamEventsPath(root); got != filepath.Join(ObserverStreamDirPath(root), ObserverStreamEventsFile) {
		t.Fatalf("ObserverStreamEventsPath = %q", got)
	}
	if got := ModelPricingConfigPath(root); got != filepath.Join(root, ProjectDataDir, ConfigDir, ModelPricingConfigFile) {
		t.Fatalf("ModelPricingConfigPath = %q", got)
	}
	if got := ModelPricingConfigRel(); got != filepath.ToSlash(filepath.Join(ProjectDataDir, ConfigDir, ModelPricingConfigFile)) {
		t.Fatalf("ModelPricingConfigRel = %q", got)
	}
	if got := ProjectIDPath(""); got != "" {
		t.Fatalf("ProjectIDPath(\"\") = %q, want empty", got)
	}
	if got := ProjectIDPath(root); got != filepath.Join(root, ProjectDataDir, ProjectIDFile) {
		t.Fatalf("ProjectIDPath = %q", got)
	}
	if got := AuthRebindAuditLogPath(""); got != "" {
		t.Fatalf("AuthRebindAuditLogPath(\"\") = %q, want empty", got)
	}
	if got := AuthRebindAuditLogPath(root); got != filepath.Join(root, ProjectDataDir, LogsDir, AuthRebindAuditFile) {
		t.Fatalf("AuthRebindAuditLogPath = %q", got)
	}
	if got := WorktreeLocalConfigRelYml(); !strings.HasSuffix(got, ".yml") {
		t.Fatalf("WorktreeLocalConfigRelYml = %q, want .yml suffix", got)
	}
}

func TestCwdDiscoveryResetAndCLICommandHelpers(t *testing.T) {
	RegisterCwdDiscoveryReset(nil)
	resetCalls := 0
	RegisterCwdDiscoveryReset(func() { resetCalls++ })
	ResetCwdDiscovery()
	if resetCalls == 0 {
		t.Fatal("expected registered cwd discovery reset callback to run")
	}

	if got := FirstExistingFromCwd(""); got != "" {
		t.Fatalf("FirstExistingFromCwd(\"\") = %q, want empty", got)
	}
	if got := FirstExistingFromCwd("definitely-missing-zqk-probe-file-999999.yaml"); got != "" {
		t.Fatalf("FirstExistingFromCwd(missing) = %q, want empty", got)
	}

	origName := CLICommandName
	t.Cleanup(func() { CLICommandName = origName })
	CLICommandName = "custom-cli"
	if got := CLIName(); got == "" {
		t.Fatal("CLIName() should never be empty")
	}

	if got := cliInvocationOne(""); got != "" {
		t.Fatalf("cliInvocationOne(\"\") = %q", got)
	}
	if got := cliInvocationOne("git status"); got != "git status" {
		t.Fatalf("cliInvocationOne(git status) = %q", got)
	}
	if got := CLIInvocation("zqk system check && git status"); !strings.Contains(got, "system check && git status") {
		t.Fatalf("CLIInvocation compound = %q", got)
	}
	if got := rewriteCLIToken("zqk unknown_subcmd", "", "zqk"); got != "zqk unknown_subcmd" {
		t.Fatalf("rewriteCLIToken empty from = %q", got)
	}
	if got := rewriteCLIToken("zqk not_a_verb", "zqk", "alt"); got != "zqk not_a_verb" {
		t.Fatalf("rewriteCLIToken non-verb = %q", got)
	}
}

func TestDomainTreeStampAndFastHitShadowing(t *testing.T) {
	if got := DomainTreeStamp(""); got != 0 {
		t.Fatalf("DomainTreeStamp(\"\") = %v, want 0", got)
	}
	base := t.TempDir()
	missing := filepath.Join(base, "missing")
	if got := DomainTreeStamp(missing); got != 0 {
		t.Fatalf("DomainTreeStamp(missing) = %v, want 0", got)
	}

	specsDir := filepath.Join(base, "specs")
	wfDir := filepath.Join(specsDir, "workflow")
	dnaDir := filepath.Join(specsDir, "dna")
	if err := fileutil.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if DomainTreeStamp(specsDir) == 0 {
		t.Fatal("DomainTreeStamp(specsDir) should be non-zero")
	}

	wfFile := filepath.Join(wfDir, "sample.yaml")
	if err := fileutil.WriteFile(wfFile, []byte("kind: sample\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := FindDomainFile(specsDir, "sample.yaml"); got != wfFile {
		t.Fatalf("FindDomainFile initial = %q, want %q", got, wfFile)
	}
	// Repeat to hit fast-path domainFileLastHitPaths.
	if got := FindDomainFile(specsDir, "sample.yaml"); got != wfFile {
		t.Fatalf("FindDomainFile fast hit = %q, want %q", got, wfFile)
	}

	// Create higher-priority domain bucket file ("dna" precedes "workflow").
	if err := fileutil.MkdirAll(dnaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dnaFile := filepath.Join(dnaDir, "sample.yaml")
	if err := fileutil.WriteFile(dnaFile, []byte("kind: sample\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chtimes(specsDir, time.Now().Add(time.Second), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := FindDomainFile(specsDir, "sample.yaml"); got != dnaFile {
		t.Fatalf("FindDomainFile shadowed by dna = %q, want %q", got, dnaFile)
	}

	// Flat file takes highest precedence.
	flatFile := filepath.Join(specsDir, "sample.yaml")
	if err := fileutil.WriteFile(flatFile, []byte("kind: sample\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := FindDomainFile(specsDir, "sample.yaml"); got != flatFile {
		t.Fatalf("FindDomainFile flat override = %q, want %q", got, flatFile)
	}
	if got := FindDomainFile("", "sample.yaml"); got != "" {
		t.Fatalf("FindDomainFile empty dir = %q", got)
	}
}

func TestProjectRootNesting_ValidateFindAndPurge(t *testing.T) {
	if err := ValidateProjectRootNesting("   "); err == nil {
		t.Fatal("expected error for blank candidateRoot")
	}

	workspace := filepath.Join(t.TempDir(), "ws")
	child := filepath.Join(workspace, "sub", "child")
	ignoredVendor := filepath.Join(workspace, "node_modules", "pkg", ProjectDataDir)
	for _, dir := range []string{
		filepath.Join(workspace, ProjectDataDir),
		filepath.Join(child, ProjectDataDir),
		ignoredVendor,
	} {
		if err := fileutil.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := ValidateProjectRootNesting(child); !errors.Is(err, ErrNestedProjectRoot) {
		t.Fatalf("expected ErrNestedProjectRoot for ancestor violation, got %v", err)
	}
	if err := ValidateProjectRootNesting(workspace); !errors.Is(err, ErrNestedProjectRoot) {
		t.Fatalf("expected ErrNestedProjectRoot for descendant violation, got %v", err)
	}

	purged, err := PurgeNestedProjectRoots(workspace)
	if err != nil {
		t.Fatalf("PurgeNestedProjectRoots: %v", err)
	}
	if len(purged) != 1 || purged[0] != filepath.Join(child, ProjectDataDir) {
		t.Fatalf("PurgeNestedProjectRoots = %v", purged)
	}
	if _, err := fileutil.Stat(filepath.Join(workspace, ProjectDataDir)); err != nil {
		t.Fatalf("parent .zqk should remain intact: %v", err)
	}
	if _, err := fileutil.Stat(ignoredVendor); err != nil {
		t.Fatalf("ignored node_modules/.zqk should remain untouched: %v", err)
	}
	if err := ValidateProjectRootNesting(workspace); err != nil {
		t.Fatalf("ValidateProjectRootNesting after purge: %v", err)
	}
}

func TestProjectPathModuleRootAndResolverBoundaries(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo")
	if err := fileutil.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := ProjectPath(""); !errors.Is(err, ErrPathEscapesProject) {
		t.Fatalf("ProjectPath(\"\") err = %v", err)
	}
	if _, err := ProjectPath(root, "..", "outside"); !errors.Is(err, ErrPathEscapesProject) {
		t.Fatalf("ProjectPath escape err = %v", err)
	}
	if !UnderProjectRoot(root, root) {
		t.Fatal("UnderProjectRoot(root, root) should be true")
	}

	if _, err := ModuleRootFromPath(filepath.Join(root, "missing")); err == nil {
		t.Fatal("ModuleRootFromPath(missing) expected error")
	}
	for _, tc := range []struct {
		name    string
		content string
		want    string
		wantErr bool
	}{
		{name: "quoted_comment", content: "// header\nmodule \"example.com/mod\" // comment\n", want: "example.com/mod"},
		{name: "empty_module", content: "module \"\"\n", wantErr: true},
		{name: "missing_directive", content: "go 1.24\n", wantErr: true},
	} {
		got, err := parseModuleImportPath([]byte(tc.content))
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Fatalf("%s: got (%q, %v), want (%q, err=%v)", tc.name, got, err, tc.want, tc.wantErr)
		}
	}

	if !IsPathCacheStale("", nil) {
		t.Fatal("IsPathCacheStale(\"\") should be true")
	}
	BuildPathAliasCache(root, map[string]string{"process_internal": ".zqk/process"})
	if got := GetPathAlias("", "process_internal"); got != "" {
		t.Fatalf("GetPathAlias empty root = %q", got)
	}
	if got := GetPathAlias(root, "process_internal"); got != filepath.Clean(".zqk/process") {
		t.Fatalf("GetPathAlias = %q", got)
	}
	resolved, err := ResolvePathStrict(root, "process_internal/spec_index.json")
	if err != nil || resolved != filepath.Join(root, ".zqk", "process", "spec_index.json") {
		t.Fatalf("ResolvePathStrict prefix/suffix = (%q, %v)", resolved, err)
	}
	if _, err := ResolvePathStrict(root, "nonexistent_alias"); !errors.Is(err, ErrPathAliasNotInCache) {
		t.Fatalf("ResolvePathStrict miss = %v", err)
	}
	future := time.Now().Add(time.Minute)
	if err := fileutil.Chtimes(filepath.Join(root, "sub"), future, future); err != nil {
		t.Fatal(err)
	}
	if !IsPathCacheStale(root, []string{"missing_dir", "sub"}) {
		t.Fatal("IsPathCacheStale expected true for future-mtime subdir")
	}
}

func TestUnixSocketBrandAliasesAndWorktreeHelpers(t *testing.T) {
	if err := EnsureUnixSocketDir("   "); err == nil {
		t.Fatal("EnsureUnixSocketDir(\"\") expected error")
	}
	sockBase := filepath.Join(t.TempDir(), "zqk-999", "0123456789abcdef", "daemon.sock")
	if err := EnsureUnixSocketDir(sockBase); err != nil {
		t.Fatalf("EnsureUnixSocketDir(short): %v", err)
	}
	if h := hashSocketProjectRoot(sockBase, ""); len(h) != unixSocketHashHexLen {
		t.Fatalf("hashSocketProjectRoot length = %d", len(h))
	}

	root := filepath.Join(t.TempDir(), "brandroot")
	cfgDir := filepath.Join(root, ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir, ZqkTestConfigFileName), []byte("paths:\n  project_root: ./nested\n  aliases:\n    docs: documentation\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZQK_TEST_ROOT", root)
	if got := SettingsPathForRoot(root); got != filepath.Join(cfgDir, ZqkTestConfigFileName) {
		t.Fatalf("SettingsPathForRoot(testRoot) = %q", got)
	}
	if got := LoadBrandSettingsProjectRoot(root); got != filepath.Join(root, "nested") {
		t.Fatalf("LoadBrandSettingsProjectRoot = %q", got)
	}
	if aliases := LoadBrandPathAliases(root); aliases["docs"] != "documentation" {
		t.Fatalf("LoadBrandPathAliases = %v", aliases)
	}
	if LoadBrandSettingsProjectRoot("") != "" || LoadBrandPathAliases("") != nil {
		t.Fatal("empty projectRoot brand helpers should return zero values")
	}

	wtRoot := filepath.Join(t.TempDir(), "wt")
	if err := fileutil.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	gitFile := filepath.Join(wtRoot, GitWorktreeMetadataEntry)
	if isLinkedWorktreeGitFile(gitFile) {
		t.Fatal("missing .git file should return false")
	}
	for _, content := range []string{"not-gitdir", "gitdir:   ", "gitdir: /repo/.git"} {
		if err := fileutil.WriteFile(gitFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if isLinkedWorktreeGitFile(gitFile) {
			t.Fatalf("isLinkedWorktreeGitFile(%q) should be false", content)
		}
	}
	if err := fileutil.WriteFile(gitFile, []byte("gitdir: /repo/.git/worktrees/wt-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !isLinkedWorktreeGitFile(gitFile) {
		t.Fatal("expected valid linked worktree .git file to return true")
	}
	if dirs := AgentWorktreeLookupDirs(root, "../bad/task"); len(dirs) != 2 {
		t.Fatalf("AgentWorktreeLookupDirs len = %d, want 2", len(dirs))
	}
}

func TestProjectRootWorktreePersistedAndErrorBoundaries(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	nestedProj := filepath.Join(ws, "apps", "svc")
	if err := fileutil.MkdirAll(filepath.Join(ws, ProjectDataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(nestedProj, ProjectDataDir), 0o755); err != nil {
		t.Fatal(err)
	}

	curFile := filepath.Join(ws, ProjectDataDir, CurrentRootFile)
	if err := fileutil.WriteFile(curFile, []byte("apps/svc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadPersistedCurrentRoot(ws); got != nestedProj {
		t.Fatalf("ReadPersistedCurrentRoot relative = %q, want %q", got, nestedProj)
	}
	if err := fileutil.WriteFile(curFile, []byte("../outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadPersistedCurrentRoot(ws); got != "" {
		t.Fatalf("ReadPersistedCurrentRoot escape = %q, want empty", got)
	}

	wt := filepath.Join(base, agentWorktreeTempBucket, "wt-repo", "task-1")
	if err := fileutil.MkdirAll(filepath.Join(wt, ConfigDir), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZQK_PROJECT_ROOT", wt)
	if got := ResolveProjectRoot(wt); got != "" {
		t.Fatalf("ResolveProjectRoot(unseated worktree) = %q, want empty", got)
	}
	if err := BootstrapWorktreeConfig(wt, ws); err != nil {
		t.Fatalf("BootstrapWorktreeConfig: %v", err)
	}
	if got := ResolveProjectRoot(wt); got != ws {
		t.Fatalf("ResolveProjectRoot(seated worktree) = %q, want %q", got, ws)
	}
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", wt)
	if got := ResolveProjectRoot(wt); got != ws {
		t.Fatalf("ResolveProjectRoot(ZQK_TEST_ROOT seated worktree) = %q, want %q", got, ws)
	}

	if _, err := AgentWorktreeMainRepo(""); err == nil {
		t.Fatal("AgentWorktreeMainRepo(\"\") expected error")
	}
	regFile := filepath.Join(base, "notadir")
	if err := fileutil.WriteFile(regFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := BootstrapWorktreeConfig(regFile, ws); err == nil {
		t.Fatal("BootstrapWorktreeConfig(file) expected error")
	}
	if existingDomainDirs("") != nil || existingDomainDirs(regFile) != nil {
		t.Fatal("existingDomainDirs should return nil for empty or non-dir")
	}
	if ProductCLICandidates("") != nil {
		t.Fatal("ProductCLICandidates(\"\") should return nil")
	}
	ReplacePathCache("", map[string]string{"a": "b"})
	if !gitBoundaryStopsWalk(ws, true, true) {
		t.Fatal("expected gitBoundaryStopsWalk=true when dir has .git dir and .zqk")
	}
	if gitBoundaryStopsWalk(filepath.Join(base, "plain"), true, true) {
		t.Fatal("expected gitBoundaryStopsWalk=false when dir has no .zqk")
	}
}
