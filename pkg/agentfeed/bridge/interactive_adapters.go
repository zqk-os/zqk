package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

const (
	slackActionPayloadType      = "block_actions"
	slackFormPayloadKey         = "payload"
	slackFormMediaType          = "application/x-www-form-urlencoded"
	slackFormPayloadPrefix      = "payload="
	actionDelimiterColon        = ":"
	metaKeySlackBlockID         = "slack_block_id"
	metaKeySlackChannelID       = "slack_channel_id"
	metaKeySlackActionTS        = "slack_action_ts"
	metaKeyTeamsActivityType    = "teams_activity_type"
	metaKeyTeamsConversationID  = "teams_conversation_id"
	teamsKeyActionID            = "action_id"
	teamsKeyActionIDCamel       = "actionId"
	teamsKeyID                  = "id"
	teamsKeyApprovalID          = "approval_id"
	teamsKeyApprovalIDCamel     = "approvalId"
	teamsKeyDecision            = "decision"
	teamsKeyAction              = "action"
	teamsKeyTriggerID           = "trigger_id"
	teamsKeyTriggerIDCamel      = "triggerId"
	errMsgActionBodyEmpty       = "interactive callback payload is empty"
	errMsgSlackFormDecode       = "slack interactive callback: decode form payload"
	errMsgSlackMissingPayload   = "slack interactive callback: missing form payload field"
	errMsgSlackInvalidJSON      = "slack interactive callback: invalid JSON payload"
	errFmtSlackUnsupportedType  = "slack interactive callback: unsupported type %q"
	errMsgSlackMissingActions   = "slack interactive callback: missing actions array"
	errMsgSlackMissingActor     = "slack interactive callback: missing user identifier"
	errMsgSlackInvalidDecision  = "slack interactive callback: unsupported or missing action decision"
	errMsgTeamsInvalidJSON      = "teams interactive callback: invalid JSON payload"
	errMsgTeamsMissingSubmit    = "teams interactive callback: missing Action.Submit value/data object"
	errMsgTeamsMissingActor     = "teams interactive callback: missing sender identifier"
	errMsgTeamsInvalidDecision  = "teams interactive callback: unsupported or missing action decision"
	errMsgDiscordInvalidJSON    = "discord interactive callback: invalid JSON payload"
	errFmtDiscordUnsupportedTyp = "discord interactive callback: unsupported interaction type %d"
	errMsgDiscordMissingData    = "discord interactive callback: missing component data or custom_id"
	errMsgDiscordMissingActor   = "discord interactive callback: missing actor identifier"
	errMsgDiscordInvalidDec     = "discord interactive callback: unsupported or missing action decision"
	errMsgRegistryNil           = "action parser registry is nil"
)

// Compile-time interface conformance checks.
var (
	_ ActionParser = (*SlackActionParser)(nil)
	_ ActionParser = (*TeamsActionParser)(nil)
	_ ActionParser = (*DiscordActionParser)(nil)
)

// SlackActionParser parses Slack Block Kit block_actions interactive callbacks
// (raw JSON or application/x-www-form-urlencoded payload=<json>) into InteractiveAction.
type SlackActionParser struct {
	verifier SignatureVerifier
}

// NewSlackActionParser constructs a SlackActionParser with an optional SignatureVerifier.
func NewSlackActionParser(verifier ...SignatureVerifier) *SlackActionParser {
	var v SignatureVerifier
	if len(verifier) > 0 {
		v = verifier[0]
	}
	return &SlackActionParser{verifier: v}
}

type slackBlockActionsPayload struct {
	Type      string `json:"type"`
	TriggerID string `json:"trigger_id"`
	User      *struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"user"`
	Channel *struct {
		ID string `json:"id"`
	} `json:"channel"`
	Container *struct {
		MessageTS string `json:"message_ts"`
		ThreadTS  string `json:"thread_ts"`
		ChannelID string `json:"channel_id"`
	} `json:"container"`
	Message *struct {
		TS       string `json:"ts"`
		ThreadTS string `json:"thread_ts"`
	} `json:"message"`
	Actions []struct {
		ActionID string `json:"action_id"`
		BlockID  string `json:"block_id"`
		Value    string `json:"value"`
		ActionTS string `json:"action_ts"`
	} `json:"actions"`
}

// ParseAction verifies an optional Slack signature and parses a Slack block_actions payload.
func (p *SlackActionParser) ParseAction(ctx context.Context, headers map[string]string, body []byte) (InteractiveAction, error) {
	if err := checkParserPreflight(ctx, ChannelSlack, p.verifier, headers, body); err != nil {
		return InteractiveAction{}, err
	}

	jsonBytes, err := extractSlackPayloadJSON(headers, body)
	if err != nil {
		return InteractiveAction{}, err
	}

	var payload slackBlockActionsPayload
	if err := json.Unmarshal(jsonBytes, &payload); err != nil {
		return InteractiveAction{}, errfmt.Newf(errMsgSlackInvalidJSON).Wrap(ErrInvalidAction)
	}
	if !strings.EqualFold(strings.TrimSpace(payload.Type), slackActionPayloadType) {
		return InteractiveAction{}, errfmt.Newf(errFmtSlackUnsupportedType, payload.Type).Wrap(ErrInvalidAction)
	}
	if len(payload.Actions) == 0 {
		return InteractiveAction{}, errfmt.Newf(errMsgSlackMissingActions).Wrap(ErrInvalidAction)
	}

	var actorID string
	if payload.User != nil {
		actorID = firstNonEmpty(payload.User.ID, payload.User.Username)
	}
	if actorID == "" {
		return InteractiveAction{}, errfmt.Newf(errMsgSlackMissingActor).Wrap(ErrInvalidAction)
	}

	act := payload.Actions[0]
	decision, approvalID := parseDecisionAndApproval(act.ActionID, act.Value, "", "")
	if !decision.IsValid() || ((decision == ActionApprove || decision == ActionReject) && approvalID == "") {
		return InteractiveAction{}, errfmt.Newf(errMsgSlackInvalidDecision).Wrap(ErrInvalidAction)
	}

	actionID := deriveSlackActionID(act.ActionID, act.ActionTS, approvalID)
	messageRef, threadID, channelID := extractSlackRefs(&payload)
	meta := buildSlackActionMetadata(act.BlockID, channelID, act.ActionTS)

	return InteractiveAction{
		Channel:    ChannelSlack,
		ActionID:   actionID,
		ApprovalID: approvalID,
		Decision:   decision,
		ActorID:    actorID,
		TriggerID:  strings.TrimSpace(payload.TriggerID),
		MessageRef: messageRef,
		ThreadID:   threadID,
		Metadata:   meta,
	}, nil
}

func extractSlackPayloadJSON(headers map[string]string, body []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errfmt.Newf(errMsgActionBodyEmpty).Wrap(ErrInvalidAction)
	}
	isForm := IsFormURLEncoded(lookupHeaderFold(headers, headerContentType)) ||
		(trimmed[0] != '{' && strings.HasPrefix(string(trimmed), slackFormPayloadPrefix))
	if !isForm {
		return trimmed, nil
	}
	values, err := url.ParseQuery(string(trimmed))
	if err != nil {
		return nil, errfmt.Newf(errMsgSlackFormDecode).Wrap(ErrInvalidAction)
	}
	rawJSON := strings.TrimSpace(values.Get(slackFormPayloadKey))
	if rawJSON == "" {
		return nil, errfmt.Newf(errMsgSlackMissingPayload).Wrap(ErrInvalidAction)
	}
	return []byte(rawJSON), nil
}

func deriveSlackActionID(rawActionID, actionTS, approvalID string) string {
	trimmedID := strings.TrimSpace(rawActionID)
	trimmedTS := strings.TrimSpace(actionTS)
	if trimmedTS != "" && trimmedID != "" {
		return trimmedID + actionDelimiterColon + trimmedTS
	}
	if strings.Contains(trimmedID, actionDelimiterColon) {
		return trimmedID
	}
	if trimmedID != "" && approvalID != "" {
		return trimmedID + actionDelimiterColon + approvalID
	}
	return firstNonEmpty(trimmedID, trimmedTS, approvalID)
}

func extractSlackRefs(p *slackBlockActionsPayload) (messageRef, threadID, channelID string) {
	var containerMsgTS, containerThreadTS, containerChannelID string
	if p.Container != nil {
		containerMsgTS = p.Container.MessageTS
		containerThreadTS = p.Container.ThreadTS
		containerChannelID = p.Container.ChannelID
	}
	var msgTS, msgThreadTS string
	if p.Message != nil {
		msgTS = p.Message.TS
		msgThreadTS = p.Message.ThreadTS
	}
	var topChannelID string
	if p.Channel != nil {
		topChannelID = p.Channel.ID
	}
	channelID = firstNonEmpty(containerChannelID, topChannelID)
	messageRef = firstNonEmpty(containerMsgTS, msgTS)
	threadID = firstNonEmpty(containerThreadTS, msgThreadTS, channelID)
	return messageRef, threadID, channelID
}

func buildSlackActionMetadata(blockID, channelID, actionTS string) map[string]string {
	meta := make(map[string]string)
	if v := strings.TrimSpace(blockID); v != "" {
		meta[metaKeySlackBlockID] = v
	}
	if v := strings.TrimSpace(channelID); v != "" {
		meta[metaKeySlackChannelID] = v
	}
	if v := strings.TrimSpace(actionTS); v != "" {
		meta[metaKeySlackActionTS] = v
	}
	if len(meta) == 0 {
		return nil
	}
	return meta
}

// TeamsActionParser parses Microsoft Teams Adaptive Card Action.Submit callbacks into InteractiveAction.
type TeamsActionParser struct {
	verifier SignatureVerifier
}

// NewTeamsActionParser constructs a TeamsActionParser with an optional SignatureVerifier.
func NewTeamsActionParser(verifier ...SignatureVerifier) *TeamsActionParser {
	var v SignatureVerifier
	if len(verifier) > 0 {
		v = verifier[0]
	}
	return &TeamsActionParser{verifier: v}
}

type teamsActionPayload struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ReplyToID string `json:"replyToId"`
	From      *struct {
		ID          string `json:"id"`
		AADObjectID string `json:"aadObjectId"`
		Name        string `json:"name"`
	} `json:"from"`
	Conversation *struct {
		ID string `json:"id"`
	} `json:"conversation"`
	Value map[string]any `json:"value"`
	Data  map[string]any `json:"data"`
}

// ParseAction verifies an optional Teams HMAC signature and parses a Teams Action.Submit payload.
func (p *TeamsActionParser) ParseAction(ctx context.Context, headers map[string]string, body []byte) (InteractiveAction, error) {
	if err := checkParserPreflight(ctx, ChannelTeams, p.verifier, headers, body); err != nil {
		return InteractiveAction{}, err
	}

	var payload teamsActionPayload
	if err := json.Unmarshal(bytes.TrimSpace(body), &payload); err != nil {
		return InteractiveAction{}, errfmt.Newf(errMsgTeamsInvalidJSON).Wrap(ErrInvalidAction)
	}

	submit := payload.Value
	if len(submit) == 0 {
		submit = payload.Data
	}
	if len(submit) == 0 {
		return InteractiveAction{}, errfmt.Newf(errMsgTeamsMissingSubmit).Wrap(ErrInvalidAction)
	}

	var actorID string
	if payload.From != nil {
		actorID = firstNonEmpty(payload.From.ID, payload.From.AADObjectID, payload.From.Name)
	}
	if actorID == "" {
		return InteractiveAction{}, errfmt.Newf(errMsgTeamsMissingActor).Wrap(ErrInvalidAction)
	}

	rawActionID := firstMapString(submit, teamsKeyActionID, teamsKeyActionIDCamel, teamsKeyID)
	explicitDecision := firstMapString(submit, teamsKeyDecision, teamsKeyAction)
	explicitApproval := firstMapString(submit, teamsKeyApprovalID, teamsKeyApprovalIDCamel)
	decision, approvalID := parseDecisionAndApproval(rawActionID, "", explicitDecision, explicitApproval)
	if !decision.IsValid() || ((decision == ActionApprove || decision == ActionReject) && approvalID == "") {
		return InteractiveAction{}, errfmt.Newf(errMsgTeamsInvalidDecision).Wrap(ErrInvalidAction)
	}

	actionID := firstNonEmpty(payload.ID, rawActionID)
	if actionID == "" || !strings.Contains(actionID, actionDelimiterColon) && strings.TrimSpace(payload.ID) == "" && approvalID != "" {
		actionID = string(decision) + actionDelimiterColon + approvalID
	}

	var threadID string
	if payload.Conversation != nil {
		threadID = strings.TrimSpace(payload.Conversation.ID)
	}
	meta := make(map[string]string)
	if t := strings.TrimSpace(payload.Type); t != "" {
		meta[metaKeyTeamsActivityType] = t
	}
	if threadID != "" {
		meta[metaKeyTeamsConversationID] = threadID
	}
	if len(meta) == 0 {
		meta = nil
	}

	return InteractiveAction{
		Channel:    ChannelTeams,
		ActionID:   actionID,
		ApprovalID: approvalID,
		Decision:   decision,
		ActorID:    actorID,
		TriggerID:  firstMapString(submit, teamsKeyTriggerID, teamsKeyTriggerIDCamel),
		MessageRef: firstNonEmpty(payload.ReplyToID, payload.ID),
		ThreadID:   threadID,
		Metadata:   meta,
	}, nil
}

// DiscordActionParser parses Discord MESSAGE_COMPONENT (type 3) interaction callbacks into InteractiveAction.
type DiscordActionParser struct {
	verifier SignatureVerifier
}

// NewDiscordActionParser constructs a DiscordActionParser with an optional SignatureVerifier.
func NewDiscordActionParser(verifier ...SignatureVerifier) *DiscordActionParser {
	var v SignatureVerifier
	if len(verifier) > 0 {
		v = verifier[0]
	}
	return &DiscordActionParser{verifier: v}
}

// ParseAction verifies an optional Discord Ed25519 signature and parses a Discord MESSAGE_COMPONENT payload.
func (p *DiscordActionParser) ParseAction(ctx context.Context, headers map[string]string, body []byte) (InteractiveAction, error) {
	if err := checkParserPreflight(ctx, ChannelDiscord, p.verifier, headers, body); err != nil {
		return InteractiveAction{}, err
	}

	var payload discordPayload
	if err := json.Unmarshal(bytes.TrimSpace(body), &payload); err != nil {
		return InteractiveAction{}, errfmt.Newf(errMsgDiscordInvalidJSON).Wrap(ErrInvalidAction)
	}
	if payload.Type != DiscordInteractionMessageComponent {
		return InteractiveAction{}, errfmt.Newf(errFmtDiscordUnsupportedTyp, payload.Type).Wrap(ErrInvalidAction)
	}
	if payload.Data == nil || strings.TrimSpace(payload.Data.CustomID) == "" {
		return InteractiveAction{}, errfmt.Newf(errMsgDiscordMissingData).Wrap(ErrInvalidAction)
	}

	actorID := extractDiscordSenderID(&payload)
	if actorID == "" {
		return InteractiveAction{}, errfmt.Newf(errMsgDiscordMissingActor).Wrap(ErrInvalidAction)
	}

	customID := strings.TrimSpace(payload.Data.CustomID)
	decision, approvalID := parseDecisionAndApproval(customID, "", "", "")
	if !decision.IsValid() || ((decision == ActionApprove || decision == ActionReject) && approvalID == "") {
		return InteractiveAction{}, errfmt.Newf(errMsgDiscordInvalidDec).Wrap(ErrInvalidAction)
	}

	actionID := firstNonEmpty(payload.ID, customID)
	var messageRef string
	if payload.Message != nil {
		messageRef = strings.TrimSpace(payload.Message.ID)
	}
	meta := buildDiscordBaseMetadata(&payload)
	meta[MetaKeyDiscordCustomID] = customID

	return InteractiveAction{
		Channel:    ChannelDiscord,
		ActionID:   actionID,
		ApprovalID: approvalID,
		Decision:   decision,
		ActorID:    actorID,
		TriggerID:  strings.TrimSpace(payload.ID),
		MessageRef: messageRef,
		ThreadID:   extractDiscordThreadID(&payload),
		Metadata:   meta,
	}, nil
}

// ActionParserRegistry maps normalized bridge channels to their vendor ActionParser implementations.
type ActionParserRegistry struct {
	mu      sync.RWMutex
	parsers map[Channel]ActionParser
}

// NewActionParserRegistry constructs an empty ActionParserRegistry.
func NewActionParserRegistry() *ActionParserRegistry {
	return &ActionParserRegistry{
		parsers: make(map[Channel]ActionParser),
	}
}

// DefaultActionParserRegistry returns an ActionParserRegistry pre-populated with
// the built-in Slack, Teams, and Discord interactive action parsers.
func DefaultActionParserRegistry() *ActionParserRegistry {
	reg := NewActionParserRegistry()
	for channel, parser := range map[Channel]ActionParser{
		ChannelSlack:   NewSlackActionParser(),
		ChannelTeams:   NewTeamsActionParser(),
		ChannelDiscord: NewDiscordActionParser(),
	} {
		if err := reg.Register(channel, parser); err != nil {
			logging.LogSwallowedError(err)
		}
	}
	return reg
}

// Register binds parser to channel (normalized lowercase).
func (r *ActionParserRegistry) Register(channel Channel, parser ActionParser) error {
	if r == nil {
		return errfmt.Newf(errMsgRegistryNil).Wrap(ErrInvalidAction)
	}
	return registerActionParser(&r.mu, &r.parsers, channel, parser)
}

func registerActionParser(mu *sync.RWMutex, target *map[Channel]ActionParser, channel Channel, parser ActionParser) error {
	ch := normalizeChannel(channel)
	if ch == "" {
		return errfmt.Newf(errMsgParserChannelEmpty).Wrap(ErrInvalidAction)
	}
	if parser == nil {
		return errfmt.Newf(errMsgParserNil).Wrap(ErrInvalidAction)
	}
	mu.Lock()
	if *target == nil {
		*target = make(map[Channel]ActionParser)
	}
	(*target)[ch] = parser
	mu.Unlock()
	return nil
}

// Lookup returns the ActionParser registered for channel, failing closed with ErrInvalidAction if absent.
func (r *ActionParserRegistry) Lookup(channel Channel) (ActionParser, error) {
	if r == nil {
		return nil, errfmt.Newf(errMsgRegistryNil).Wrap(ErrInvalidAction)
	}
	ch := normalizeChannel(channel)
	if ch == "" {
		return nil, errfmt.Newf(errMsgActionChannelEmpty).Wrap(ErrInvalidAction)
	}
	r.mu.RLock()
	parser, ok := r.parsers[ch]
	r.mu.RUnlock()
	if !ok || parser == nil {
		return nil, errfmt.Newf(errFmtParserNotRegistered, ch).Wrap(ErrInvalidAction)
	}
	return parser, nil
}

// Channels returns a sorted snapshot of all channels registered in the registry.
func (r *ActionParserRegistry) Channels() []Channel {
	if r == nil {
		return nil
	}
	return sortedChannelKeys(&r.mu, r.parsers)
}

// Map returns a shallow copy of the registered parsers suitable for ActionRouterConfig.Parsers.
func (r *ActionParserRegistry) Map() map[Channel]ActionParser {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make(map[Channel]ActionParser, len(r.parsers))
	for ch, p := range r.parsers {
		out[ch] = p
	}
	r.mu.RUnlock()
	return out
}

func checkParserPreflight(
	ctx context.Context,
	ch Channel,
	verifier SignatureVerifier,
	headers map[string]string,
	body []byte,
) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return errfmt.Newf(errMsgActionBodyEmpty).Wrap(ErrInvalidAction)
	}
	if len(body) > maxBridgePayloadBytes {
		return errfmt.Newf(errFmtRawPayloadTooLarge, len(body), maxBridgePayloadBytes).Wrap(ErrInvalidAction)
	}
	if verifier != nil {
		if err := verifier.Verify(WebhookVerifyInput{
			Channel: ch,
			Headers: mapToHTTPHeader(headers),
			Body:    body,
		}); err != nil {
			return err
		}
	}
	return nil
}

func parseDecisionAndApproval(rawActionID, rawValue, explicitDecision, explicitApproval string) (ActionKind, string) {
	decision := ActionKind(strings.ToLower(strings.TrimSpace(explicitDecision)))
	approvalID := strings.TrimSpace(explicitApproval)

	if !decision.IsValid() {
		if parsedKind, parsedID := splitActionToken(rawActionID); parsedKind.IsValid() {
			decision = parsedKind
			if approvalID == "" {
				approvalID = parsedID
			}
		}
	}
	if !decision.IsValid() {
		if parsedKind, parsedID := splitActionToken(rawValue); parsedKind.IsValid() {
			decision = parsedKind
			if approvalID == "" {
				approvalID = parsedID
			}
		}
	}
	if approvalID == "" {
		if _, parsedID := splitActionToken(rawActionID); parsedID != "" {
			approvalID = parsedID
		} else {
			approvalID = strings.TrimSpace(rawValue)
		}
	}
	return decision, approvalID
}

func splitActionToken(raw string) (ActionKind, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if head, tail, found := strings.Cut(trimmed, actionDelimiterColon); found {
		kind := ActionKind(strings.ToLower(strings.TrimSpace(head)))
		if kind.IsValid() {
			return kind, strings.TrimSpace(tail)
		}
		return "", ""
	}
	kind := ActionKind(strings.ToLower(trimmed))
	if kind.IsValid() {
		return kind, ""
	}
	return "", ""
}

func firstMapString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			if s, isStr := raw.(string); isStr {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func mapToHTTPHeader(headers map[string]string) http.Header {
	out := make(http.Header, len(headers))
	for k, v := range headers {
		out.Set(k, v)
	}
	return out
}

func lookupHeaderFold(headers map[string]string, key string) string {
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// IsFormURLEncoded reports whether contentType parses to application/x-www-form-urlencoded.
func IsFormURLEncoded(contentType string) bool {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, slackFormMediaType)
}
