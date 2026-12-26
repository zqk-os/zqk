//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type recordingOverrideStorage struct {
	err     error
	debtID  string
	lastObj map[string]any
	lastCtx context.Context
}

func (s *recordingOverrideStorage) Create(ctx context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	s.lastCtx = ctx
	s.lastObj = obj
	if s.err != nil {
		return s.err
	}
	obj[objects.FieldKeyID] = s.debtID
	return nil
}

func closeOverrideFile(t *testing.T, f *os.File) {
	t.Helper()
	if f == nil {
		return
	}
	if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.Errorf("close file %s: %v", f.Name(), err)
	}
}

func runOverrideWithPTYInput(t *testing.T, input string, writeOnlyTTY bool, cmd *cobra.Command, ctx context.Context, store OverrideStorage, targetKind string) error {
	t.Helper()
	t.Setenv(zqkenv.EnvCI().Name(), "")
	t.Setenv(zqkenv.ExecSource().Name(), "")

	master, slave := openOverridePTY(t)
	stdinFile := slave
	var woSlave *os.File
	if writeOnlyTTY {
		// Opening the PTY slave O_WRONLY while master remains open keeps term.IsTerminal
		// true on both Linux (TCGETS) and Darwin (TIOCGETA), while ReadString fails
		// deterministically with EBADF. Closing master would hang up the Linux PTY slave
		// and cause TCGETS to fail before ReadString is reached.
		var err error
		woSlave, err = fileutil.OpenFile(slave.Name(), fileutil.O_WRONLY, 0)
		if err != nil {
			closeOverrideFile(t, slave)
			closeOverrideFile(t, master)
			t.Fatalf("open write-only pty slave %s: %v", slave.Name(), err)
		}
		stdinFile = woSlave
	}

	origIn := os.Stdin
	os.Stdin = stdinFile
	t.Cleanup(func() {
		os.Stdin = origIn
		closeOverrideFile(t, woSlave)
		closeOverrideFile(t, slave)
		closeOverrideFile(t, master)
	})

	if !writeOnlyTTY && input != "" {
		if _, err := master.Write([]byte(input)); err != nil {
			t.Fatalf("write pty confirmation: %v", err)
		}
	}

	reason := "Emergency operator bypass with full justification exceeding thirty characters and five words."
	secCtx := &pkgctx.SecurityContext{AccountID: "ACC-OPERATOR"}
	return EnforceOverrideFriction(cmd, ctx, secCtx, store, "OBJ-42", targetKind, reason)
}

func TestEnforceOverrideFriction_InteractiveTTYBranches(t *testing.T) {
	cmdWithErr := func() (*cobra.Command, *bytes.Buffer) {
		var buf bytes.Buffer
		cmd := NewCommandBuilder("override-test").Build()
		cmd.SetErr(&buf)
		return cmd, &buf
	}

	t.Run("read_error_on_closed_tty", func(t *testing.T) {
		cmd, errBuf := cmdWithErr()
		err := runOverrideWithPTYInput(t, "", true, cmd, context.Background(), &recordingOverrideStorage{}, "backlog_item")
		if err == nil || !strings.Contains(err.Error(), "failed to read confirmation input") {
			t.Fatalf("expected read error, got: %v", err)
		}
		if errBuf.Len() == 0 {
			t.Fatal("expected override prompt output on command stderr")
		}
	})

	t.Run("mismatched_confirmation_phrase", func(t *testing.T) {
		cmd, errBuf := cmdWithErr()
		err := runOverrideWithPTYInput(t, "wrong phrase\n", false, cmd, context.Background(), &recordingOverrideStorage{}, "backlog_item")
		if err == nil || !strings.Contains(err.Error(), "confirmation phrase did not match") {
			t.Fatalf("expected mismatch error, got: %v", err)
		}
		if errBuf.Len() == 0 {
			t.Fatal("expected override prompt output on command stderr")
		}
	})

	t.Run("nil_storage_after_confirmation", func(t *testing.T) {
		cmd, errBuf := cmdWithErr()
		err := runOverrideWithPTYInput(t, OverrideConfirmationPhrase+"\n", false, cmd, context.Background(), nil, "backlog_item")
		if err == nil || !strings.Contains(err.Error(), "override storage is nil") {
			t.Fatalf("expected nil storage error, got: %v", err)
		}
		if errBuf.Len() == 0 {
			t.Fatal("expected override prompt output on command stderr")
		}
	})

	t.Run("nil_ctx_backlog_item_records_debt", func(t *testing.T) {
		cmd, buf := cmdWithErr()
		store := &recordingOverrideStorage{debtID: "DEBT-99"}
		var nilCtx context.Context
		err := runOverrideWithPTYInput(t, OverrideConfirmationPhrase+"\n", false, cmd, nilCtx, store, "backlog_item")
		if err != nil {
			t.Fatalf("expected nil error, got: %v", err)
		}
		if store.lastObj[objects.FieldKeyBacklogRef] != "OBJ-42" || !strings.Contains(buf.String(), "DEBT-99") {
			t.Fatalf("unexpected debt record or output: obj=%v out=%q", store.lastObj, buf.String())
		}
	})

	t.Run("canceled_ctx_nil_cmd_and_store_error", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		store := &recordingOverrideStorage{err: errors.New("storage offline")}
		err := runOverrideWithPTYInput(t, OverrideConfirmationPhrase+"\n", false, nil, canceledCtx, store, "requirement")
		if err != nil {
			t.Fatalf("expected nil error on warning-only store failure, got: %v", err)
		}
		if store.lastCtx == nil || store.lastCtx.Err() != nil {
			t.Fatalf("expected WithoutCancel context for debt creation, got err=%v", store.lastCtx.Err())
		}
	})
}
