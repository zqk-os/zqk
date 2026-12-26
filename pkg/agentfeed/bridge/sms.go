package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

// SMSCommandKind classifies compact operator command shortcuts parsed from SMS text.
type SMSCommandKind string

const (
	// SMSCommandGo signals the agent swarm to proceed or resume execution.
	SMSCommandGo SMSCommandKind = "go"
	// SMSCommandStatus requests a compact status report from the active session.
	SMSCommandStatus SMSCommandKind = "status"
	// SMSCommandApprove approves a gated action using an explicit approval code.
	SMSCommandApprove SMSCommandKind = "approve"
	// SMSCommandSteer directs a steering message to a specific agent seat.
	SMSCommandSteer SMSCommandKind = "steer"
	// SMSCommandMessage represents free-text operator steering.
	SMSCommandMessage SMSCommandKind = "message"
)

// Metadata keys populated on IngressMessage by SMSAdapter.Parse.
const (
	MetaKeySMSCommand      = "sms_command"
	MetaKeySMSTargetSeat   = "sms_target_seat"
	MetaKeySMSApprovalCode = "sms_approval_code"
	MetaKeySMSTo           = "sms_to"
)

// Outbound SMS transport defaults and protocol limits.
const (
	DefaultTwilioAPIBaseURL = "https://api.twilio.com"
	DefaultSMSHTTPTimeout   = 10 * time.Second
	// MaxSMSBodyLength enforces Twilio's 1600-character outbound SMS body cap.
	MaxSMSBodyLength = 1600

	twilioMessagesPathPrefix = "/2010-04-01/Accounts/"
	twilioMessagesPathSuffix = "/Messages.json"
	twilioFormFieldFrom      = "From"
	twilioFormFieldTo        = "To"
	twilioFormFieldBody      = "Body"
	twilioFormFieldSID       = "MessageSid"

	contentTypeForm  = "application/x-www-form-urlencoded"
	contentTypeJSON  = "application/json"
	authBearerPrefix = "Bearer "

	smsTruncatedSuffix   = "..."
	maxSMSErrorBodyBytes = 4096
	e164IntlDialPrefix   = "00"
	e164PlusPrefix       = "+"
	jsonObjectOpenBrace  = '{'
	smsMinApproveTokens  = 2
)

func init() {
	MustRegister(NewSMSAdapter())
}

// Compile-time interface conformance checks.
var (
	_ Adapter   = (*SMSAdapter)(nil)
	_ SMSSender = (*TwilioSMSSender)(nil)
	_ SMSSender = (*GenericSMSSender)(nil)
)

// SMSCommand holds the structured intent parsed from an inbound SMS body.
type SMSCommand struct {
	Kind         SMSCommandKind `json:"kind"`
	TargetSeat   string         `json:"target_seat,omitempty"`
	ApprovalCode string         `json:"approval_code,omitempty"`
	Body         string         `json:"body,omitempty"`
	Raw          string         `json:"raw,omitempty"`
}

// ParseSMSCommand extracts compact operator command shortcuts (go, status,
// approve <code>, steer <seat> <msg>) or falls back to free-text message intent.
// Parsing is pure, deterministic, case-insensitive, and whitespace-tolerant.
func ParseSMSCommand(text string) SMSCommand {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return SMSCommand{Kind: SMSCommandMessage}
	}

	verb, rest := splitFirstToken(trimmed)
	lowerVerb := strings.ToLower(verb)

	switch SMSCommandKind(lowerVerb) {
	case SMSCommandGo:
		if rest == "" {
			return SMSCommand{Kind: SMSCommandGo, Raw: trimmed}
		}
	case SMSCommandStatus:
		if rest == "" {
			return SMSCommand{Kind: SMSCommandStatus, Raw: trimmed}
		}
	case SMSCommandApprove:
		fields := strings.Fields(trimmed)
		if len(fields) >= smsMinApproveTokens {
			return SMSCommand{
				Kind:         SMSCommandApprove,
				ApprovalCode: fields[1],
				Raw:          trimmed,
			}
		}
	case SMSCommandSteer:
		seat, msg := splitFirstToken(rest)
		if seat != "" && msg != "" {
			return SMSCommand{
				Kind:       SMSCommandSteer,
				TargetSeat: seat,
				Body:       msg,
				Raw:        trimmed,
			}
		}
	}

	return SMSCommand{
		Kind: SMSCommandMessage,
		Body: trimmed,
		Raw:  trimmed,
	}
}

// splitFirstToken separates the first whitespace-delimited token from the trimmed remainder.
func splitFirstToken(s string) (string, string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	idx := strings.IndexFunc(s, unicode.IsSpace)
	if idx < 0 {
		return s, ""
	}
	return s[:idx], strings.TrimSpace(s[idx:])
}

// NormalizeE164 strips common phone formatting punctuation and normalizes numeric
// phone numbers into E.164 form (+<digits>). Alphanumeric sender IDs are returned trimmed.
func NormalizeE164(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	hasPlus := false
	for i, r := range trimmed {
		switch {
		case r == '+' && i == 0:
			hasPlus = true
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
			continue
		default:
			// Non-numeric sender ID (e.g. alphanumeric short code); preserve trimmed value.
			return trimmed
		}
	}
	digits := b.String()
	if digits == "" {
		return trimmed
	}
	if !hasPlus && strings.HasPrefix(digits, e164IntlDialPrefix) && len(digits) > len(e164IntlDialPrefix) {
		digits = digits[len(e164IntlDialPrefix):]
	}
	return e164PlusPrefix + digits
}

// SMSAdapter parses inbound Twilio form-urlencoded and generic JSON SMS webhooks
// into normalized IngressMessage envelopes enriched with parsed shortcut metadata.
type SMSAdapter struct{}

// NewSMSAdapter returns a new SMSAdapter instance.
func NewSMSAdapter() *SMSAdapter { return &SMSAdapter{} }

// Channel returns ChannelSMS.
func (a *SMSAdapter) Channel() Channel { return ChannelSMS }

type smsJSONPayload struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Body      string `json:"body"`
	Text      string `json:"text"`
	MessageID string `json:"message_id"`
	ThreadID  string `json:"thread_id"`
	AgentID   string `json:"agent_id"`
	ToAgentID string `json:"to_agent_id"`
}

// Parse normalizes either a Twilio application/x-www-form-urlencoded payload
// (From, To, Body, MessageSid) or a generic JSON SMS payload (from, to, body/text, message_id).
func (a *SMSAdapter) Parse(payload []byte) (IngressMessage, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return IngressMessage{}, errfmt.Errorf("sms bridge payload is empty")
	}

	var from, to, body, messageID, threadID, agentID, toAgentID string
	if trimmed[0] == jsonObjectOpenBrace {
		var p smsJSONPayload
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return IngressMessage{}, errfmt.Newf("sms bridge json payload").Wrap(err)
		}
		from = p.From
		to = p.To
		body = firstNonEmpty(p.Body, p.Text)
		messageID = p.MessageID
		threadID = p.ThreadID
		agentID = p.AgentID
		toAgentID = p.ToAgentID
	} else {
		vals, err := url.ParseQuery(string(trimmed))
		if err != nil {
			return IngressMessage{}, errfmt.Newf("sms bridge form payload").Wrap(err)
		}
		from = vals.Get(twilioFormFieldFrom)
		to = vals.Get(twilioFormFieldTo)
		body = vals.Get(twilioFormFieldBody)
		messageID = vals.Get(twilioFormFieldSID)
	}

	body = strings.TrimSpace(body)
	if body == "" {
		return IngressMessage{}, errfmt.Errorf("sms bridge payload missing body")
	}

	fromNorm := NormalizeE164(from)
	toNorm := NormalizeE164(to)
	cmd := ParseSMSCommand(body)

	meta := map[string]string{
		MetaKeySMSCommand: string(cmd.Kind),
	}
	if cmd.TargetSeat != "" {
		meta[MetaKeySMSTargetSeat] = cmd.TargetSeat
	}
	if cmd.ApprovalCode != "" {
		meta[MetaKeySMSApprovalCode] = cmd.ApprovalCode
	}
	if toNorm != "" {
		meta[MetaKeySMSTo] = toNorm
	}

	resolvedToAgent := strings.TrimSpace(toAgentID)
	if resolvedToAgent == "" && cmd.TargetSeat != "" {
		resolvedToAgent = cmd.TargetSeat
	}

	return IngressMessage{
		Channel:    ChannelSMS,
		ExternalID: strings.TrimSpace(messageID),
		Text:       body,
		FromUser:   fromNorm,
		ThreadID:   firstNonEmpty(threadID, fromNorm),
		AgentID:    strings.TrimSpace(agentID),
		ToAgentID:  resolvedToAgent,
		Metadata:   meta,
	}, nil
}

// SMSSender defines the outbound SMS delivery contract matching EgressAdapter semantics.
type SMSSender interface {
	Channel() Channel
	Send(ctx context.Context, to, body string) error
}

// TwilioSMSConfig configures TwilioSMSSender with explicit credentials and optional test overrides.
type TwilioSMSConfig struct {
	AccountSID string
	AuthToken  string
	FromNumber string
	BaseURL    string
	HTTPClient *http.Client
}

// TwilioSMSSender delivers outbound SMS messages via the Twilio REST Messages API.
type TwilioSMSSender struct {
	accountSID string
	authToken  string
	fromNumber string
	baseURL    string
	client     *http.Client
}

// NewTwilioSMSSender validates configuration fail-closed and constructs a TwilioSMSSender.
func NewTwilioSMSSender(cfg TwilioSMSConfig) (*TwilioSMSSender, error) {
	sid := strings.TrimSpace(cfg.AccountSID)
	if sid == "" {
		return nil, errfmt.Errorf("twilio sms config missing account_sid")
	}
	token := strings.TrimSpace(cfg.AuthToken)
	if token == "" {
		return nil, errfmt.Errorf("twilio sms config missing auth_token")
	}
	from := NormalizeE164(cfg.FromNumber)
	if from == "" {
		return nil, errfmt.Errorf("twilio sms config missing from_number")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultTwilioAPIBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultSMSHTTPTimeout}
	}
	return &TwilioSMSSender{
		accountSID: sid,
		authToken:  token,
		fromNumber: from,
		baseURL:    baseURL,
		client:     client,
	}, nil
}

// Channel returns ChannelSMS.
func (s *TwilioSMSSender) Channel() Channel { return ChannelSMS }

// Send posts a form-urlencoded message to Twilio's Messages REST endpoint using HTTP Basic Auth.
func (s *TwilioSMSSender) Send(ctx context.Context, to, body string) error {
	toNorm, safeBody, err := validateSMSOutbound(to, body)
	if err != nil {
		return err
	}

	form := url.Values{}
	form.Set(twilioFormFieldTo, toNorm)
	form.Set(twilioFormFieldFrom, s.fromNumber)
	form.Set(twilioFormFieldBody, safeBody)

	endpoint := s.baseURL + twilioMessagesPathPrefix + url.PathEscape(s.accountSID) + twilioMessagesPathSuffix
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return errfmt.Newf("twilio sms request build").Wrap(err)
	}
	req.Header.Set(headerContentType, contentTypeForm)
	req.SetBasicAuth(s.accountSID, s.authToken)

	return executeSMSRequest(s.client, req, "twilio")
}

// GenericSMSConfig configures GenericSMSSender for vendor-neutral JSON SMS gateways.
type GenericSMSConfig struct {
	EndpointURL string
	FromNumber  string
	BearerToken string
	HTTPClient  *http.Client
}

// GenericSMSSender delivers outbound SMS messages via HTTP POST JSON with optional Bearer auth.
type GenericSMSSender struct {
	endpointURL string
	fromNumber  string
	bearerToken string
	client      *http.Client
}

type genericSMSOutboundPayload struct {
	To   string `json:"to"`
	From string `json:"from,omitempty"`
	Body string `json:"body"`
}

// NewGenericSMSSender validates configuration fail-closed and constructs a GenericSMSSender.
func NewGenericSMSSender(cfg GenericSMSConfig) (*GenericSMSSender, error) {
	endpoint := strings.TrimSpace(cfg.EndpointURL)
	if endpoint == "" {
		return nil, errfmt.Errorf("generic sms config missing endpoint_url")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultSMSHTTPTimeout}
	}
	return &GenericSMSSender{
		endpointURL: endpoint,
		fromNumber:  NormalizeE164(cfg.FromNumber),
		bearerToken: strings.TrimSpace(cfg.BearerToken),
		client:      client,
	}, nil
}

// Channel returns ChannelSMS.
func (s *GenericSMSSender) Channel() Channel { return ChannelSMS }

// Send posts a JSON SMS payload to the configured generic gateway endpoint.
func (s *GenericSMSSender) Send(ctx context.Context, to, body string) error {
	toNorm, safeBody, err := validateSMSOutbound(to, body)
	if err != nil {
		return err
	}

	raw, err := json.Marshal(genericSMSOutboundPayload{
		To:   toNorm,
		From: s.fromNumber,
		Body: safeBody,
	})
	if err != nil {
		return errfmt.Newf("generic sms payload marshal").Wrap(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpointURL, bytes.NewReader(raw))
	if err != nil {
		return errfmt.Newf("generic sms request build").Wrap(err)
	}
	req.Header.Set(headerContentType, contentTypeJSON)
	if s.bearerToken != "" {
		req.Header.Set(headerAuthorization, authBearerPrefix+s.bearerToken)
	}

	return executeSMSRequest(s.client, req, "generic")
}

// validateSMSOutbound normalizes the recipient, rejects blank fields, and enforces MaxSMSBodyLength.
func validateSMSOutbound(to, body string) (string, string, error) {
	toNorm := NormalizeE164(to)
	if toNorm == "" {
		return "", "", errfmt.Errorf("sms outbound missing recipient")
	}
	trimmedBody := strings.TrimSpace(body)
	if trimmedBody == "" {
		return "", "", errfmt.Errorf("sms outbound missing body")
	}
	return toNorm, truncateSMSBody(trimmedBody), nil
}

// truncateSMSBody enforces MaxSMSBodyLength on rune boundaries to avoid splitting UTF-8 characters.
func truncateSMSBody(body string) string {
	if utf8.RuneCountInString(body) <= MaxSMSBodyLength {
		return body
	}
	runes := []rune(body)
	limit := MaxSMSBodyLength - utf8.RuneCountInString(smsTruncatedSuffix)
	return string(runes[:limit]) + smsTruncatedSuffix
}

// executeSMSRequest dispatches an outbound HTTP request, drains/closes the response body,
// and wraps non-2xx responses with bounded error context.
func executeSMSRequest(client *http.Client, req *http.Request, provider string) error {
	resp, err := client.Do(req) //nolint:gosec // G704: request destination is restricted by validation or operator configuration
	if err != nil {
		return errfmt.Newf("%s sms send", provider).Wrap(err)
	}
	defer func() {
		if _, copyErr := io.Copy(io.Discard, io.LimitReader(resp.Body, maxSMSErrorBodyBytes)); copyErr != nil {
			logging.LogSwallowedError(copyErr)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		snippet, readErr := io.ReadAll(io.LimitReader(resp.Body, maxSMSErrorBodyBytes))
		if readErr != nil {
			logging.LogSwallowedError(readErr)
		}
		return errfmt.Errorf("%s sms send failed with status %d: %s", provider, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return nil
}
