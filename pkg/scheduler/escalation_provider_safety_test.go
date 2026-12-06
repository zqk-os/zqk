package scheduler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebhookEscalationProvider_RejectsNonHTTPURLAndSortsContext(t *testing.T) {
	t.Parallel()

	for _, badURL := range []string{"file:///etc/passwd", "ftp://example.com/hook", "not-a-url", "https://"} {
		p := &WebhookEscalationProvider{WebhookURL: badURL}
		err := p.Escalate(context.Background(), EscalationNotice{Title: "bad"})
		assert.Error(t, err, "expected error for webhook URL %q", badURL)
	}

	var receivedText string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var payload map[string]string
		require.NoError(t, json.Unmarshal(body, &payload))
		receivedText = payload["text"]
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	p := &WebhookEscalationProvider{WebhookURL: ts.URL}
	notice := EscalationNotice{
		Title: "Order Check",
		Context: map[string]any{
			"z_key": 1,
			"a_key": 2,
			"m_key": 3,
		},
	}
	require.NoError(t, p.Escalate(context.Background(), notice))

	idxA := strings.Index(receivedText, "`a_key`")
	idxM := strings.Index(receivedText, "`m_key`")
	idxZ := strings.Index(receivedText, "`z_key`")
	require.Greater(t, idxA, -1)
	assert.Less(t, idxA, idxM)
	assert.Less(t, idxM, idxZ)
}

func TestEscalationNotice_BuildPromptSortsContextKeys(t *testing.T) {
	t.Parallel()
	n := &EscalationNotice{
		Title: "Prompt Order",
		Context: map[string]any{
			"zebra": 1,
			"alpha": 2,
			"mid":   3,
		},
	}
	prompt := n.buildPrompt()
	idxA := strings.Index(prompt, "  alpha: 2")
	idxM := strings.Index(prompt, "  mid: 3")
	idxZ := strings.Index(prompt, "  zebra: 1")
	require.Greater(t, idxA, -1)
	assert.Less(t, idxA, idxM)
	assert.Less(t, idxM, idxZ)
}

func TestCommandEscalationProvider_RejectsEmptyCommand(t *testing.T) {
	t.Parallel()
	p := &CommandEscalationProvider{Command: "   "}
	err := p.Escalate(context.Background(), EscalationNotice{Title: "empty"})
	assert.Error(t, err)
}
