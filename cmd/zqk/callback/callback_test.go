package callback

// BLI-177483 inventory: ZQK_TEST_ROOT in comments only (ResolveProjectRoot); no RunProjectTestTeardown / temp project.

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupCallbackTestProjectRoot(t *testing.T) (string, string) {
	t.Helper()
	tmpDir := t.TempDir()
	projectRoot := filepath.Join(tmpDir, "test-project")
	if err := fileutil.MkdirAll(projectRoot, paths.DirPerm755); err != nil {
		t.Fatalf("failed to create project root: %v", err)
	}
	return tmpDir, projectRoot
}

func newCallbackTestCmd(t *testing.T, logFile, appendMode string, stdinBytes []byte) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	cmd.Flags().StringP("log-file", "l", "", "")
	cmd.Flags().BoolP("append", "a", true, "")
	if logFile != emptyValue {
		if err := cmd.Flags().Set("log-file", logFile); err != nil {
			t.Fatalf("failed to set log-file flag: %v", err)
		}
	}
	if appendMode != emptyValue {
		if err := cmd.Flags().Set("append", appendMode); err != nil {
			t.Fatalf("failed to set append flag: %v", err)
		}
	}
	cmd.SetContext(pkgctx.WithStdinReader(context.Background(), bytes.NewReader(stdinBytes)))
	return cmd
}

func defaultCallbackCompletionPayload(t *testing.T) []byte {
	t.Helper()
	payload := map[string]any{
		"job_id":                     "SCH-001",
		objects.FieldKeyCallbackType: callbackTypeCompletion,
		"success":                    true,
		"duration":                   1.0,
		objects.FieldKeyCommand:      "echo test",
	}
	return mustMarshalCallbackPayload(t, payload)
}

func mustMarshalCallbackPayload(t *testing.T, payload map[string]any) []byte {
	t.Helper()
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("failed to marshal payload: %v", err)
	}
	return payloadBytes
}

func handleCallbackCases(tmpDir string) []struct {
	name           string
	payload        map[string]any
	logFile        string
	wantErr        bool
	wantLogContent string
} {
	return []struct {
		name           string
		payload        map[string]any
		logFile        string
		wantErr        bool
		wantLogContent string
	}{
		{
			name: "completion callback with success",
			payload: map[string]any{
				"job_id":                     "SCH-001",
				objects.FieldKeyCallbackType: callbackTypeCompletion,
				"success":                    true,
				"duration":                   2.5,
				objects.FieldKeyCommand:      "echo test",
				"stdout":                     "test output",
				"exit_code":                  0,
			},
			wantLogContent: "Job: SCH-001 | Status: " + callbackStatusSuccess + " | Duration: 2.50s | Command: echo test",
		},
		{
			name: "error callback",
			payload: map[string]any{
				"job_id":                     "SCH-002",
				objects.FieldKeyCallbackType: callbackTypeError,
				"success":                    false,
				"duration":                   1.2,
				objects.FieldKeyCommand:      "false",
				"stderr":                     "command failed",
				"error":                      "exit status 1",
				"exit_code":                  1,
			},
			wantLogContent: "Job: SCH-002 | Status: " + callbackStatusError + " | Duration: 1.20s | Command: false",
		},
		{
			name: "status callback",
			payload: map[string]any{
				"job_id":                     "SCH-003",
				objects.FieldKeyCallbackType: callbackTypeStatus,
				objects.FieldKeyStatus:       objects.ObjectStatusStarted,
			},
			wantLogContent: "Job: SCH-003 | Type: " + callbackTypeStatus + " | Status: " + callbackStatusUnknown,
		},
		{
			name: "completion with custom log file",
			payload: map[string]any{
				"job_id":                     "SCH-004",
				objects.FieldKeyCallbackType: callbackTypeCompletion,
				"success":                    true,
				"duration":                   0.5,
				objects.FieldKeyCommand:      "echo hello",
				"stdout":                     "hello",
			},
			logFile:        filepath.Join(tmpDir, "custom.log"),
			wantLogContent: "Job: SCH-004 | Status: " + callbackStatusSuccess,
		},
	}
}

func TestHandleCallback(t *testing.T) {
	tmpDir, projectRoot := setupCallbackTestProjectRoot(t)
	cliCtx := cli.ContextForProjectRoot(projectRoot)

	for _, tt := range handleCallbackCases(tmpDir) {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newCallbackTestCmd(t, tt.logFile, "", mustMarshalCallbackPayload(t, tt.payload))
			err := handleCallback(cliCtx, cmd)
			if (err != nil) != tt.wantErr {
				t.Errorf("handleCallback() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr {
				return
			}
			logFile := tt.logFile
			if logFile == emptyValue {
				logFile = filepath.Join(projectRoot, paths.ProjectDataDir, paths.CallbackDir, callbackSystemAccountID+".log")
			}
			content, err := fileutil.ReadFile(logFile)
			if err != nil {
				t.Fatalf("failed to read log file %s: %v", logFile, err)
			}
			if !bytes.Contains(content, []byte(tt.wantLogContent)) {
				t.Errorf("log file content does not contain expected text.\nGot: %s\nWant: %s", string(content), tt.wantLogContent)
			}
		})
	}
}

func TestHandleCallback_InvalidJSON(t *testing.T) {
	_, projectRoot := setupCallbackTestProjectRoot(t)
	cmd := newCallbackTestCmd(t, "", "", []byte("invalid json"))
	if err := handleCallback(cli.ContextForProjectRoot(projectRoot), cmd); err == nil {
		t.Error("handleCallback() expected error for invalid JSON, got nil")
	}
}

func TestHandleCallback_MissingProjectRoot(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	cmd := newCallbackTestCmd(t, "", "", defaultCallbackCompletionPayload(t))
	if err := handleCallback(cli.ContextForProjectRoot(""), cmd); err != nil {
		t.Fatalf("handleCallback() returned unexpected error: %v", err)
	}
}

func runCallbackFileMode(t *testing.T, appendMode string) []byte {
	t.Helper()
	tmpDir, projectRoot := setupCallbackTestProjectRoot(t)
	logFile := filepath.Join(tmpDir, "test.log")
	if err := fileutil.WriteFile(logFile, []byte("initial content\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write initial content: %v", err)
	}
	cmd := newCallbackTestCmd(t, logFile, appendMode, defaultCallbackCompletionPayload(t))
	if err := handleCallback(cli.ContextForProjectRoot(projectRoot), cmd); err != nil {
		t.Fatalf("handleCallback() error = %v", err)
	}
	content, err := fileutil.ReadFile(logFile)
	if err != nil {
		t.Fatalf("failed to read log file: %v", err)
	}
	return content
}

func TestHandleCallback_AppendMode(t *testing.T) {
	content := runCallbackFileMode(t, "true")
	if !bytes.Contains(content, []byte("initial content")) {
		t.Error("log file append mode did not preserve initial content")
	}
	if !bytes.Contains(content, []byte("SCH-001")) {
		t.Error("log file append mode did not add new content")
	}
}

func TestHandleCallback_TruncateMode(t *testing.T) {
	content := runCallbackFileMode(t, "false")
	if bytes.Contains(content, []byte("initial content")) {
		t.Error("log file truncate mode did not remove initial content")
	}
	if !bytes.Contains(content, []byte("SCH-001")) {
		t.Error("log file truncate mode did not write new content")
	}
}
