package agentprompt

import (
	"context"
	"errors"
	"fmt"
)

// ErrSkillSealVerificationInterrupted reports that skill seal verification stopped because the
// command context ended (idle watchdog, command timeout, or signal), not because a seal mismatched.
var ErrSkillSealVerificationInterrupted = errors.New("skill seal verification interrupted before completion")

// wrapSkillSealError keeps seal mismatches fail-closed while naming the context cause when the
// command was cancelled mid-verification, so callers do not report a cancellation as tampering.
func wrapSkillSealError(ctx context.Context, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return fmt.Errorf("%w (cause: %v; raise --timeout or idle_shutdown_duration in command_timeouts.yaml): %w",
			ErrSkillSealVerificationInterrupted, context.Cause(ctx), err)
	}
	return fmt.Errorf("skill seal verification failed (fail-closed): %w", err)
}
