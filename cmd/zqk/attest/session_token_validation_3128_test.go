package attest

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

func TestAttestRecord_SessionTokenValidation_GH3128(t *testing.T) {
	clearIdentityEnv(t)
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	root := initAttestGitRepo(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	if err := fileutil.WriteFile(filepath.Join(root, "alpha.go"), []byte("package alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := storage.EnsurePathAliasCacheReady(root); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	sp, err := storage.NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, sp))
	})
	ctx := pkgctx.NewSystemContext()
	valid := zqksession.StartCLISession(ctx, root, "attest-session", pkgctx.SystemAccountID, sp)
	if valid == "" {
		t.Fatal("StartCLISession returned empty")
	}
	ended := zqksession.StartCLISession(ctx, root, "attest-ended-session", pkgctx.SystemAccountID, sp)
	if err := zqksession.End(ctx, root, ended, zqksession.StatusCompleted, pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("end session: %v", err)
	}
	if q := caspkg.GetListingIndexWriteQueueForProjectRoot(root); q != nil {
		_ = q.FlushAllWithDeadline(time.Now().Add(5 * time.Second))
	}

	for name, token := range map[string]string{
		"unknown session": "ZQK-999999",
		"ended session":   ended,
	} {
		t.Setenv(zqkenv.APIKey().Name(), token)
		out, err := executeAttest(t, root, context.Background(), "record", "--files", "alpha.go", "--reason", "session check")
		if err == nil {
			t.Errorf("attest record accepted %s: %s", name, out)
		}
		if err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("attest record error for %s repeats the presented token", name)
		}
	}

	t.Setenv(zqkenv.APIKey().Name(), valid)
	out, err := executeAttest(t, root, context.Background(), "record", "--files", "alpha.go", "--reason", "session check")
	if err != nil {
		t.Fatalf("attest record rejected a valid stored session token: %v", err)
	}
	if !strings.Contains(out, "Account: "+pkgctx.SystemAccountID) {
		t.Fatalf("attest record did not report the session account: %s", out)
	}
}
