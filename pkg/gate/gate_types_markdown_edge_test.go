package gate

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestApprovalRequest_ToMapAndFromMapEdges(t *testing.T) {
	t.Parallel()

	req := &ApprovalRequest{
		ID:          "APR-edge-1",
		Type:        "release",
		Target:      "v0.11.11",
		Payload:     `{"version":"v0.11.11"}`,
		PayloadHash: "sha256:abc123",
		Hash:        "sha256:abc123",
		Status:      StatusRejected,
		CreatedAt:   "2026-12-05T19:00:00Z",
		CreatedBy:   "tpm",
		Reviewer:    "operator",
		ReviewedAt:  "2026-12-05T19:05:00Z",
		Reason:      "hold for final check",
	}

	m := req.ToMap()
	assert.Equal(t, "Gate Approval Request: release -> v0.11.11", m[objects.FieldKeyTitle])
	assert.Equal(t, "operator", m["reviewer"])
	assert.Equal(t, "2026-12-05T19:05:00Z", m["reviewed_at"])
	assert.Equal(t, "hold for final check", m["reason"])

	// Type mismatch triggers json.Unmarshal failure branch.
	_, err := FromMap(map[string]any{
		objects.FieldKeyID: 12345,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to unmarshal ApprovalRequest")
}

func TestFormatApprovalsMarkdown_SkipsNilEntries(t *testing.T) {
	t.Parallel()

	req := &ApprovalRequest{
		ID:        "APR-md-1",
		Type:      "deploy",
		Target:    "prod",
		Status:    StatusApproved,
		CreatedAt: "2026-12-05T19:10:00Z",
	}
	md := FormatApprovalsMarkdown([]*ApprovalRequest{nil, req})
	assert.Contains(t, md, "`APR-md-1`")
	assert.Equal(t, 1, strings.Count(md, "`APR-md-1`"))
}
