package bridge

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
)

func TestSlackAdapter_ParseEvent(t *testing.T) {
	t.Parallel()
	payload := []byte(`{
		"event_id": "Ev123",
		"event": {"type":"message","user":"U1","text":"ship Phase C","ts":"1.2","channel":"C9"}
	}`)
	msg, err := Parse("slack", payload)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Channel != ChannelSlack || msg.Text != "ship Phase C" || msg.FromUser != "U1" || msg.ExternalID != "Ev123" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
}

func TestSlackAdapter_ParseSlash(t *testing.T) {
	t.Parallel()
	payload := []byte(`{"user_id":"U2","text":"steer now","channel_id":"C1","command":"/zqk"}`)
	msg, err := NewSlackAdapter().Parse(payload)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text != "steer now" || msg.FromUser != "U2" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
}

func TestToSteerInput_mapsSteeringSchema(t *testing.T) {
	t.Parallel()
	in, err := ToSteerInput("/repo", IngressMessage{
		Channel:    ChannelSlack,
		ExternalID: "Ev9",
		Text:       "hello from slack",
		ToAgentID:  "agy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if in.EventType != agentfeed.FeedEventTypeSteering {
		t.Fatalf("event_type=%q", in.EventType)
	}
	if in.Sender != agentfeed.FeedSenderMessagingBridge+"_slack" {
		t.Fatalf("sender=%q", in.Sender)
	}
	if in.Message != "hello from slack" || in.ToAgentID != "agy" {
		t.Fatalf("unexpected input: %+v", in)
	}
	if in.InReplyTo != "ext:slack:Ev9" {
		t.Fatalf("in_reply_to=%q", in.InReplyTo)
	}
}

func TestGenericAdapter_andLookup(t *testing.T) {
	t.Parallel()
	msg, err := Parse("generic", []byte(`{"text":"via edge","agent_id":"tpm","channel":"generic"}`))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text != "via edge" || msg.AgentID != "tpm" {
		t.Fatalf("unexpected: %+v", msg)
	}
	if _, err := Lookup("nope"); err == nil {
		t.Fatal("expected unknown channel error")
	}
}

func TestTeamsAdapter_Parse(t *testing.T) {
	t.Parallel()
	payload := []byte(`{
		"type":"message","id":"m-1","text":"ship from Teams",
		"from":{"id":"29:user","name":"Ada"},
		"conversation":{"id":"19:conv"}
	}`)
	msg, err := Parse("teams", payload)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Channel != ChannelTeams || msg.Text != "ship from Teams" || msg.FromUser != "Ada" || msg.ExternalID != "m-1" {
		t.Fatalf("unexpected: %+v", msg)
	}
	in, err := ToSteerInput("/repo", msg)
	if err != nil {
		t.Fatal(err)
	}
	if in.Sender != agentfeed.FeedSenderMessagingBridge+"_teams" {
		t.Fatalf("sender=%q", in.Sender)
	}
}

func TestTelegramAdapter_ParseUpdate(t *testing.T) {
	t.Parallel()
	payload := []byte(`{
		"update_id": 99,
		"message": {
			"message_id": 7,
			"text": "ship from TG",
			"from": {"id": 42, "username": "bob"},
			"chat": {"id": -100}
		}
	}`)
	msg, err := Parse("telegram", payload)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text != "ship from TG" || msg.FromUser != "bob" || msg.ExternalID != "7" || msg.ThreadID != "-100" {
		t.Fatalf("unexpected: %+v", msg)
	}
}

func TestSignalAdapter_ParseEnvelope(t *testing.T) {
	t.Parallel()
	payload := []byte(`{
		"envelope": {
			"source": "+15551212",
			"timestamp": 99,
			"dataMessage": {"message": "ship from Signal", "timestamp": 100}
		}
	}`)
	msg, err := Parse("signal", payload)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Channel != ChannelSignal || msg.Text != "ship from Signal" || msg.FromUser != "+15551212" || msg.ExternalID != "99" {
		t.Fatalf("unexpected: %+v", msg)
	}
}

func TestTelegramAdapter_DirectPayloadAndErrors(t *testing.T) {
	t.Parallel()
	// Direct payload without nested message
	payload := []byte(`{
		"text": "direct telegram message",
		"message_id": 88,
		"from": {"id": 99, "username": "direct_user"},
		"chat": {"id": 444}
	}`)
	msg, err := Parse("telegram", payload)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text != "direct telegram message" || msg.FromUser != "direct_user" || msg.ExternalID != "88" || msg.ThreadID != "444" {
		t.Fatalf("unexpected msg: %+v", msg)
	}

	// Telegram missing text error
	if _, err := Parse("telegram", []byte(`{"message_id": 1}`)); err == nil {
		t.Fatal("expected error for telegram missing text")
	}

	// Telegram invalid JSON error
	if _, err := Parse("telegram", []byte(`{invalid}`)); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestSignalAdapter_DirectPayloadAndErrors(t *testing.T) {
	t.Parallel()
	// Direct payload without envelope
	payload := []byte(`{
		"text": "direct signal text",
		"source": "+1234567890",
		"timestamp": 12345
	}`)
	msg, err := Parse("signal", payload)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text != "direct signal text" || msg.FromUser != "+1234567890" || msg.ExternalID != "12345" {
		t.Fatalf("unexpected msg: %+v", msg)
	}

	// Signal missing text error
	if _, err := Parse("signal", []byte(`{"source": "+1"}`)); err == nil {
		t.Fatal("expected error for signal missing text")
	}

	// Signal invalid JSON error
	if _, err := Parse("signal", []byte(`{not-json}`)); err == nil {
		t.Fatal("expected error for signal invalid JSON")
	}
}

func TestTeamsAdapter_Errors(t *testing.T) {
	t.Parallel()
	// Teams missing text error
	if _, err := Parse("teams", []byte(`{"id": "123"}`)); err == nil {
		t.Fatal("expected error for teams missing text")
	}

	// Teams invalid JSON error
	if _, err := Parse("teams", []byte(`{bad-json}`)); err == nil {
		t.Fatal("expected error for teams invalid JSON")
	}
}

type emptyChannelAdapter struct{ *GenericAdapter }

func (emptyChannelAdapter) Channel() Channel { return "" }

func TestRegistryAdapters_ParseAndErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		channel     string
		payload     string
		wantChannel Channel
		wantErr     bool
	}{
		{"webchat_ok", "webchat", `{"text":"hi web","thread_id":"t1"}`, ChannelWebChat, false},
		{"webchat_bad_json", "webchat", `{bad`, "", true},
		{"webchat_empty_text", "webchat", `{"text":"   "}`, "", true},
		{"generic_default_channel", "generic", `{"text":"hello"}`, ChannelGeneric, false},
		{"generic_bad_json", "generic", `{bad`, "", true},
		{"generic_empty_text", "generic", `{"text":"  "}`, "", true},
		{"slack_bad_json", "slack", `{bad`, "", true},
		{"slack_empty_text", "slack", `{"event":{"text":"   "}}`, "", true},
		{"unknown_channel", "unknown-chan", `{"text":"hi"}`, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg, err := Parse(tc.channel, []byte(tc.payload))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Parse(%q) err=%v, wantErr=%v", tc.channel, err, tc.wantErr)
			}
			if !tc.wantErr && msg.Channel != tc.wantChannel {
				t.Fatalf("Channel=%q, want %q", msg.Channel, tc.wantChannel)
			}
		})
	}
}

func TestMustRegister_Panics(t *testing.T) {
	cases := []struct {
		name    string
		adapter Adapter
	}{
		{"nil_adapter", nil},
		{"empty_channel", emptyChannelAdapter{NewGenericAdapter()}},
		{"duplicate_channel", NewSlackAdapter()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic from MustRegister")
				}
			}()
			MustRegister(tc.adapter)
		})
	}
}
