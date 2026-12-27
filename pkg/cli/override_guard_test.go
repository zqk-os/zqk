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
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// swapOverrideStdin clears the CI and indirect-execution markers and points os.Stdin at in;
// cleanup restores os.Stdin and closes closers in order.
func swapOverrideStdin(t *testing.T, in *os.File, closers ...*os.File) {
	t.Helper()
	t.Setenv(zqkenv.EnvCI().Name(), "")
	t.Setenv(zqkenv.ExecSource().Name(), "")
	origIn := os.Stdin
	os.Stdin = in
	t.Cleanup(func() {
		os.Stdin = origIn
		for _, f := range closers {
			closeOverrideFile(t, f)
		}
	})
}

func useNonTTYStdin(t *testing.T) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdin: %v", err)
	}
	swapOverrideStdin(t, r, w, r)
}

// useOverridePTYStdin points os.Stdin at a PTY slave and returns the master for input.
func useOverridePTYStdin(t *testing.T) *os.File {
	t.Helper()
	master, slave := openOverridePTY(t)
	swapOverrideStdin(t, slave, slave, master)
	return master
}

func newOverrideCommand() (*cobra.Command, *bytes.Buffer) {
	cmd := NewCommandBuilder("guard-override").Build()
	errOut := &bytes.Buffer{}
	cmd.SetErr(errOut)
	return cmd, errOut
}

func lifecycleOverrideRequest() OverrideRequest {
	return OverrideRequest{
		TargetID: "BLI-9", TargetKind: objects.KindBacklogItem, Guard: "manual status update guard",
		Fields: []string{objects.FieldKeyStatus}, Lifecycle: true, ReasonCode: preconditionLongReason,
	}
}

func provenanceOverrideRequest() OverrideRequest {
	return OverrideRequest{
		TargetID: "REQ-9", TargetKind: objects.KindRequirement, Guard: "system provenance field guard",
		Fields: []string{objects.FieldKeyCreatedAt}, ReasonCode: preconditionLongReason,
	}
}

func TestEnforceGuardOverride_NonTTYRecordsDebtAndRefuses(t *testing.T) {
	cases := []struct {
		name       string
		req        OverrideRequest
		lifecycle  bool
		backlogRef string
	}{
		{name: "lifecycle_field", req: lifecycleOverrideRequest(), lifecycle: true, backlogRef: "BLI-9"},
		{name: "non_lifecycle_field", req: provenanceOverrideRequest()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useNonTTYStdin(t)
			cmd, errOut := newOverrideCommand()
			store := &recordingOverrideStorage{debtID: "TDE-7"}

			err := EnforceGuardOverride(cmd, context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, store, tc.req)

			var blocked *OverrideBlockedError
			if !errors.As(err, &blocked) || blocked.DebtID != "TDE-7" {
				t.Fatalf("want *OverrideBlockedError with debt TDE-7, got %T: %v", err, err)
			}
			msg := err.Error()
			if strings.Contains(msg, "lifecycle") != tc.lifecycle {
				t.Fatalf("refusal must name lifecycle only for lifecycle fields (lifecycle=%v): %s", tc.lifecycle, msg)
			}
			for _, want := range []string{"TDE-7", "not applied", tc.req.Fields[0]} {
				if !strings.Contains(msg, want) {
					t.Fatalf("refusal %q must mention %q", msg, want)
				}
			}
			if !strings.Contains(errOut.String(), "TDE-7") {
				t.Fatalf("debt ID must be printed, stderr: %q", errOut.String())
			}
			debtText := objects.GetString(store.lastObj, objects.FieldKeyTitle) + " " + objects.GetString(store.lastObj, objects.FieldKeyDescription)
			for _, want := range []string{tc.req.TargetID, tc.req.Fields[0], tc.req.Guard, tc.req.ReasonCode} {
				if !strings.Contains(debtText, want) {
					t.Fatalf("debt must name %q: %q", want, debtText)
				}
			}
			if objects.GetString(store.lastObj, objects.FieldKeyKind) != objects.KindTechnicalDebt {
				t.Fatalf("debt kind = %v", store.lastObj[objects.FieldKeyKind])
			}
			if got := objects.GetString(store.lastObj, objects.FieldKeyBacklogRef); got != tc.backlogRef {
				t.Fatalf("backlog_ref = %q, want %q", got, tc.backlogRef)
			}
		})
	}
}

func TestEnforceGuardOverride_NonTTYRefusesWhenDebtCannotBeRecorded(t *testing.T) {
	cases := []struct {
		name  string
		store OverrideStorage
		want  string
	}{
		{name: "store_error", store: &recordingOverrideStorage{err: errors.New("storage offline")}, want: "storage offline"},
		{name: "nil_store", store: nil, want: "override storage is nil"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useNonTTYStdin(t)
			err := EnforceGuardOverride(nil, context.Background(), nil, tc.store, provenanceOverrideRequest())
			var blocked *OverrideBlockedError
			if !errors.As(err, &blocked) || blocked.DebtID != "" {
				t.Fatalf("want *OverrideBlockedError without debt ID, got %T: %v", err, err)
			}
			if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "not applied") {
				t.Fatalf("refusal %q must report %q and that nothing was applied", err, tc.want)
			}
		})
	}
}

func TestGuardOverride_InvalidReasonRefusedWithoutDebt(t *testing.T) {
	cases := []struct {
		name   string
		ci     string
		source string
		reason string
		want   string
	}{
		{name: "missing_reason", reason: "", want: "--reason-code must be a descriptive justification"},
		{name: "short_reason", reason: "short reason", want: "--reason-code must be a descriptive justification"},
		{name: "too_few_words", reason: "averyveryverylongsinglewordreasonwithnospaces", want: "minimum 5 words"},
		{name: "ci_environment", ci: "true", reason: preconditionLongReason, want: "blocked in CI"},
		{name: "tray_indirect_execution", source: "tray", reason: preconditionLongReason, want: "Tray"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useNonTTYStdin(t)
			t.Setenv(zqkenv.EnvCI().Name(), tc.ci)
			t.Setenv(zqkenv.ExecSource().Name(), tc.source)
			req := provenanceOverrideRequest()
			req.ReasonCode = tc.reason
			store := &recordingOverrideStorage{debtID: "TDE-NEVER"}

			enforceErr := EnforceGuardOverride(nil, context.Background(), nil, store, req)
			previewErr := PreviewGuardOverride(req)

			if enforceErr == nil || !strings.Contains(enforceErr.Error(), tc.want) {
				t.Fatalf("enforce must refuse with %q, got %v", tc.want, enforceErr)
			}
			if previewErr == nil || previewErr.Error() != enforceErr.Error() {
				t.Fatalf("preview must match enforce:\npreview: %v\nenforce: %v", previewErr, enforceErr)
			}
			if store.lastObj != nil {
				t.Fatal("invalid reason must not record technical debt")
			}
		})
	}
}

func TestEnforceGuardOverride_TTYConfirmedRecordsDebtAndAllows(t *testing.T) {
	master := useOverridePTYStdin(t)
	req := provenanceOverrideRequest()
	if err := PreviewGuardOverride(req); err != nil {
		t.Fatalf("TTY preview with a valid reason must pass: %v", err)
	}
	if _, err := master.Write([]byte(OverrideConfirmationPhrase + "\n")); err != nil {
		t.Fatalf("write pty confirmation: %v", err)
	}
	cmd, errOut := newOverrideCommand()
	store := &recordingOverrideStorage{debtID: "TDE-8"}

	if err := EnforceGuardOverride(cmd, context.Background(), nil, store, req); err != nil {
		t.Fatalf("confirmed TTY override must be allowed: %v", err)
	}
	description := objects.GetString(store.lastObj, objects.FieldKeyDescription)
	for _, want := range []string{req.TargetID, req.Guard, objects.FieldKeyCreatedAt, req.ReasonCode} {
		if !strings.Contains(description, want) {
			t.Fatalf("debt description must name %q: %q", want, description)
		}
	}
	if !strings.Contains(errOut.String(), "TDE-8") {
		t.Fatalf("debt ID must be printed, stderr: %q", errOut.String())
	}
}

func TestPreviewGuardOverride_NonTTYNamesOutcomeWithoutRecording(t *testing.T) {
	cases := []struct {
		name      string
		req       OverrideRequest
		lifecycle bool
	}{
		{name: "lifecycle_field", req: lifecycleOverrideRequest(), lifecycle: true},
		{name: "non_lifecycle_field", req: provenanceOverrideRequest()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useNonTTYStdin(t)
			err := PreviewGuardOverride(tc.req)
			if err == nil {
				t.Fatal("dry-run preview must refuse a non-TTY override")
			}
			if strings.Contains(err.Error(), "lifecycle") != tc.lifecycle {
				t.Fatalf("preview must name lifecycle only for lifecycle fields (lifecycle=%v): %s", tc.lifecycle, err)
			}
			if !strings.Contains(err.Error(), "no technical debt was recorded") {
				t.Fatalf("preview must say nothing was recorded: %s", err)
			}
		})
	}
}
