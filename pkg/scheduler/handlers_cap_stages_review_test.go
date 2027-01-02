package scheduler

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestExecuteReviewStage_SystemCheckExitCodes_Issue3851(t *testing.T) {
	cases := []struct {
		name               string
		checkExitCode      int
		checkOutput        string
		wantErr            bool
		wantErrSubstr      string
		wantSystemCheckOK  bool
		wantWarningsFlag   bool
		wantDetailContains string
	}{
		{
			name:              "exit_0_passes",
			checkExitCode:     0,
			checkOutput:       `{"public_blockers":0,"warnings":0}`,
			wantErr:           false,
			wantSystemCheckOK: true,
			wantWarningsFlag:  false,
		},
		{
			name:               "exit_3_warnings_only_passes",
			checkExitCode:      3,
			checkOutput:        `{"public_blockers":0,"warnings":2,"summary":{"warnings":2}}`,
			wantErr:            false,
			wantSystemCheckOK:  true,
			wantWarningsFlag:   true,
			wantDetailContains: `"warnings":2`,
		},
		{
			name:               "exit_1_fails",
			checkExitCode:      1,
			checkOutput:        `{"error":"blocking failure"}`,
			wantErr:            true,
			wantErrSubstr:      "system check: exit status 1",
			wantSystemCheckOK:  false,
			wantWarningsFlag:   false,
			wantDetailContains: "blocking failure",
		},
		{
			name:               "exit_2_fails",
			checkExitCode:      2,
			checkOutput:        `{"error":"critical failure"}`,
			wantErr:            true,
			wantErrSubstr:      "system check: exit status 2",
			wantSystemCheckOK:  false,
			wantWarningsFlag:   false,
			wantDetailContains: "critical failure",
		},
		{
			name:               "exit_3_with_public_blockers_still_fails",
			checkExitCode:      3,
			checkOutput:        `{"public_blockers":1,"warnings":2}`,
			wantErr:            true,
			wantErrSubstr:      "system check public blockers: 1",
			wantSystemCheckOK:  false,
			wantWarningsFlag:   true,
			wantDetailContains: `"public_blockers":1`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			tmpDir := t.TempDir()
			sp, err := storagepkg.NewFileObjectStorageForTest(tmpDir)
			if err != nil {
				t.Fatalf("failed to create storage: %v", err)
			}
			testkit.RegisterTempProjectTeardown(t, tmpDir, sp)
			t.Cleanup(func() { _ = sp.Shutdown(ctx) })

			exePath := filepath.Join(tmpDir, "fake-zqk.sh")
			script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "system" ] && [ "$2" = "check" ]; then
  printf '%%s\n' '%s'
  exit %d
fi
if [ "$1" = "scheduler" ] && [ "$2" = "health-check" ]; then
  echo '{"status":"healthy"}'
  exit 0
fi
exit 0
`, tc.checkOutput, tc.checkExitCode)
			if err := fileutil.WriteDurableExecutableFile(exePath, []byte(script)); err != nil {
				t.Fatalf("failed to write fake executable: %v", err)
			}

			h := &CapOrchestratorHandler{
				storage:     sp,
				logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
				projectRoot: tmpDir,
			}

			err = h.executeReviewStage(ctx, exePath)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if tc.wantErrSubstr != "" && !strings.Contains(err.Error(), tc.wantErrSubstr) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErrSubstr)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			raw, readErr := h.readStateFile(capReviewResultFile)
			if readErr != nil {
				t.Fatalf("failed to read %s: %v", capReviewResultFile, readErr)
			}
			result, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("review result type = %T, want map[string]any", raw)
			}
			if gotOK, _ := result["system_check"].(bool); gotOK != tc.wantSystemCheckOK {
				t.Errorf("system_check = %v, want %v (result=%+v)", gotOK, tc.wantSystemCheckOK, result)
			}
			if gotWarn, _ := result["system_check_warnings"].(bool); gotWarn != tc.wantWarningsFlag {
				t.Errorf("system_check_warnings = %v, want %v", gotWarn, tc.wantWarningsFlag)
			}
			if tc.wantDetailContains != "" {
				detail, _ := result["system_check_detail"].(string)
				if !strings.Contains(detail, tc.wantDetailContains) {
					t.Errorf("system_check_detail = %q, want substring %q", detail, tc.wantDetailContains)
				}
			}
		})
	}
}
