package scheduler

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestRunObjectValidationCommand_Success(t *testing.T) {
	t.Parallel()
	if err := runObjectValidationCommand(context.Background(), "/bin/sh", []string{"-c", "exit 0"}, nil, t.TempDir()); err != nil {
		t.Fatalf("runObjectValidationCommand() error = %v, want nil", err)
	}
}

func TestRunObjectValidationCommand_IncludesStderrOnFailure(t *testing.T) {
	t.Parallel()
	err := runObjectValidationCommand(
		context.Background(),
		"/bin/sh",
		[]string{"-c", "echo 'unauthorized: invalid API key' >&2; exit 1"},
		nil,
		t.TempDir(),
	)
	if err == nil {
		t.Fatal("runObjectValidationCommand() error = nil, want non-nil")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("error = %v, want wrapped *exec.ExitError", err)
	}
	if !strings.Contains(err.Error(), "unauthorized: invalid API key") {
		t.Fatalf("error = %q, want stderr diagnostic included", err.Error())
	}
}

func TestRunObjectValidationCommand_BoundsStderrToTail(t *testing.T) {
	t.Parallel()
	prefix := "TRUNCATED-PREFIX-" + strings.Repeat("x", maxObjectValidationStderrBytes+200)
	suffix := "TAIL-DIAGNOSTIC"
	script := "printf '%s%s' '" + prefix + "' '" + suffix + "' >&2; exit 1"

	err := runObjectValidationCommand(
		context.Background(),
		"/bin/sh",
		[]string{"-c", script},
		nil,
		t.TempDir(),
	)
	if err == nil {
		t.Fatal("runObjectValidationCommand() error = nil, want non-nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, suffix) {
		t.Fatalf("error = %q, want tail diagnostic %q", msg, suffix)
	}
	if strings.Contains(msg, "TRUNCATED-PREFIX-") {
		t.Fatalf("error = %q, expected leading stderr beyond %d bytes to be truncated", msg, maxObjectValidationStderrBytes)
	}
	_, stderrPart, ok := strings.Cut(msg, "stderr: ")
	if !ok {
		t.Fatalf("error = %q, expected 'stderr: ' section", msg)
	}
	if len(stderrPart) > maxObjectValidationStderrBytes {
		t.Fatalf("stderr length = %d, want <= %d", len(stderrPart), maxObjectValidationStderrBytes)
	}
}

func TestRunObjectValidationCommand_SilentFailureOmitsStderrLabel(t *testing.T) {
	t.Parallel()
	err := runObjectValidationCommand(
		context.Background(),
		"/bin/sh",
		[]string{"-c", "exit 1"},
		nil,
		t.TempDir(),
	)
	if err == nil {
		t.Fatal("runObjectValidationCommand() error = nil, want non-nil")
	}
	if strings.Contains(err.Error(), "stderr:") {
		t.Fatalf("error = %q, should not include stderr label when stderr is empty", err.Error())
	}
}
