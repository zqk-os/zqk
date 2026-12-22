package app

import (
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestLogout_ReportsSessionEndFailure(t *testing.T) {
	projectRoot, sp := setupSessionValidationProject(t)
	ctx := pkgctx.NewSystemContext()

	active := StartZqkSession(ctx, projectRoot, "logout-active", pkgctx.SystemAccountID, sp)
	if active == "" {
		t.Fatal("StartZqkSession returned empty")
	}
	t.Setenv(zqkenv.SessionID().Name(), active)
	logoutCmd := &cobra.Command{Use: "logout"}
	logoutCmd.SetContext(cli.WithStorageProvider(context.Background(), sp))
	if err := runLogout(logoutCmd, nil); err != nil {
		t.Fatalf("logout of an active session failed: %v", err)
	}
	obj, err := sp.Read(ctx, pkgctx.NewSystemSecurityContext(), active)
	if err != nil {
		t.Fatalf("read session after logout: %v", err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != zqkStatusDone {
		t.Fatalf("status after logout = %q, want %q", got, zqkStatusDone)
	}

	// A session ID that has no stored session cannot be ended.
	t.Setenv(zqkenv.SessionID().Name(), "ZQK-999999")
	if WritePersistedSessionID(ctx, projectRoot, "ZQK-999999", pkgctx.SystemAccountID, sp) == false {
		t.Log("persisted session ID was not written")
	}
	missingCmd := &cobra.Command{Use: "logout"}
	missingCmd.SetContext(cli.WithStorageProvider(context.Background(), sp))
	err = runLogout(missingCmd, nil)
	if err == nil {
		t.Fatal("logout reported success although the session could not be ended")
	}
	if !strings.Contains(err.Error(), "logout could not end session") {
		t.Fatalf("logout error = %q, want it to report that the session could not be ended", err)
	}
}
