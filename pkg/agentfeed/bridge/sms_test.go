package bridge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/agentfeed"
)

func TestSMSAdapter_RegistryLookupAndParse(t *testing.T) {
	t.Parallel()

	adapter, err := Lookup("sms")
	if err != nil {
		t.Fatalf("expected sms adapter to be registered: %v", err)
	}
	if adapter.Channel() != ChannelSMS {
		t.Fatalf("expected channel %q, got %q", ChannelSMS, adapter.Channel())
	}

	form := url.Values{}
	form.Set("From", "+1 (555) 123-4567")
	form.Set("To", "+15559876543")
	form.Set("Body", "steer peer-agent-2 check CI")
	form.Set("MessageSid", "SM1234567890")

	msg, err := Parse("SMS", []byte(form.Encode()))
	if err != nil {
		t.Fatalf("Parse(sms) failed: %v", err)
	}
	if msg.Channel != ChannelSMS {
		t.Fatalf("channel=%q", msg.Channel)
	}
	if msg.FromUser != "+15551234567" {
		t.Fatalf("from_user=%q, want +15551234567", msg.FromUser)
	}
	if msg.ExternalID != "SM1234567890" {
		t.Fatalf("external_id=%q", msg.ExternalID)
	}
	if msg.ThreadID != "+15551234567" {
		t.Fatalf("thread_id=%q", msg.ThreadID)
	}
	if msg.ToAgentID != "peer-agent-2" {
		t.Fatalf("to_agent_id=%q, want peer-agent-2", msg.ToAgentID)
	}
	if msg.Metadata[MetaKeySMSCommand] != string(SMSCommandSteer) {
		t.Fatalf("sms_command=%q", msg.Metadata[MetaKeySMSCommand])
	}
	if msg.Metadata[MetaKeySMSTargetSeat] != "peer-agent-2" {
		t.Fatalf("sms_target_seat=%q", msg.Metadata[MetaKeySMSTargetSeat])
	}
	if msg.Metadata[MetaKeySMSTo] != "+15559876543" {
		t.Fatalf("sms_to=%q", msg.Metadata[MetaKeySMSTo])
	}

	steerIn, err := ToSteerInput("/repo", msg)
	if err != nil {
		t.Fatalf("ToSteerInput failed: %v", err)
	}
	if steerIn.Sender != agentfeed.FeedSenderMessagingBridge+"_sms" {
		t.Fatalf("sender=%q", steerIn.Sender)
	}
	if steerIn.ToAgentID != "peer-agent-2" {
		t.Fatalf("steer to_agent_id=%q", steerIn.ToAgentID)
	}
	if steerIn.InReplyTo != "ext:sms:SM1234567890" {
		t.Fatalf("in_reply_to=%q", steerIn.InReplyTo)
	}
}

func TestSMSAdapter_ParseGenericJSON(t *testing.T) {
	t.Parallel()

	payload := []byte(`{
		"from": "1-555-222-3333",
		"to": "+15559990000",
		"body": "approve ABC123",
		"message_id": "msg-42",
		"agent_id": "operator-sms"
	}`)
	msg, err := Parse("sms", payload)
	if err != nil {
		t.Fatalf("Parse generic json failed: %v", err)
	}
	if msg.FromUser != "+15552223333" {
		t.Fatalf("from_user=%q", msg.FromUser)
	}
	if msg.ExternalID != "msg-42" || msg.AgentID != "operator-sms" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
	if msg.Metadata[MetaKeySMSCommand] != string(SMSCommandApprove) {
		t.Fatalf("sms_command=%q", msg.Metadata[MetaKeySMSCommand])
	}
	if msg.Metadata[MetaKeySMSApprovalCode] != "ABC123" {
		t.Fatalf("sms_approval_code=%q", msg.Metadata[MetaKeySMSApprovalCode])
	}

	// Supports "text" fallback field when "body" is omitted.
	textPayload := []byte(`{"from":"+15551112222","text":"status","message_id":"msg-43"}`)
	msg2, err := Parse("sms", textPayload)
	if err != nil {
		t.Fatalf("Parse generic json text fallback failed: %v", err)
	}
	if msg2.Text != "status" || msg2.Metadata[MetaKeySMSCommand] != string(SMSCommandStatus) {
		t.Fatalf("unexpected msg2: %+v", msg2)
	}
}

func TestSMSAdapter_ParseErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload []byte
	}{
		{name: "empty payload", payload: []byte("   ")},
		{name: "invalid json", payload: []byte(`{bad-json}`)},
		{name: "json missing body", payload: []byte(`{"from":"+15551234567"}`)},
		{name: "invalid form encoding", payload: []byte(`Body=%ZZ`)},
		{name: "form missing body", payload: []byte(`From=%2B15551234567&MessageSid=SM1`)},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse("sms", tc.payload); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestParseSMSCommand(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		input    string
		wantKind SMSCommandKind
		wantSeat string
		wantCode string
		wantBody string
	}{
		{name: "go lowercase", input: "go", wantKind: SMSCommandGo},
		{name: "go uppercase whitespace", input: "  GO \t\n", wantKind: SMSCommandGo},
		{name: "status lowercase", input: "status", wantKind: SMSCommandStatus},
		{name: "status mixed case", input: "  StAtUs ", wantKind: SMSCommandStatus},
		{name: "approve with code", input: "approve ABC123", wantKind: SMSCommandApprove, wantCode: "ABC123"},
		{name: "approve uppercase extra spaces", input: "  APPROVE   gate-77  ", wantKind: SMSCommandApprove, wantCode: "gate-77"},
		{name: "steer seat and message", input: "steer peer-agent-2 check CI", wantKind: SMSCommandSteer, wantSeat: "peer-agent-2", wantBody: "check CI"},
		{name: "steer mixed case whitespace", input: "  STEER  seat-1   run   tests now ", wantKind: SMSCommandSteer, wantSeat: "seat-1", wantBody: "run   tests now"},
		{name: "free text", input: "ship v0.16.0 after CI", wantKind: SMSCommandMessage, wantBody: "ship v0.16.0 after CI"},
		{name: "go with trailing words is free text", input: "go ahead and deploy", wantKind: SMSCommandMessage, wantBody: "go ahead and deploy"},
		{name: "status with trailing words is free text", input: "status of build is green", wantKind: SMSCommandMessage, wantBody: "status of build is green"},
		{name: "bare approve fails closed to message", input: "approve", wantKind: SMSCommandMessage, wantBody: "approve"},
		{name: "bare steer fails closed to message", input: "steer", wantKind: SMSCommandMessage, wantBody: "steer"},
		{name: "steer missing message fails closed", input: "steer seat-1", wantKind: SMSCommandMessage, wantBody: "steer seat-1"},
		{name: "blank input", input: "   ", wantKind: SMSCommandMessage, wantBody: ""},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ParseSMSCommand(tc.input)
			if got.Kind != tc.wantKind {
				t.Fatalf("kind=%q, want %q", got.Kind, tc.wantKind)
			}
			if got.TargetSeat != tc.wantSeat {
				t.Fatalf("target_seat=%q, want %q", got.TargetSeat, tc.wantSeat)
			}
			if got.ApprovalCode != tc.wantCode {
				t.Fatalf("approval_code=%q, want %q", got.ApprovalCode, tc.wantCode)
			}
			if got.Body != tc.wantBody {
				t.Fatalf("body=%q, want %q", got.Body, tc.wantBody)
			}
		})
	}
}

func TestNormalizeE164(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		{in: "+1 (555) 123-4567", want: "+15551234567"},
		{in: "1.555.123.4567", want: "+15551234567"},
		{in: "0044 7911 123456", want: "+447911123456"},
		{in: "ZQK-BOT", want: "ZQK-BOT"},
		{in: "   ", want: ""},
		{in: "---", want: "---"},
	}

	for _, tc := range cases {
		if got := NormalizeE164(tc.in); got != tc.want {
			t.Errorf("NormalizeE164(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTwilioSMSSender_RoundTrip(t *testing.T) {
	t.Parallel()

	var gotPath, gotUser, gotPass, gotCT string
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotUser, gotPass, _ = r.BasicAuth()
		gotCT = r.Header.Get("Content-Type")
		bodyBytes, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(bodyBytes))
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"sid":"SM999"}`))
	}))
	defer srv.Close()

	sender, err := NewTwilioSMSSender(TwilioSMSConfig{
		AccountSID: "AC_TEST_SID",
		AuthToken:  "test-secret-token",
		FromNumber: "+1 (555) 000-1111",
		BaseURL:    srv.URL + "/",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewTwilioSMSSender failed: %v", err)
	}
	if sender.Channel() != ChannelSMS {
		t.Fatalf("channel=%q", sender.Channel())
	}

	if err := sender.Send(context.Background(), "1-555-222-3333", "gate approved"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if gotPath != "/2010-04-01/Accounts/AC_TEST_SID/Messages.json" {
		t.Fatalf("path=%q", gotPath)
	}
	if gotUser != "AC_TEST_SID" || gotPass != "test-secret-token" {
		t.Fatalf("basic auth mismatch: user=%q", gotUser)
	}
	if gotCT != contentTypeForm {
		t.Fatalf("content-type=%q", gotCT)
	}
	if gotForm.Get("To") != "+15552223333" || gotForm.Get("From") != "+15550001111" || gotForm.Get("Body") != "gate approved" {
		t.Fatalf("unexpected form: %v", gotForm)
	}
}

func TestTwilioSMSSender_TruncationAndErrors(t *testing.T) {
	t.Parallel()

	var capturedBody string
	statusToReturn := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		vals, _ := url.ParseQuery(string(b))
		capturedBody = vals.Get("Body")
		w.WriteHeader(statusToReturn)
		if statusToReturn >= http.StatusBadRequest {
			_, _ = w.Write([]byte(`{"message":"upstream failure"}`))
		}
	}))
	defer srv.Close()

	// Missing credentials fail-closed.
	if _, err := NewTwilioSMSSender(TwilioSMSConfig{AuthToken: "t", FromNumber: "+1555"}); err == nil {
		t.Fatal("expected error for missing account_sid")
	}
	if _, err := NewTwilioSMSSender(TwilioSMSConfig{AccountSID: "AC1", FromNumber: "+1555"}); err == nil {
		t.Fatal("expected error for missing auth_token")
	}
	if _, err := NewTwilioSMSSender(TwilioSMSConfig{AccountSID: "AC1", AuthToken: "t"}); err == nil {
		t.Fatal("expected error for missing from_number")
	}

	// Default BaseURL and HTTPClient are populated.
	defaultSender, err := NewTwilioSMSSender(TwilioSMSConfig{
		AccountSID: "AC1",
		AuthToken:  "tok",
		FromNumber: "+15550001111",
	})
	if err != nil {
		t.Fatalf("default config failed: %v", err)
	}
	if defaultSender.baseURL != DefaultTwilioAPIBaseURL || defaultSender.client == nil {
		t.Fatalf("expected default baseURL and client")
	}

	sender, err := NewTwilioSMSSender(TwilioSMSConfig{
		AccountSID: "AC1",
		AuthToken:  "tok",
		FromNumber: "+15550001111",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewTwilioSMSSender failed: %v", err)
	}

	// Empty recipient / body fail-closed.
	if err := sender.Send(context.Background(), "", "hello"); err == nil {
		t.Fatal("expected error for empty recipient")
	}
	if err := sender.Send(context.Background(), "+15551234567", "   "); err == nil {
		t.Fatal("expected error for empty body")
	}

	// Oversized multi-byte UTF-8 body is truncated to MaxSMSBodyLength runes.
	longBody := strings.Repeat("é", MaxSMSBodyLength+50)
	if err := sender.Send(context.Background(), "+15551234567", longBody); err != nil {
		t.Fatalf("Send oversized body failed: %v", err)
	}
	if utf8.RuneCountInString(capturedBody) != MaxSMSBodyLength || !strings.HasSuffix(capturedBody, smsTruncatedSuffix) {
		t.Fatalf("expected truncated rune count %d with suffix %q, got %d", MaxSMSBodyLength, smsTruncatedSuffix, utf8.RuneCountInString(capturedBody))
	}

	// 401 and 500 fail-closed.
	for _, code := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		statusToReturn = code
		if err := sender.Send(context.Background(), "+15551234567", "hi"); err == nil {
			t.Fatalf("expected error for HTTP %d", code)
		}
	}

	// Context cancellation fails closed.
	statusToReturn = http.StatusCreated
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sender.Send(ctx, "+15551234567", "hi"); err == nil {
		t.Fatal("expected error for canceled context")
	}
}

func TestGenericSMSSender_RoundTripAndErrors(t *testing.T) {
	t.Parallel()

	var gotAuth, gotCT string
	var gotPayload genericSMSOutboundPayload
	statusToReturn := http.StatusOK

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.WriteHeader(statusToReturn)
		if statusToReturn >= http.StatusBadRequest {
			_, _ = w.Write([]byte(`{"error":"denied"}`))
		}
	}))
	defer srv.Close()

	// Missing endpoint fails closed.
	if _, err := NewGenericSMSSender(GenericSMSConfig{}); err == nil {
		t.Fatal("expected error for missing endpoint_url")
	}

	sender, err := NewGenericSMSSender(GenericSMSConfig{
		EndpointURL: srv.URL,
		FromNumber:  "+15550009999",
		BearerToken: "bearer-xyz",
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewGenericSMSSender failed: %v", err)
	}
	if sender.Channel() != ChannelSMS {
		t.Fatalf("channel=%q", sender.Channel())
	}

	if err := sender.Send(context.Background(), "+1 (555) 333-4444", "status: all green"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if gotAuth != "Bearer bearer-xyz" || gotCT != contentTypeJSON {
		t.Fatalf("unexpected headers: auth=%q ct=%q", gotAuth, gotCT)
	}
	if gotPayload.To != "+15553334444" || gotPayload.From != "+15550009999" || gotPayload.Body != "status: all green" {
		t.Fatalf("unexpected json payload: %+v", gotPayload)
	}

	// Optional bearer token omitted -> no Authorization header, default HTTPClient created.
	noAuthSender, err := NewGenericSMSSender(GenericSMSConfig{
		EndpointURL: srv.URL,
	})
	if err != nil {
		t.Fatalf("NewGenericSMSSender without auth failed: %v", err)
	}
	if err := noAuthSender.Send(context.Background(), "+15553334444", "ping"); err != nil {
		t.Fatalf("Send without auth failed: %v", err)
	}
	if gotAuth != "" {
		t.Fatalf("expected empty Authorization header, got %q", gotAuth)
	}

	// Empty recipient / body fail-closed.
	if err := sender.Send(context.Background(), "", "hello"); err == nil {
		t.Fatal("expected error for empty recipient")
	}
	if err := sender.Send(context.Background(), "+15553334444", ""); err == nil {
		t.Fatal("expected error for empty body")
	}

	// 401 and 500 fail-closed.
	for _, code := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		statusToReturn = code
		if err := sender.Send(context.Background(), "+15553334444", "ping"); err == nil {
			t.Fatalf("expected error for HTTP %d", code)
		}
	}

	// Context cancellation fails closed.
	statusToReturn = http.StatusOK
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sender.Send(ctx, "+15553334444", "ping"); err == nil {
		t.Fatal("expected error for canceled context")
	}
}
