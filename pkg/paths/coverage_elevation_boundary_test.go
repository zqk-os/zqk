package paths

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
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

func initGitRepoForPathsTest(t *testing.T, dir string, bare bool) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, DirPerm755); err != nil {
		t.Fatal(err)
	}
	args := []string{"init"}
	if bare {
		args = append(args, "--bare")
	}
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init %s: %v (%s)", dir, err, string(out))
	}
	if bare {
		return
	}
	for _, cfg := range [][]string{
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"commit", "--allow-empty", "-m", "init"},
	} {
		c := execwrap.Command("git", cfg...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", cfg, err, string(out))
		}
	}
}

func sameEvalPath(t *testing.T, a, b string) bool {
	t.Helper()
	norm := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Clean(r)
		}
		return filepath.Clean(p)
	}
	return norm(a) == norm(b)
}

func TestWorktreeGitCommonDirAndBootstrapErrorBoundaries(t *testing.T) {
	base := t.TempDir()

	// Subdirectory under /tmp/ATK-... exercises slash-based worktree path check.
	if !IsAgentWorktreePath("/tmp/ATK-999/nested/subdir") {
		t.Fatal("expected /tmp/ATK-999/nested/subdir to be detected as worktree path")
	}

	// Regular file inside a linked worktree exercises !info.IsDir() fallback in isLinkedGitWorktreePath.
	linkedWT := filepath.Join(base, "linked-wt")
	if err := fileutil.MkdirAll(linkedWT, DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(linkedWT, GitWorktreeMetadataEntry), []byte("gitdir: /repo/.git/worktrees/w1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	innerFile := filepath.Join(linkedWT, "file.txt")
	if err := fileutil.WriteFile(innerFile, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !isLinkedGitWorktreePath(innerFile) {
		t.Fatal("expected regular file inside linked worktree to return true")
	}

	// Normal git repo returns relative ".git" from rev-parse --git-common-dir.
	normalRepo := filepath.Join(base, "normal-repo")
	initGitRepoForPathsTest(t, normalRepo, false)
	if got, err := gitCommonWorkingTree(normalRepo); err != nil || got != normalRepo {
		t.Fatalf("gitCommonWorkingTree(normal) = (%q, %v), want %q", got, err, normalRepo)
	}
	if got := FindWorktreeProjectRoot(normalRepo); got != "" {
		t.Fatalf("FindWorktreeProjectRoot(normal git dir) = %q, want empty", got)
	}

	// Bare git repo returns non-.git common dir path.
	bareRepo := filepath.Join(base, "bare.git")
	initGitRepoForPathsTest(t, bareRepo, true)
	if got, err := gitCommonWorkingTree(bareRepo); err != nil || got != bareRepo {
		t.Fatalf("gitCommonWorkingTree(bare) = (%q, %v), want %q", got, err, bareRepo)
	}

	// Repo located inside worktree bucket causes AgentWorktreeMainRepo to refuse worktree-as-main.
	wtBucketRepo := filepath.Join(base, agentWorktreeTempBucket, "nested-repo")
	initGitRepoForPathsTest(t, wtBucketRepo, false)
	if _, err := AgentWorktreeMainRepo(wtBucketRepo); err == nil {
		t.Fatal("expected AgentWorktreeMainRepo to refuse main repo inside worktree bucket")
	}

	// Non-empty directory at config/zqk-local.yaml causes WriteStandardFile failure in BootstrapWorktreeConfig.
	badBootstrap := filepath.Join(base, "bad-bootstrap")
	badCfgPath := filepath.Join(badBootstrap, ConfigDir, ZqkLocalConfigFileName)
	if err := fileutil.MkdirAll(badCfgPath, DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(badCfgPath, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := BootstrapWorktreeConfig(badBootstrap, normalRepo); err == nil {
		t.Fatal("expected BootstrapWorktreeConfig to fail when zqk-local.yaml is a non-empty dir")
	}
}

func TestResolveProjectRoot_WorktreeGitFallbackAndIgnoredHomeBoundaries(t *testing.T) {
	base := t.TempDir()
	mainRepo := filepath.Join(base, "studio")
	initGitRepoForPathsTest(t, mainRepo, false)
	if err := fileutil.MkdirAll(filepath.Join(mainRepo, ProjectDataDir), DirPerm755); err != nil {
		t.Fatal(err)
	}

	// Create a real linked git worktree under zqk-worktrees without config/zqk-local.yaml.
	wtDir := filepath.Join(base, agentWorktreeTempBucket, "studio-key", "task-wt")
	if err := fileutil.MkdirAll(filepath.Dir(wtDir), DirPerm755); err != nil {
		t.Fatal(err)
	}
	cmd := execwrap.Command("git", "worktree", "add", "-b", "wt-branch-plan301", wtDir)
	cmd.Dir = mainRepo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, string(out))
	}

	// ZQK_PROJECT_ROOT and ZQK_TEST_ROOT resolve linked worktree via AgentWorktreeMainRepo fallback.
	t.Setenv(zqkenv.ProjectRoot().Name(), wtDir)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	if got := ResolveProjectRoot(wtDir); !sameEvalPath(t, got, mainRepo) {
		t.Fatalf("ResolveProjectRoot(PROJECT_ROOT=wt) = %q, want %q", got, mainRepo)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), wtDir)
	if got := ResolveProjectRoot(wtDir); !sameEvalPath(t, got, mainRepo) {
		t.Fatalf("ResolveProjectRoot(TEST_ROOT=wt) = %q, want %q", got, mainRepo)
	}

	// Unset env vars + persisted current_root resolves nested project root; invalid target returns "".
	t.Setenv(zqkenv.TestRoot().Name(), "")
	subProj := filepath.Join(mainRepo, "nested-app")
	if err := fileutil.MkdirAll(filepath.Join(subProj, ProjectDataDir), DirPerm755); err != nil {
		t.Fatal(err)
	}
	curFile := filepath.Join(mainRepo, ProjectDataDir, CurrentRootFile)
	if err := fileutil.WriteFile(curFile, []byte("nested-app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ResolveProjectRoot(mainRepo); got != subProj {
		t.Fatalf("ResolveProjectRoot(persisted current_root) = %q, want %q", got, subProj)
	}
	if err := fileutil.WriteFile(curFile, []byte("no-zqk-dir\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadPersistedCurrentRoot(mainRepo); got != "" {
		t.Fatalf("ReadPersistedCurrentRoot(no .zqk) = %q, want empty", got)
	}

	// Ignored roots: /, HOME, symlinked HOME target, and evalTemp ancestor.
	if IsValidProjectRoot("/") || IsValidProjectRoot("/tmp") {
		t.Fatal("system dirs must not be valid project roots")
	}
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	if err := fileutil.MkdirAll(realHome, DirPerm755); err != nil {
		t.Fatal(err)
	}
	if _, err := fileutil.EnsureSymlink(linkHome, realHome); err != nil {
		t.Fatal(err)
	}
	evalRealHome := realHome
	if resolved, err := filepath.EvalSymlinks(realHome); err == nil {
		evalRealHome = filepath.Clean(resolved)
	}
	t.Setenv(zqkenv.OSHome().Name(), linkHome)
	if !isIgnoredNestedProjectRoot(linkHome) || !isIgnoredNestedProjectRoot(evalRealHome) {
		t.Fatal("expected HOME and symlink-resolved HOME to be ignored project roots")
	}
	if evalTmp, err := filepath.EvalSymlinks(fileutil.TempDir()); err == nil {
		if !isIgnoredNestedProjectRoot(filepath.Dir(evalTmp)) {
			t.Fatal("expected evalTemp parent dir to be ignored")
		}
	}
	if !gitBoundaryStopsWalk(mainRepo, true, false) {
		t.Fatal("git file boundary must always stop walk")
	}
}

func TestBrandAliasesModuleAndProductCLIBoundaries(t *testing.T) {
	base := t.TempDir()

	// Brand aliases: malformed YAML, missing test settings fallback, empty project_root/aliases.
	badYAMLRoot := filepath.Join(base, "bad-yaml")
	if err := fileutil.MkdirAll(filepath.Join(badYAMLRoot, ConfigDir), DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(badYAMLRoot, ConfigDir, ZqkConfigFileName), []byte(": [broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadBrandSettingsProjectRoot(badYAMLRoot); got != "" {
		t.Fatalf("LoadBrandSettingsProjectRoot(bad yaml) = %q", got)
	}

	cliOnlyRoot := filepath.Join(base, "cli-only")
	if err := fileutil.MkdirAll(filepath.Join(cliOnlyRoot, ConfigDir), DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(cliOnlyRoot, ConfigDir, ZqkConfigFileName), []byte("cli:\n  binary_path: /bin/custom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if LoadBrandSettingsProjectRoot(cliOnlyRoot) != "" || LoadBrandPathAliases(cliOnlyRoot) != nil {
		t.Fatal("cli-only config should yield empty project_root and nil aliases")
	}

	noCfgRoot := filepath.Join(base, "no-cfg")
	t.Setenv(zqkenv.TestRoot().Name(), noCfgRoot)
	if got := SettingsPathForRoot(noCfgRoot); !strings.HasSuffix(got, ZqkTestConfigFileName) {
		t.Fatalf("SettingsPathForRoot(no cfg) = %q, want test config fallback", got)
	}
	t.Setenv(zqkenv.TestRoot().Name(), "")

	// CLI rewrite token without needle, module_root ascent failure + paren skip, resolveProductCLI empty root.
	if got := rewriteCLIToken("plain sentence", "zqk", "alt"); got != "plain sentence" {
		t.Fatalf("rewriteCLIToken(no needle) = %q", got)
	}
	if _, err := ModuleRootFromPath(base); err == nil {
		t.Fatal("expected ModuleRootFromPath error outside go.mod tree")
	}
	if mod, err := parseModuleImportPath([]byte("module (\nmodule example.com/mod\n")); err != nil || mod != "example.com/mod" {
		t.Fatalf("parseModuleImportPath(paren skip) = (%q, %v)", mod, err)
	}
	t.Setenv(zqkenv.Bin().Name(), "")
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	if got := resolveProductCLI(""); got == "" {
		t.Fatal("resolveProductCLI(\"\") should return non-empty fallback")
	}
}

func TestNestingResolverSpecSocketAndGitFallbackBoundaries(t *testing.T) {
	base := t.TempDir()

	// Nesting scan: ignored scan dirs, missing root walk error, regular file skip.
	if !isIgnoredScanDir("testdata", filepath.Join(base, "testdata")) || !isIgnoredScanDir(".tmp1", filepath.Join(base, ".tmp1")) {
		t.Fatal("expected testdata and .tmp* to be ignored scan dirs")
	}
	if _, err := FindNestedProjectRoots(filepath.Join(base, "missing-root")); err != nil {
		t.Fatalf("FindNestedProjectRoots(missing) unexpected err = %v", err)
	}
	regFile := filepath.Join(base, "plain.txt")
	if err := fileutil.WriteFile(regFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := FindNestedProjectRoots(base); err != nil {
		t.Fatalf("FindNestedProjectRoots(with file) err = %v", err)
	}

	// Resolver escape fallback, spec_layout fast flat hit + verifyDomainFastHit miss, unix socket dir error.
	AddPathAlias(base, "escape_rel", "../outside")
	if got, err := ResolvePathStrict(base, "prefix:escape_rel"); err != nil || got == "" {
		t.Fatalf("ResolvePathStrict(escape_rel) = (%q, %v)", got, err)
	}
	if existingDomainDirs(filepath.Join(base, "missing-specs")) != nil {
		t.Fatal("existingDomainDirs(missing) should be nil")
	}
	if existingDomainPathCandidates("", "a.yaml") != nil || existingDomainPathCandidates(base, "") != nil {
		t.Fatal("existingDomainPathCandidates empty args should return nil")
	}
	specsDir := filepath.Join(base, "specs-fast")
	if err := fileutil.MkdirAll(filepath.Join(specsDir, "dna"), DirPerm755); err != nil {
		t.Fatal(err)
	}
	flatFile := filepath.Join(specsDir, "flat.yaml")
	if err := fileutil.WriteFile(flatFile, []byte("kind: flat\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstHit := FindDomainFile(specsDir, "flat.yaml")
	secondHit := FindDomainFile(specsDir, "flat.yaml")
	if firstHit != flatFile || secondHit != flatFile {
		t.Fatal("FindDomainFile flat fast-hit failed")
	}
	if _, ok := verifyDomainFastHit(specsDir, "missing.yaml", filepath.Join(specsDir, "other", "missing.yaml")); ok {
		t.Fatal("verifyDomainFastHit expected false when prevPath not in existing domains")
	}
	if err := EnsureUnixSocketDir(filepath.Join(regFile, "daemon.sock")); err == nil {
		t.Fatal("EnsureUnixSocketDir under regular file expected error")
	}

	// resolveGitWorktreeFile fallback paths: custom gitdir without commondir (both error and valid repo).
	orphanWT := filepath.Join(base, "orphan-wt")
	if err := fileutil.MkdirAll(orphanWT, DirPerm755); err != nil {
		t.Fatal(err)
	}
	orphanGitFile := filepath.Join(orphanWT, GitWorktreeMetadataEntry)
	if err := fileutil.WriteFile(orphanGitFile, []byte("gitdir: "+filepath.Join(base, "custom-meta")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveGitWorktreeFile(orphanWT, orphanGitFile); got != "" {
		t.Fatalf("resolveGitWorktreeFile(orphan) = %q, want empty", got)
	}
	realRepo := filepath.Join(base, "direct-git-repo")
	initGitRepoForPathsTest(t, realRepo, false)
	if err := fileutil.MkdirAll(filepath.Join(realRepo, ProjectDataDir), DirPerm755); err != nil {
		t.Fatal(err)
	}
	directWT := filepath.Join(base, "direct-wt")
	if err := fileutil.MkdirAll(directWT, DirPerm755); err != nil {
		t.Fatal(err)
	}
	directGitFile := filepath.Join(directWT, GitWorktreeMetadataEntry)
	if err := fileutil.WriteFile(directGitFile, []byte("gitdir: "+filepath.Join(realRepo, GitWorktreeMetadataEntry)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveGitWorktreeFile(directWT, directGitFile); !sameEvalPath(t, got, realRepo) {
		t.Fatalf("resolveGitWorktreeFile(git rev-parse fallback) = %q, want %q", got, realRepo)
	}
}
