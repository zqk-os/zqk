package bridge

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// Microsoft Teams webhook authentication, Adaptive Card schema, and transport constants.
const (
	// HeaderTeamsAuthorization carries the Microsoft Teams Outgoing Webhook HMAC-SHA256 header.
	HeaderTeamsAuthorization = "Authorization"

	// DefaultTeamsHTTPTimeout bounds outbound Microsoft Teams webhook HTTP requests.
	DefaultTeamsHTTPTimeout = 10 * time.Second
	// DefaultTeamsMaxBodyRunes is the default rune ceiling for Adaptive Card body text.
	DefaultTeamsMaxBodyRunes = 4000
	// MaxTeamsCardRunes caps Adaptive Card body text safely below Teams' ~28 KiB payload limit.
	MaxTeamsCardRunes = 24000

	teamsHMACPrefix          = "HMAC "
	teamsMaxTitleRunes       = 256
	teamsMaxFactValueRunes   = 256
	teamsTruncatedSuffix     = "..."
	maxTeamsErrorBodyBytes   = 4096
	maxTeamsErrorSnippetLen  = 256
	defaultTeamsCardTitle    = "ZQK Agent Feed"
	teamsEnvelopeTypeMessage = "message"
	teamsAdaptiveContentType = "application/vnd.microsoft.card.adaptive"
	teamsAdaptiveSchemaURL   = "http://adaptivecards.io/schemas/adaptive-card.json"
	teamsAdaptiveCardType    = "AdaptiveCard"
	teamsAdaptiveCardVersion = "1.4"
	teamsElementTextBlock    = "TextBlock"
	teamsElementFactSet      = "FactSet"
	teamsTextWeightBolder    = "Bolder"
	teamsTextSizeMedium      = "Medium"
	teamsSchemeHTTP          = "http"
	teamsSchemeHTTPS         = "https"

	teamsFactTitleAgent     = "Agent"
	teamsFactTitleEvent     = "Event"
	teamsFactTitleEventID   = "Event ID"
	teamsFactTitleTarget    = "Target"
	teamsFactTitleRecipient = "Recipient"

	errMsgTeamsInvalidSigningMaterial = "teams hmac: invalid base64 signing secret"
	errMsgTeamsEmptyBody              = "teams hmac: empty request body"
	errFmtTeamsExpectedPrefix         = "teams hmac: expected %q prefix"
	errMsgTeamsEmptyDigest            = "teams hmac: empty signature digest"
	errMsgTeamsDecodeSignature        = "teams hmac: decode base64 signature"
	errMsgTeamsNotConfigured          = "teams egress: adapter is not configured"
	errMsgTeamsMarshalCard            = "teams egress: marshal adaptive card"
	errMsgTeamsBuildRequest           = "teams egress: build request"
	errMsgTeamsHTTPPost               = "teams egress: http post"
	errMsgTeamsReadResponse           = "teams egress: read response"
	errMsgTeamsCloseResponse          = "teams egress: close response"
	errFmtTeamsHTTPStatus             = "teams egress: webhook returned HTTP %d"
	errFmtTeamsHTTPStatusWithSnippet  = "teams egress: webhook returned HTTP %d: %s"
	errMsgTeamsWebhookURLRequired     = "teams egress: webhook URL is required"
	errMsgTeamsInvalidWebhookURL      = "teams egress: invalid webhook URL"
	errMsgTeamsWebhookURLSchemeHost   = "teams egress: webhook URL must use http or https with a valid host"
	errMsgTeamsContentRequired        = "teams egress: message summary or body is required"
)

// Compile-time interface conformance checks.
var (
	_ SignatureVerifier = (*TeamsSignatureVerifier)(nil)
	_ EgressAdapter     = (*TeamsEgressAdapter)(nil)
)

// VerifyTeamsHMAC validates a Microsoft Teams Outgoing Webhook Authorization header:
//
//	Authorization: HMAC <base64(HMAC-SHA256(base64decode(secretBase64), body))>
//
// Verification fails closed on missing/invalid base64 secret, empty body, missing or
// malformed Authorization header, invalid base64 digest, or constant-time MAC mismatch.
func VerifyTeamsHMAC(secretBase64, authHeader string, body []byte) error {
	trimmedSecret := strings.TrimSpace(secretBase64)
	if trimmedSecret == "" {
		return ErrMissingSecret
	}
	secretBytes, err := base64.StdEncoding.DecodeString(trimmedSecret)
	if err != nil || len(secretBytes) == 0 {
		return errfmt.Newf(errMsgTeamsInvalidSigningMaterial).Wrap(ErrMissingSecret)
	}
	if len(body) == 0 {
		return errfmt.Newf(errMsgTeamsEmptyBody).Wrap(ErrInvalidSignature)
	}
	trimmedHeader := strings.TrimSpace(authHeader)
	if trimmedHeader == "" {
		return ErrMissingSignature
	}
	if !strings.HasPrefix(trimmedHeader, teamsHMACPrefix) {
		return errfmt.Newf(errFmtTeamsExpectedPrefix, teamsHMACPrefix).Wrap(ErrInvalidSignature)
	}
	encodedDigest := strings.TrimSpace(strings.TrimPrefix(trimmedHeader, teamsHMACPrefix))
	if encodedDigest == "" {
		return errfmt.Newf(errMsgTeamsEmptyDigest).Wrap(ErrInvalidSignature)
	}
	provided, err := base64.StdEncoding.DecodeString(encodedDigest)
	if err != nil || len(provided) == 0 {
		return errfmt.Newf(errMsgTeamsDecodeSignature).Wrap(ErrInvalidSignature)
	}
	expected := computeHMAC(sha256.New, secretBytes, body)
	if !hmac.Equal(expected, provided) {
		return ErrInvalidSignature
	}
	return nil
}

// TeamsSignatureVerifier verifies Microsoft Teams Outgoing Webhooks using HMAC-SHA256.
type TeamsSignatureVerifier struct {
	secretBase64 string
}

// NewTeamsSignatureVerifier constructs a fail-closed Microsoft Teams webhook verifier.
func NewTeamsSignatureVerifier(secretBase64 string) *TeamsSignatureVerifier {
	return &TeamsSignatureVerifier{
		secretBase64: secretBase64,
	}
}

// Channel returns ChannelTeams.
func (v *TeamsSignatureVerifier) Channel() Channel { return ChannelTeams }

// Verify validates the Teams Authorization HMAC-SHA256 header against req.Body.
func (v *TeamsSignatureVerifier) Verify(req WebhookVerifyInput) error {
	if v == nil {
		return ErrVerifierNotConfigured
	}
	return VerifyTeamsHMAC(v.secretBase64, headerValue(req.Headers, HeaderTeamsAuthorization), req.Body)
}

// RegisterTeamsVerifier registers a Microsoft Teams HMAC-SHA256 verifier on the SecurityGate.
func (g *SecurityGate) RegisterTeamsVerifier(secretBase64 string) error {
	if g == nil {
		return ErrVerifierNotConfigured
	}
	return g.RegisterVerifier(NewTeamsSignatureVerifier(secretBase64))
}

// VerifyTeamsRequest runs fail-closed Teams HMAC verification and sender allowlist resolution.
func (g *SecurityGate) VerifyTeamsRequest(headers http.Header, body []byte, senderID string) (IdentityBinding, error) {
	return g.Authorize(WebhookVerifyInput{
		Channel:  ChannelTeams,
		Headers:  headers,
		Body:     body,
		SenderID: senderID,
	})
}

// TeamsEgressConfig configures outbound Microsoft Teams Adaptive Card delivery via an
// Incoming Webhook URL or Power Automate Workflow URL.
type TeamsEgressConfig struct {
	// WebhookURL is the Teams Incoming Webhook or Workflow URL (loaded from env at runtime).
	WebhookURL string
	// HTTPClient optionally overrides the HTTP client (defaults to a bounded timeout client).
	HTTPClient *http.Client
	// MaxBodyRunes optionally overrides the Adaptive Card body truncation limit.
	MaxBodyRunes int
	// Title optionally overrides the default Adaptive Card header title when Summary is empty.
	Title string
}

// TeamsEgressAdapter delivers normalized EgressMessages to Microsoft Teams as Adaptive Cards (v1.4).
type TeamsEgressAdapter struct {
	webhookURL   string
	httpClient   *http.Client
	maxBodyRunes int
	title        string
}

// NewTeamsEgressAdapter validates cfg and constructs a bounded, fail-closed TeamsEgressAdapter.
func NewTeamsEgressAdapter(cfg TeamsEgressConfig) (*TeamsEgressAdapter, error) {
	cleanURL, err := validateTeamsWebhookURL(cfg.WebhookURL)
	if err != nil {
		return nil, err
	}
	maxRunes := cfg.MaxBodyRunes
	if maxRunes <= 0 {
		maxRunes = DefaultTeamsMaxBodyRunes
	} else if maxRunes > MaxTeamsCardRunes {
		maxRunes = MaxTeamsCardRunes
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultTeamsHTTPTimeout}
	}
	return &TeamsEgressAdapter{
		webhookURL:   cleanURL,
		httpClient:   client,
		maxBodyRunes: maxRunes,
		title:        firstNonEmpty(cfg.Title, defaultTeamsCardTitle),
	}, nil
}

// Channel returns ChannelTeams.
func (a *TeamsEgressAdapter) Channel() Channel { return ChannelTeams }

type teamsWebhookEnvelope struct {
	Type        string            `json:"type"`
	Attachments []teamsAttachment `json:"attachments"`
}

type teamsAttachment struct {
	ContentType string            `json:"contentType"`
	ContentURL  *string           `json:"contentUrl"`
	Content     teamsAdaptiveCard `json:"content"`
}

type teamsAdaptiveCard struct {
	Schema  string               `json:"$schema"`
	Type    string               `json:"type"`
	Version string               `json:"version"`
	Body    []teamsCardComponent `json:"body"`
}

type teamsCardComponent struct {
	Type   string          `json:"type"`
	Text   string          `json:"text,omitempty"`
	Weight string          `json:"weight,omitempty"`
	Size   string          `json:"size,omitempty"`
	Wrap   bool            `json:"wrap,omitempty"`
	Facts  []teamsCardFact `json:"facts,omitempty"`
}

type teamsCardFact struct {
	Title string `json:"title"`
	Value string `json:"value"`
}

// Send formats msg as a Microsoft Teams Adaptive Card (schema 1.4) and posts it to the
// configured webhook URL with bounded response reading and strict URL/token redaction.
func (a *TeamsEgressAdapter) Send(ctx context.Context, msg EgressMessage) (retErr error) {
	if a == nil || strings.TrimSpace(a.webhookURL) == "" {
		return errfmt.Errorf(errMsgTeamsNotConfigured)
	}
	envelope, err := buildTeamsAdaptiveCard(msg, a.title, a.maxBodyRunes)
	if err != nil {
		return err
	}
	payloadBytes, err := json.Marshal(envelope)
	if err != nil {
		return errfmt.Newf(errMsgTeamsMarshalCard).Wrap(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.webhookURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return redactTeamsError(errMsgTeamsBuildRequest, err, a.webhookURL)
	}
	req.Header.Set(headerContentType, contentTypeJSONUTF8)

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return redactTeamsError(errMsgTeamsHTTPPost, err, a.webhookURL)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && retErr == nil {
			retErr = redactTeamsError(errMsgTeamsCloseResponse, closeErr, a.webhookURL)
		}
	}()

	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxTeamsErrorBodyBytes))
	if readErr != nil {
		return redactTeamsError(errMsgTeamsReadResponse, readErr, a.webhookURL)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		snippet := sanitizeTeamsText(strings.TrimSpace(string(respBody)), a.webhookURL)
		snippet = truncateRunes(snippet, maxTeamsErrorSnippetLen, teamsTruncatedSuffix)
		if snippet == "" {
			return errfmt.Errorf(errFmtTeamsHTTPStatus, resp.StatusCode)
		}
		return errfmt.Errorf(errFmtTeamsHTTPStatusWithSnippet, resp.StatusCode, snippet)
	}
	return nil
}

func validateTeamsWebhookURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errfmt.Errorf(errMsgTeamsWebhookURLRequired)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", errfmt.Errorf(errMsgTeamsInvalidWebhookURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != teamsSchemeHTTPS && scheme != teamsSchemeHTTP) || strings.TrimSpace(parsed.Host) == "" {
		return "", errfmt.Errorf(errMsgTeamsWebhookURLSchemeHost)
	}
	return trimmed, nil
}

func buildTeamsAdaptiveCard(msg EgressMessage, defaultTitle string, maxBodyRunes int) (teamsWebhookEnvelope, error) {
	summary := strings.TrimSpace(msg.Summary)
	body := strings.TrimSpace(msg.Body)
	if summary == "" && body == "" {
		return teamsWebhookEnvelope{}, errfmt.Errorf(errMsgTeamsContentRequired)
	}

	headerText := firstNonEmpty(summary, defaultTitle, defaultTeamsCardTitle)
	headerText = truncateRunes(headerText, teamsMaxTitleRunes, teamsTruncatedSuffix)

	components := []teamsCardComponent{
		{
			Type:   teamsElementTextBlock,
			Text:   headerText,
			Weight: teamsTextWeightBolder,
			Size:   teamsTextSizeMedium,
			Wrap:   true,
		},
	}

	if body != "" {
		components = append(components, teamsCardComponent{
			Type: teamsElementTextBlock,
			Text: truncateRunes(body, maxBodyRunes, teamsTruncatedSuffix),
			Wrap: true,
		})
	}

	if facts := buildTeamsCardFacts(msg); len(facts) > 0 {
		components = append(components, teamsCardComponent{
			Type:  teamsElementFactSet,
			Facts: facts,
		})
	}

	return teamsWebhookEnvelope{
		Type: teamsEnvelopeTypeMessage,
		Attachments: []teamsAttachment{
			{
				ContentType: teamsAdaptiveContentType,
				ContentURL:  nil,
				Content: teamsAdaptiveCard{
					Schema:  teamsAdaptiveSchemaURL,
					Type:    teamsAdaptiveCardType,
					Version: teamsAdaptiveCardVersion,
					Body:    components,
				},
			},
		},
	}, nil
}

func buildTeamsCardFacts(msg EgressMessage) []teamsCardFact {
	var facts []teamsCardFact
	appendFact := func(title, value string) {
		if v := strings.TrimSpace(value); v != "" {
			facts = append(facts, teamsCardFact{
				Title: title,
				Value: truncateRunes(v, teamsMaxFactValueRunes, teamsTruncatedSuffix),
			})
		}
	}
	appendFact(teamsFactTitleAgent, msg.AgentID)
	appendFact(teamsFactTitleEvent, msg.EventType)
	appendFact(teamsFactTitleEventID, msg.EventID)
	appendFact(teamsFactTitleTarget, msg.Target)
	appendFact(teamsFactTitleRecipient, msg.Recipient)

	if len(msg.Metadata) > 0 {
		keys := make([]string, 0, len(msg.Metadata))
		for k := range msg.Metadata {
			if strings.TrimSpace(k) != "" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			appendFact(strings.TrimSpace(k), msg.Metadata[k])
		}
	}
	return facts
}

func truncateRunes(s string, maxRunes int, suffix string) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	suffixRunes := utf8.RuneCountInString(suffix)
	runes := []rune(s)
	if maxRunes <= suffixRunes {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-suffixRunes]) + suffix
}

func sanitizeTeamsText(text, webhookURL string) string {
	if text == "" || webhookURL == "" {
		return text
	}
	sanitized := strings.ReplaceAll(text, webhookURL, redactedSecretToken)
	if parsed, err := url.Parse(webhookURL); err == nil {
		if parsed.RawQuery != "" {
			sanitized = strings.ReplaceAll(sanitized, parsed.RawQuery, redactedSecretToken)
		}
		if parsed.Path != "" && parsed.Path != "/" {
			sanitized = strings.ReplaceAll(sanitized, parsed.Path, redactedSecretToken)
		}
	}
	return sanitized
}

func redactTeamsError(prefix string, err error, webhookURL string) error {
	if err == nil {
		return nil
	}
	sanitized := sanitizeTeamsText(err.Error(), webhookURL)
	cause := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		cause = urlErr.Err
	}
	return &redactedError{
		msg:   prefix + ": " + sanitized,
		cause: cause,
	}
}
