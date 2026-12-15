package bridge

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func signSlackAction(secret, ts string, body []byte) map[string]string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("v0:" + ts + ":"))
	_, _ = mac.Write(body)
	return map[string]string{
		HeaderSlackTimestamp: ts,
		HeaderSlackSignature: "v0=" + hex.EncodeToString(mac.Sum(nil)),
	}
}

func signTeamsAction(secretBase64 string, body []byte) map[string]string {
	secretBytes, err := base64.StdEncoding.DecodeString(secretBase64)
	if err != nil {
		panic(err)
	}
	mac := hmac.New(sha256.New, secretBytes)
	_, _ = mac.Write(body)
	return map[string]string{
		HeaderTeamsAuthorization: "HMAC " + base64.StdEncoding.EncodeToString(mac.Sum(nil)),
	}
}

func signDiscordAction(priv ed25519.PrivateKey, ts string, body []byte) map[string]string {
	msg := append([]byte(ts), body...)
	sig := ed25519.Sign(priv, msg)
	return map[string]string{
		HeaderDiscordTimestamp: ts,
		HeaderDiscordSignature: hex.EncodeToString(sig),
	}
}

func TestSlackActionParser_RawAndFormEncoded(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := strconv.FormatInt(now.Unix(), 10)
	secret := "slack-test-signing-secret"
	verifier := NewSlackSignatureVerifier(secret, ReplayWindowValidator{
		Window: 5 * time.Minute,
		Now:    func() time.Time { return now },
	})
	parser := NewSlackActionParser(verifier)

	rawJSON := []byte(`{
		"type": "block_actions",
		"trigger_id": "trig-101",
		"user": {"id": "U-ALICE", "username": "alice"},
		"channel": {"id": "C-OPS"},
		"container": {"message_ts": "1700000.111", "thread_ts": "1700000.001", "channel_id": "C-OPS"},
		"actions": [{"action_id": "approve:APR-101", "block_id": "blk-1", "value": "APR-101", "action_ts": "1700000.222"}]
	}`)

	headers := signSlackAction(secret, ts, rawJSON)
	act, err := parser.ParseAction(context.Background(), headers, rawJSON)
	if err != nil {
		t.Fatalf("ParseAction(raw JSON) unexpected error: %v", err)
	}
	if act.Channel != ChannelSlack || act.Decision != ActionApprove || act.ApprovalID != "APR-101" {
		t.Fatalf("unexpected parsed action: %+v", act)
	}
	if act.ActorID != "U-ALICE" || act.TriggerID != "trig-101" || act.MessageRef != "1700000.111" || act.ThreadID != "1700000.001" {
		t.Fatalf("unexpected metadata/refs: %+v", act)
	}
	if act.ActionID != "approve:APR-101:1700000.222" {
		t.Fatalf("unexpected action_id: %q", act.ActionID)
	}
	if act.Metadata[metaKeySlackBlockID] != "blk-1" || act.Metadata[metaKeySlackChannelID] != "C-OPS" {
		t.Fatalf("unexpected metadata: %+v", act.Metadata)
	}

	// Form-encoded payload=<json> with action_id="reject" and value="APR-202"
	formJSON := `{"type":"block_actions","user":{"id":"U-BOB"},"message":{"ts":"1700000.333","thread_ts":"1700000.300"},"actions":[{"action_id":"reject","value":"APR-202"}]}`
	formBody := []byte(url.Values{"payload": {formJSON}}.Encode())
	formHeaders := signSlackAction(secret, ts, formBody)
	formHeaders["Content-Type"] = "application/x-www-form-urlencoded; charset=utf-8"

	act2, err := parser.ParseAction(context.Background(), formHeaders, formBody)
	if err != nil {
		t.Fatalf("ParseAction(form) unexpected error: %v", err)
	}
	if act2.Decision != ActionReject || act2.ApprovalID != "APR-202" || act2.ActionID != "reject:APR-202" {
		t.Fatalf("unexpected form action: %+v", act2)
	}
	if act2.MessageRef != "1700000.333" || act2.ThreadID != "1700000.300" {
		t.Fatalf("unexpected message/thread refs: %+v", act2)
	}
}

func TestSlackActionParser_NegativeBoundaries(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := strconv.FormatInt(now.Unix(), 10)
	secret := "slack-test-secret"
	verifier := NewSlackSignatureVerifier(secret, ReplayWindowValidator{
		Window: 5 * time.Minute,
		Now:    func() time.Time { return now },
	})
	signedParser := NewSlackActionParser(verifier)
	plainParser := NewSlackActionParser()

	// Forged signature fails closed with ErrInvalidSignature
	body := []byte(`{"type":"block_actions","user":{"id":"U1"},"actions":[{"action_id":"approve:APR-1"}]}`)
	_, err := signedParser.ParseAction(context.Background(), map[string]string{
		HeaderSlackTimestamp: ts,
		HeaderSlackSignature: "v0=deadbeef",
	}, body)
	if !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Canceled context
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := plainParser.ParseAction(canceledCtx, nil, body); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	cases := []struct {
		name    string
		headers map[string]string
		body    []byte
	}{
		{"empty body", nil, []byte("   ")},
		{"oversized body", nil, make([]byte, maxBridgePayloadBytes+1)},
		{"invalid json", nil, []byte("{bad json")},
		{"missing form payload", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("foo=bar")},
		{"bad form encoding", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("payload=%ZZ")},
		{"unsupported type", nil, []byte(`{"type":"view_submission","user":{"id":"U1"},"actions":[{"action_id":"approve:APR-1"}]}`)},
		{"empty actions", nil, []byte(`{"type":"block_actions","user":{"id":"U1"},"actions":[]}`)},
		{"missing user", nil, []byte(`{"type":"block_actions","actions":[{"action_id":"approve:APR-1"}]}`)},
		{"unknown decision", nil, []byte(`{"type":"block_actions","user":{"id":"U1"},"actions":[{"action_id":"noop:APR-1"}]}`)},
		{"missing approval id", nil, []byte(`{"type":"block_actions","user":{"id":"U1"},"actions":[{"action_id":"approve"}]}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := plainParser.ParseAction(context.Background(), tc.headers, tc.body); !errors.Is(err, ErrInvalidAction) {
				t.Fatalf("expected ErrInvalidAction, got %v", err)
			}
		})
	}
}

func TestTeamsActionParser_ValidAndNegative(t *testing.T) {
	secretB64 := base64.StdEncoding.EncodeToString([]byte("teams-hmac-secret-material-32bytes"))
	verifier := NewTeamsSignatureVerifier(secretB64)
	parser := NewTeamsActionParser(verifier)

	// Valid Teams Bot Framework Action.Submit in "value"
	body := []byte(`{
		"type": "message",
		"id": "teams-act-1",
		"replyToId": "teams-msg-99",
		"from": {"id": "29:alice", "aadObjectId": "aad-1", "name": "Alice"},
		"conversation": {"id": "19:conv@thread.tacv2"},
		"value": {"decision": "approve", "approval_id": "APR-301", "trigger_id": "t-301"}
	}`)
	headers := signTeamsAction(secretB64, body)
	act, err := parser.ParseAction(context.Background(), headers, body)
	if err != nil {
		t.Fatalf("ParseAction(teams value) unexpected error: %v", err)
	}
	if act.Channel != ChannelTeams || act.Decision != ActionApprove || act.ApprovalID != "APR-301" {
		t.Fatalf("unexpected teams action: %+v", act)
	}
	if act.ActorID != "29:alice" || act.ActionID != "teams-act-1" || act.MessageRef != "teams-msg-99" || act.ThreadID != "19:conv@thread.tacv2" {
		t.Fatalf("unexpected teams refs: %+v", act)
	}
	if act.TriggerID != "t-301" {
		t.Fatalf("unexpected trigger_id: %q", act.TriggerID)
	}

	// Valid Teams Adaptive Card submit in "data" with action_id="reject:APR-302" and no top-level id
	plainParser := NewTeamsActionParser()
	dataBody := []byte(`{
		"from": {"aadObjectId": "aad-bob"},
		"data": {"action_id": "reject:APR-302"}
	}`)
	act2, err := plainParser.ParseAction(context.Background(), nil, dataBody)
	if err != nil {
		t.Fatalf("ParseAction(teams data) unexpected error: %v", err)
	}
	if act2.Decision != ActionReject || act2.ApprovalID != "APR-302" || act2.ActorID != "aad-bob" || act2.ActionID != "reject:APR-302" {
		t.Fatalf("unexpected teams data action: %+v", act2)
	}

	// Forged signature fails closed
	_, err = parser.ParseAction(context.Background(), map[string]string{
		HeaderTeamsAuthorization: "HMAC " + base64.StdEncoding.EncodeToString([]byte("wrong")),
	}, body)
	if !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Negative malformed cases
	badCases := [][]byte{
		[]byte("{invalid"),
		[]byte(`{"from":{"id":"u1"}}`),
		[]byte(`{"value":{"decision":"approve","approval_id":"APR-1"}}`),
		[]byte(`{"from":{"id":"u1"},"value":{"decision":"unknown","approval_id":"APR-1"}}`),
		[]byte(`{"from":{"id":"u1"},"value":{"decision":"approve"}}`),
	}
	for i, bc := range badCases {
		if _, err := plainParser.ParseAction(context.Background(), nil, bc); !errors.Is(err, ErrInvalidAction) {
			t.Fatalf("case %d: expected ErrInvalidAction, got %v", i, err)
		}
	}
}

func TestDiscordActionParser_ValidAndNegative(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ts := strconv.FormatInt(now.Unix(), 10)
	verifier := NewDiscordSignatureVerifier(hex.EncodeToString(pub), ReplayWindowValidator{
		Window: 5 * time.Minute,
		Now:    func() time.Time { return now },
	})
	parser := NewDiscordActionParser(verifier)

	body := []byte(`{
		"type": 3,
		"id": "disc-int-501",
		"channel_id": "ch-501",
		"guild_id": "guild-501",
		"member": {"user": {"id": "discord-alice", "username": "alice"}},
		"message": {"id": "disc-msg-501", "content": "Approve deploy?"},
		"data": {"component_type": 2, "custom_id": "approve:APR-501"}
	}`)
	headers := signDiscordAction(priv, ts, body)
	act, err := parser.ParseAction(context.Background(), headers, body)
	if err != nil {
		t.Fatalf("ParseAction(discord) unexpected error: %v", err)
	}
	if act.Channel != ChannelDiscord || act.Decision != ActionApprove || act.ApprovalID != "APR-501" {
		t.Fatalf("unexpected discord action: %+v", act)
	}
	if act.ActorID != "discord-alice" || act.ActionID != "disc-int-501" || act.MessageRef != "disc-msg-501" || act.ThreadID != "ch-501" {
		t.Fatalf("unexpected discord refs: %+v", act)
	}
	if act.Metadata[MetaKeyDiscordCustomID] != "approve:APR-501" || act.Metadata[MetaKeyDiscordGuildID] != "guild-501" {
		t.Fatalf("unexpected discord metadata: %+v", act.Metadata)
	}

	// Forged Ed25519 signature fails closed
	_, err = parser.ParseAction(context.Background(), map[string]string{
		HeaderDiscordTimestamp: ts,
		HeaderDiscordSignature: strings.Repeat("00", ed25519.SignatureSize),
	}, body)
	if !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Negative malformed cases
	plain := NewDiscordActionParser()
	badCases := [][]byte{
		[]byte("{invalid"),
		[]byte(`{"type":1,"id":"1"}`),
		[]byte(`{"type":3,"id":"1","member":{"user":{"id":"u1"}}}`),
		[]byte(`{"type":3,"id":"1","data":{"custom_id":"approve:APR-1"}}`),
		[]byte(`{"type":3,"id":"1","member":{"user":{"id":"u1"}},"data":{"custom_id":"noop:APR-1"}}`),
		[]byte(`{"type":3,"id":"1","member":{"user":{"id":"u1"}},"data":{"custom_id":"reject"}}`),
	}
	for i, bc := range badCases {
		if _, err := plain.ParseAction(context.Background(), nil, bc); !errors.Is(err, ErrInvalidAction) {
			t.Fatalf("case %d: expected ErrInvalidAction, got %v", i, err)
		}
	}
}

func TestActionParserRegistry_DefaultAndEdgeCases(t *testing.T) {
	reg := DefaultActionParserRegistry()
	channels := reg.Channels()
	if len(channels) != 3 || channels[0] != ChannelDiscord || channels[1] != ChannelSlack || channels[2] != ChannelTeams {
		t.Fatalf("unexpected default channels: %v", channels)
	}
	for _, ch := range []Channel{ChannelSlack, ChannelTeams, ChannelDiscord} {
		p, err := reg.Lookup(ch)
		if err != nil || p == nil {
			t.Fatalf("expected parser for %q, got p=%v err=%v", ch, p, err)
		}
	}
	m := reg.Map()
	if len(m) != 3 {
		t.Fatalf("expected 3 parsers in Map(), got %d", len(m))
	}

	// Lookup unknown / empty
	if _, err := reg.Lookup("unknown"); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for unknown channel, got %v", err)
	}
	if _, err := reg.Lookup(""); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for empty channel, got %v", err)
	}

	// Register validation
	if err := reg.Register("", NewSlackActionParser()); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for empty register channel, got %v", err)
	}
	if err := reg.Register(ChannelSlack, nil); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction for nil parser, got %v", err)
	}

	// Nil registry safety
	var nilReg *ActionParserRegistry
	if err := nilReg.Register(ChannelSlack, NewSlackActionParser()); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction on nil registry Register, got %v", err)
	}
	if _, err := nilReg.Lookup(ChannelSlack); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction on nil registry Lookup, got %v", err)
	}
	if nilReg.Channels() != nil || nilReg.Map() != nil {
		t.Fatalf("expected nil from nil registry Channels/Map")
	}
}

func TestSecurityGate_VerifySignature(t *testing.T) {
	var nilGate *SecurityGate
	if err := nilGate.VerifySignature(WebhookVerifyInput{Channel: ChannelSlack}); !errors.Is(err, ErrVerifierNotConfigured) {
		t.Fatalf("expected ErrVerifierNotConfigured on nil gate, got %v", err)
	}

	secretB64 := base64.StdEncoding.EncodeToString([]byte("verify-sig-teams-secret-bytes"))
	gate, err := NewSecurityGate(NewSenderAllowlist(), NewTeamsSignatureVerifier(secretB64))
	if err != nil {
		t.Fatalf("NewSecurityGate: %v", err)
	}

	body := []byte(`{"test":true}`)
	hdr := make(http.Header)
	for k, v := range signTeamsAction(secretB64, body) {
		hdr.Set(k, v)
	}
	// Succeeds even though SenderAllowlist is empty (actor RBAC is downstream in ActionRouter)
	if err := gate.VerifySignature(WebhookVerifyInput{
		Channel: ChannelTeams,
		Headers: hdr,
		Body:    body,
	}); err != nil {
		t.Fatalf("VerifySignature valid teams failed: %v", err)
	}

	if err := gate.VerifySignature(WebhookVerifyInput{
		Channel: ChannelSlack,
		Headers: hdr,
		Body:    body,
	}); !errors.Is(err, ErrVerifierNotConfigured) {
		t.Fatalf("expected ErrVerifierNotConfigured for unregistered channel, got %v", err)
	}
}
