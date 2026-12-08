package federation

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
)

type shortSigSigner struct {
	sig string
	pub string
}

func (s shortSigSigner) Sign(_ []byte) (string, error) { return s.sig, nil }
func (s shortSigSigner) PublicKey() string             { return s.pub }

type recordingSpine struct {
	published []infrastructure.Event
}

func (r *recordingSpine) Publish(_ context.Context, ev infrastructure.Event) error {
	r.published = append(r.published, ev)
	return nil
}
func (r *recordingSpine) Subscribe(_ context.Context, _ string, _ infrastructure.Handler) error {
	return nil
}
func (r *recordingSpine) Replay(_ context.Context, _ int64, _ infrastructure.Handler) error {
	return nil
}
func (r *recordingSpine) Close() error { return nil }

func TestShortPrefix_Bounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in     string
		maxLen int
		want   string
	}{
		{"", 8, ""},
		{"abc", 8, "abc"},
		{"12345678", 8, "12345678"},
		{"1234567890", 8, "12345678"},
		{"abc", 0, "abc"},
		{"abc", -1, "abc"},
	}
	for _, tc := range cases {
		if got := shortPrefix(tc.in, tc.maxLen); got != tc.want {
			t.Errorf("shortPrefix(%q, %d) = %q, want %q", tc.in, tc.maxLen, got, tc.want)
		}
	}
}

func TestFederatedQueryEngine_ShortKeyAndSignatureNeverPanic(t *testing.T) {
	t.Parallel()
	spine := &recordingSpine{}
	engine := NewFederatedQueryEngine("KER-LOCAL", spine, shortSigSigner{sig: "ab", pub: "pk"})
	engine.RegisterKernel("KER-PEER", "short")

	if got := engine.signPulse("hello"); got != "signed:ab" {
		t.Fatalf("signPulse with short signature = %q, want signed:ab", got)
	}

	// Empty public_key and <8-byte public_key must reject cleanly without slice-bounds panic.
	for _, badPub := range []string{"", "x", "1234567"} {
		err := engine.HandleQueryRequest(context.Background(), infrastructure.Event{
			ObjectID: "QRY-SHORT-KEY",
			Kind:     "federated_query",
			Op:       "request",
			Payload: map[string]any{
				"id":         "QRY-SHORT-KEY",
				"source_id":  "KER-PEER",
				"kind":       "goal",
				"query":      "status",
				"public_key": badPub,
				"signature":  "bad",
			},
		})
		if err != nil {
			t.Fatalf("HandleQueryRequest(public_key=%q) returned unexpected error: %v", badPub, err)
		}
	}

	if len(spine.published) != 0 {
		t.Fatalf("expected 0 published responses for identity-mismatched requests, got %d", len(spine.published))
	}
}
