package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// InboxAdapter writes into Gemini Antigravity CLI's per-conversation
// ".system_generated/messages" inbox. This is not kernel-native delivery.
type InboxAdapter struct {
	TranscriptPath string
}

// Vendor implements adapters.MessageDelivery.
func (a *InboxAdapter) Vendor() string { return VendorID }

// Deliver implements adapters.MessageDelivery using Antigravity's inbox JSON
// schema (id/recipient/sender/priority/timestamp/content/renderDetails).
func (a *InboxAdapter) Deliver(ctx context.Context, message string, msgID string, renderDetails map[string]string) error {
	if a == nil {
		return fmt.Errorf("antigravity: inbox adapter is nil")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	trimmedID := strings.TrimSpace(msgID)
	if trimmedID == "" || trimmedID == "." || trimmedID == ".." || strings.ContainsAny(trimmedID, `/\`) {
		return fmt.Errorf("antigravity: invalid message id %q", msgID)
	}
	convRoot, err := ConversationRootFromTranscript(a.TranscriptPath)
	if err != nil {
		return err
	}

	// Field names and MESSAGE_PRIORITY_HIGH are Antigravity inbox protocol, not kernel objects.
	payload := map[string]any{
		"id":            trimmedID,
		"recipient":     ConversationID(convRoot),
		"sender":        "ZQK-Chat-Responder",
		"priority":      "MESSAGE_PRIORITY_HIGH",
		"timestamp":     time.Now().UTC().Format(time.RFC3339Nano),
		"content":       message,
		"renderDetails": renderDetails,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	undelivered := undeliveredInboxDir(convRoot)
	if err := fileutil.EnsureDir(undelivered); err != nil {
		return err
	}

	messagesDir := filepath.Dir(undelivered)
	msgJSONPath, err := safepath.JoinUnderRoot(messagesDir, trimmedID+".json")
	if err != nil {
		return fmt.Errorf("antigravity: message path escapes inbox: %w", err)
	}
	markerPath, err := safepath.JoinUnderRoot(undelivered, trimmedID)
	if err != nil {
		return fmt.Errorf("antigravity: marker path escapes undelivered inbox: %w", err)
	}
	if err := fileutil.WriteFileAtomic(msgJSONPath, b, paths.FilePerm600); err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(markerPath, []byte(""), paths.FilePerm600)
}
