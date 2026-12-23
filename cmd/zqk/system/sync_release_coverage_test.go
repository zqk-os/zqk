package system

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func runSyncGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	zqkenv.WireExecForIsolatedProject(cmd, dir)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=coverage",
		"GIT_AUTHOR_EMAIL=coverage@example.com",
		"GIT_COMMITTER_NAME=coverage",
		"GIT_COMMITTER_EMAIL=coverage@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func initSyncGitRepo(t *testing.T, dir string) {
	t.Helper()
	runSyncGit(t, dir, "init", "-b", "main")
	// Keep commits made by the code under test independent of the machine's
	// global Git identity. The fixture's own commits pass identity through
	// runSyncGit, but gitCommit uses the repository configuration.
	runSyncGit(t, dir, "config", "--local", "user.name", "coverage")
	runSyncGit(t, dir, "config", "--local", "user.email", "coverage@example.com")
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "README.md"), []byte("# sync\n")); err != nil {
		t.Fatal(err)
	}
	runSyncGit(t, dir, "add", "README.md")
	runSyncGit(t, dir, "commit", "-m", "initial")
}

func TestSyncReleaseCoverage_GitOperationsInLocalRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git not installed: %v", err)
	}
	dir := t.TempDir()
	logger := logging.NewEventLogger(context.Background())
	cmd := &cobra.Command{Use: "sync"}

	if err := validateGitRepository(dir, logger); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Errorf("non-git directory = %v", err)
	}
	initSyncGitRepo(t, dir)
	if err := validateGitRepository(dir, logger); err != nil {
		t.Errorf("git repository validation = %v", err)
	}

	if got := generateBranchName("PRI-210"); got != "feature/pri-210" {
		t.Errorf("branch name = %q", got)
	}
	branch, err := getCurrentBranch(dir)
	if err != nil || branch != "main" {
		t.Errorf("current branch = %q, %v", branch, err)
	}

	if err := ensureBranch(dir, "main", logger, false); err != nil {
		t.Errorf("already on branch = %v", err)
	}
	if err := ensureBranch(dir, "feature/pri-dry", logger, true); err != nil {
		t.Errorf("dry-run branch creation = %v", err)
	}
	if runSyncGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD") != "main" {
		t.Error("dry run changed the branch")
	}
	if err := ensureBranch(dir, "feature/pri-210", logger, false); err != nil {
		t.Fatalf("create branch: %v", err)
	}
	if got := runSyncGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "feature/pri-210" {
		t.Errorf("branch after creation = %q", got)
	}
	if err := ensureBranch(dir, "main", logger, true); err != nil {
		t.Errorf("dry-run switch = %v", err)
	}
	if err := ensureBranch(dir, "main", logger, false); err != nil {
		t.Errorf("switch to existing branch = %v", err)
	}
	if got := runSyncGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("branch after switch = %q", got)
	}
	if err := ensureBranch(filepath.Join(dir, "missing"), "x", logger, false); err == nil {
		t.Error("branch management outside a repository should fail")
	}

	if _, err := getChangedFiles(dir); err == nil || !strings.Contains(err.Error(), "no changes to commit") {
		t.Errorf("clean repository changes = %v", err)
	}
	if err := gitStage(cmd, dir, logger, true); err != nil {
		t.Errorf("dry-run stage without changes = %v", err)
	}

	change := filepath.Join(dir, "BLI-1234-notes.txt")
	if err := fileutil.WriteStandardFile(change, []byte("change\n")); err != nil {
		t.Fatal(err)
	}
	changed, err := getChangedFiles(dir)
	if err != nil || len(changed) != 1 {
		t.Errorf("changed files = %v, %v", changed, err)
	}
	if items := extractBacklogItems([]string{"?? BLI-1234-notes.txt", " M BLI-99.yaml", " M README.md"}); !items["BLI-1234"] || !items["BLI-99"] || len(items) != 2 {
		t.Errorf("extracted backlog items = %v", items)
	}

	if err := gitStage(cmd, dir, logger, true); err != nil {
		t.Errorf("dry-run stage = %v", err)
	}
	if status := runSyncGit(t, dir, "diff", "--cached", "--name-only"); status != "" {
		t.Errorf("dry-run staged %q", status)
	}
	if err := gitStage(cmd, dir, logger, false); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if status := runSyncGit(t, dir, "diff", "--cached", "--name-only"); !strings.Contains(status, "BLI-1234-notes.txt") {
		t.Errorf("staged files = %q", status)
	}

	plan := map[string]any{objects.FieldKeyID: "PRI-210", objects.FieldKeyTitle: "Coverage plan"}
	message, err := generateCommitMessage(dir, nil, context.Background(), plan, logger)
	if err != nil {
		t.Fatalf("generate commit message: %v", err)
	}
	for _, want := range []string{"PRI-210: Coverage plan", "Related backlog items: BLI-1234", "Changed 1 file(s)"} {
		if !strings.Contains(message, want) {
			t.Errorf("commit message missing %q: %q", want, message)
		}
	}
	if got := buildPriorityPlanMessage(nil); got != "" {
		t.Errorf("nil plan message = %q", got)
	}
	if got := buildPriorityPlanMessage(map[string]any{}); got != "" {
		t.Errorf("plan without id = %q", got)
	}
	if got := buildPriorityPlanMessage(map[string]any{objects.FieldKeyID: "PRI-1"}); got != "PRI-1" {
		t.Errorf("plan without title = %q", got)
	}
	if got := buildBacklogItemsMessage(map[string]bool{"BLI-2": true, "BLI-1": true}); got != "\n\nRelated backlog items: BLI-1, BLI-2" {
		t.Errorf("backlog message = %q", got)
	}
	if got := buildCommitMessageParts(nil, nil, 0); got != "Update: 0 file(s) changed" {
		t.Errorf("fallback commit message = %q", got)
	}

	if err := gitCommit(cmd, dir, message, logger, true); err != nil {
		t.Errorf("dry-run commit = %v", err)
	}
	if err := gitCommit(cmd, dir, "coverage commit", logger, false); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if got := runSyncGit(t, dir, "log", "-1", "--pretty=%s"); got != "coverage commit" {
		t.Errorf("latest commit = %q", got)
	}
	if err := gitCommit(cmd, dir, "nothing", logger, false); err == nil {
		t.Error("commit without staged changes should fail")
	}

	if err := gitPull(dir, true, logger, true); err != nil {
		t.Errorf("dry-run pull = %v", err)
	}
	if err := gitPush(cmd, dir, true, logger, true); err != nil {
		t.Errorf("dry-run push = %v", err)
	}
	if err := gitPull(dir, false, logger, false); err == nil {
		t.Error("pull without remote should fail")
	}
	if err := gitPush(cmd, dir, false, logger, false); err == nil {
		t.Error("push without remote should fail")
	}

	if err := handleHealthCheck(false, true, false, false, dir, logger, true); err != nil {
		t.Errorf("disabled health check = %v", err)
	}
	if err := handleHealthCheck(true, false, false, false, dir, logger, true); err != nil {
		t.Errorf("health check without mutation = %v", err)
	}
	if err := handleHealthCheck(true, true, false, false, dir, logger, true); err != nil {
		t.Errorf("dry-run health check = %v", err)
	}
	if err := handleStaging(false, cmd, dir, logger, false); err != nil {
		t.Errorf("disabled staging = %v", err)
	}
	if err := handleCommitting(false, false, "", cmd, dir, nil, nil, nil, logger, true); err != nil {
		t.Errorf("disabled commit = %v", err)
	}
	if err := handleCommitting(true, false, "", cmd, dir, nil, nil, nil, logger, true); err == nil || !strings.Contains(err.Error(), "commit message required") {
		t.Errorf("commit without message = %v", err)
	}
	if err := handleCommitting(false, true, "", cmd, dir, nil, nil, nil, logger, true); err == nil {
		t.Error("auto-commit without plan should fail")
	}
	if err := handlePulling(false, dir, false, logger, true); err != nil {
		t.Errorf("disabled pull = %v", err)
	}
	if err := handlePushing(false, true, cmd, dir, false, nil, nil, nil, "", "", logger, true); err != nil {
		t.Errorf("disabled push = %v", err)
	}
	if err := handlePushing(true, false, cmd, dir, true, nil, nil, nil, "", "", logger, true); err != nil {
		t.Errorf("dry-run push with PR = %v", err)
	}
	if err := ensureBranchForPlan(map[string]any{}, dir, logger, true); err != nil {
		t.Errorf("plan without ID = %v", err)
	}
	if err := ensureBranchForPlan(map[string]any{objects.FieldKeyID: "PRI-77"}, dir, logger, true); err != nil {
		t.Errorf("plan branch dry run = %v", err)
	}
}

func TestSyncReleaseCoverage_TableOutputAndPullRequestDetails(t *testing.T) {
	logger := logging.NewEventLogger(context.Background())
	if err := parseTableOutput("Tier 1 (Blocking): 3\n", logger); err == nil || !strings.Contains(err.Error(), "tier 1 (blocking) violations detected: 3") {
		t.Errorf("table with violations = %v", err)
	}
	if err := parseTableOutput("Tier 1 (Blocking): 0\n", logger); err != nil {
		t.Errorf("table without violations = %v", err)
	}
	if err := parseTableOutput("no table", logger); err != nil {
		t.Errorf("unrecognized output = %v", err)
	}

	if _, err := detectGitHostingPlatform(t.TempDir()); err == nil {
		t.Error("directory without remote should not detect a platform")
	}
	if err := createPRForPlatform("bitbucket", t.TempDir(), "b", "t", "body", logger); err == nil || !strings.Contains(err.Error(), "unsupported platform") {
		t.Errorf("unsupported platform = %v", err)
	}
	if _, _, err := generatePRDetails(nil, context.Background(), nil, logger); err == nil || !strings.Contains(err.Error(), "no priority plan available") {
		t.Errorf("PR details without plan = %v", err)
	}
	title, body, err := preparePRTitleAndBody("", "", nil, context.Background(), nil, "feature/x", logger)
	if err != nil || title != "Update: feature/x" || body != "Automated PR/MR creation" {
		t.Errorf("fallback PR details = %q, %q, %v", title, body, err)
	}
	title, body, err = preparePRTitleAndBody("Custom title", "Custom body", nil, context.Background(), nil, "feature/x", logger)
	if err != nil || title != "Custom title" || body != "Custom body" {
		t.Errorf("explicit PR details = %q, %q, %v", title, body, err)
	}
	verifyBacklogItemsCompletion(nil, nil, context.Background(), logger)
	verifyBacklogItemsCompletion(map[string]any{}, nil, context.Background(), logger)
}

func TestSyncReleaseCoverage_PriorityPlanLookupAndPRBody(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.sync.coverage",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	logger := logging.NewEventLogger(ctx)

	if _, err := findCurrentPriorityPlan(ctx, project.FileStorage); err == nil || !strings.Contains(err.Error(), "no active or in_progress priority plans found") {
		t.Errorf("lookup without plans = %v", err)
	}
	if complete, err := checkAllBacklogItemsComplete(project.FileStorage, ctx, "PRI-SYNC-404", logger); err != nil || !complete {
		t.Errorf("plan without backlog items complete = %v, %v", complete, err)
	}

	plan := map[string]any{
		objects.FieldKeyID:            "PRI-SYNC-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Sync coverage plan",
		objects.FieldKeyDescription:   "Plan description",
		objects.FieldKeyContext:       "Plan context",
		objects.FieldKeyStatus:        "in_progress",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	storage.CreateCASVisible(t, project.FileStorage, storage.WithCLIOperation(ctx), secCtx, plan, "in_progress")
	for _, item := range []map[string]any{
		{objects.FieldKeyID: "BLI-SYNC-001", objects.FieldKeyStatus: "planned"},
		{objects.FieldKeyID: "BLI-SYNC-002", objects.FieldKeyStatus: objects.ObjectStatusArchived},
	} {
		item[objects.FieldKeyKind] = objects.KindBacklogItem
		item[objects.FieldKeyTitle] = "Sync item"
		item[objects.FieldKeyPriorityPlanRef] = "PRI-SYNC-001"
		item[objects.FieldKeySchemaVersion] = objects.DefaultSchemaVersion
		storage.CreateCASVisible(t, project.FileStorage, storage.WithCLIOperation(ctx), secCtx, item, item[objects.FieldKeyStatus].(string))
	}

	found, err := findCurrentPriorityPlan(ctx, project.FileStorage)
	if err != nil {
		t.Fatalf("find current plan: %v", err)
	}
	if found[objects.FieldKeyID] != "PRI-SYNC-001" {
		t.Errorf("current plan = %v", found[objects.FieldKeyID])
	}
	title, body, err := generatePRDetails(project.FileStorage, ctx, found, logger)
	if err != nil {
		t.Fatalf("generate PR details: %v", err)
	}
	if title != "PRI-SYNC-001: Sync coverage plan" {
		t.Errorf("PR title = %q", title)
	}
	for _, want := range []string{"## Sync coverage plan", "**Description:**\nPlan description", "**Context:**\nPlan context", "system sync --create-pr"} {
		if !strings.Contains(body, want) {
			t.Errorf("PR body missing %q:\n%s", want, body)
		}
	}
	items, err := listBacklogItemsForPlan(ctx, project.FileStorage, "PRI-SYNC-001")
	if err != nil {
		t.Fatalf("list backlog items: %v", err)
	}
	if len(items) > 0 {
		if complete, err := checkAllBacklogItemsComplete(project.FileStorage, ctx, "PRI-SYNC-001", logger); err != nil || complete {
			t.Errorf("plan with planned item complete = %v, %v", complete, err)
		}
		if !strings.Contains(body, "## Backlog Items") {
			t.Errorf("PR body missing backlog summary:\n%s", body)
		}
	}
	verifyBacklogItemsCompletion(found, project.FileStorage, ctx, logger)

	title, body, err = preparePRTitleAndBody("Given title", "", project.FileStorage, ctx, found, "feature/pri-sync-001", logger)
	if err != nil || title != "Given title" || !strings.Contains(body, "Sync coverage plan") {
		t.Errorf("generated body with given title = %q, %v\n%s", title, err, body)
	}

	initSyncGitRepo(t, project.Root)
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	syncCmd := NewSyncCmd()
	cli.SetContext(syncCmd, cli.ContextForProjectRoot(project.Root))
	syncCmd.SetArgs([]string{"--dry-run", "--skip-check", "--stage", "--commit", "--message", "dry run commit", "--pull", "--push", "--verify", "--create-pr"})
	if err := syncCmd.Execute(); err != nil {
		t.Errorf("dry-run sync command = %v", err)
	}
	if got := runSyncGit(t, project.Root, "rev-parse", "--abbrev-ref", "HEAD"); got != "feature/pri-sync-001" && got != "main" {
		t.Errorf("unexpected branch after dry-run sync: %q", got)
	}
}
