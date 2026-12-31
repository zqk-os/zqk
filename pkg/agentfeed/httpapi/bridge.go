package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	defaultBridgeEgressTimeout = 10 * time.Second
	defaultBridgeAuditLimit    = 20
	maxBridgeAuditLimit        = 100
	bridgeAuditIDPrefix        = "CMDAUD-"
	bridgeStatusDenied         = "denied"

	headerContentType           = "Content-Type"
	headerXForwardedProto       = "X-Forwarded-Proto"
	headerXForwardedHost        = "X-Forwarded-Host"
	schemeHTTP                  = "http"
	schemeHTTPS                 = "https"
	fieldKeyChannel             = "channel"
	fieldKeyExternalID          = "external_id"
	fieldKeyFromUser            = "from_user"
	fieldKeyThreadID            = "thread_id"
	fieldKeyAccountID           = "account_id"
	fieldKeyEgressDispatched    = "egress_dispatched"
	fieldKeyEgressError         = "egress_error"
	fieldKeyCommandDispatched   = "command_dispatched"
	fieldKeyCommand             = "command"
	fieldKeyDenied              = "denied"
	fieldKeyDenialCode          = "denial_code"
	fieldKeyReplyText           = "reply_text"
	fieldKeyAuditID             = "audit_id"
	fieldKeyConfigured          = "configured"
	fieldKeyCount               = "count"
	fieldKeyEntries             = "entries"
	fieldKeyCredentialsRedacted = "credentials_redacted"
	errMsgLimitPositiveInt      = "limit must be a positive integer"
)

// DispatchBridgeEgress dispatches an outbound bridge message via the configured
// EgressRouter with a bounded timeout. Fails closed when EgressRouter is nil.
func (s *Server) DispatchBridgeEgress(ctx context.Context, msg bridge.EgressMessage) error {
	if s == nil || s.cfg.EgressRouter == nil {
		return errfmt.Errorf("httpapi: bridge egress router not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := s.cfg.BridgeEgressTimeout
	if timeout <= 0 {
		timeout = defaultBridgeEgressTimeout
	}
	dispatchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.cfg.EgressRouter.Dispatch(dispatchCtx, msg)
}

type bridgePostSpec struct {
	pathPrefix      string
	channelRequired string
	readBodyErr     string
	bodyTooLarge    string
	bodyRequired    string
}

var bridgeIngressPostSpec = bridgePostSpec{
	pathPrefix:      pathBridgePrefix,
	channelRequired: "bridge channel path parameter is required",
	readBodyErr:     "read bridge payload",
	bodyTooLarge:    "bridge payload exceeds maximum allowed size (1 MiB)",
	bodyRequired:    "bridge payload is required",
}

func (s *Server) parseBridgeChannelPost(w http.ResponseWriter, r *http.Request, spec bridgePostSpec) (string, []byte, bool) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, errMsgBridgeActionMethodNotAllowed)
		return "", nil, false
	}
	channel := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, spec.pathPrefix))
	if channel == "" || strings.Contains(channel, "/") {
		writeErr(w, http.StatusBadRequest, spec.channelRequired)
		return "", nil, false
	}
	if err := validateSafeField(fieldKeyChannel, channel); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return "", nil, false
	}

	limit := s.maxPayloadBytes()
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, errfmt.Newf("%s", spec.readBodyErr).Wrap(err).Error())
		return "", nil, false
	}
	if int64(len(body)) > limit {
		writeErr(w, http.StatusRequestEntityTooLarge, spec.bodyTooLarge)
		return "", nil, false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		writeErr(w, http.StatusBadRequest, spec.bodyRequired)
		return "", nil, false
	}
	return channel, body, true
}

func (s *Server) handleBridgeIngress(w http.ResponseWriter, r *http.Request) {
	if s.cfg.BridgeSecurity == nil && !isHTTPAuthVerified(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	channel, body, ok := s.parseBridgeChannelPost(w, r, bridgeIngressPostSpec)
	if !ok {
		return
	}

	msg, parseErr := bridge.Parse(channel, body)

	binding, authStatus, authMsg, authFailed := s.authorizeBridgeIngress(r, channel, body, msg.FromUser)
	if authFailed {
		writeErr(w, authStatus, authMsg)
		return
	}

	if parseErr != nil {
		writeErr(w, http.StatusBadRequest, parseErr.Error())
		return
	}

	if binding.AccountID != "" {
		if binding.AgentID != "" {
			msg.AgentID = binding.AgentID
		} else if strings.TrimSpace(msg.AgentID) == "" {
			msg.AgentID = binding.AccountID
		}
	}

	if s.cfg.CommandDispatcher != nil {
		if _, isCmd, parseCmdErr := bridge.ParseCommand(msg.Text); isCmd || parseCmdErr != nil {
			s.handleBridgeSlashCommand(w, r, msg, binding)
			return
		}
	}

	if !validateAgentPair(w, msg.AgentID, msg.ToAgentID) {
		return
	}

	in, err := bridge.ToSteerInput(s.cfg.ProjectRoot, msg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if binding.AccountID != "" {
		in.Sender = binding.AccountID
		if binding.PersonaRef != "" {
			in.PersonaRef = binding.PersonaRef
		}
	}
	if in.AgentID == "" {
		in.AgentID = defaultAgentID
	}
	if err := s.checkReceiverAllowList(in.Sender, in.EventType); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}

	threadRec, hasThread, threadCreated, threadErr := resolveBridgeIngressThread(s.cfg.ThreadStore, msg)
	if threadErr != nil {
		writeErr(w, http.StatusBadRequest, classifyBridgeThreadError(threadErr))
		return
	}
	if hasThread {
		in.FeedThreadID = threadRec.FeedThreadID
		in.Metadata = buildIngressFeedMetadata(threadRec, threadCreated)
	}

	res, err := agentfeed.AppendEvent(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	out := s.buildBridgeIngressResponse(r.Context(), msg, binding, in, res, threadRec, hasThread, threadCreated)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) authorizeBridgeIngress(
	r *http.Request,
	channel string,
	body []byte,
	senderID string,
) (bridge.IdentityBinding, int, string, bool) {
	if s.cfg.BridgeSecurity == nil {
		return bridge.IdentityBinding{}, 0, "", false
	}
	var formParams url.Values
	if isFormURLEncoded(r.Header.Get(headerContentType)) {
		if parsed, qerr := url.ParseQuery(string(body)); qerr == nil {
			formParams = parsed
		}
	}
	verifyInput := bridge.WebhookVerifyInput{
		Channel:    bridge.Channel(strings.ToLower(channel)),
		Headers:    r.Header,
		Body:       body,
		RequestURL: resolveBridgeRequestURL(r),
		FormParams: formParams,
		SenderID:   senderID,
	}
	binding, authErr := s.cfg.BridgeSecurity.Authorize(verifyInput)
	if authErr != nil {
		status, clientMsg := classifyBridgeAuthError(authErr)
		return bridge.IdentityBinding{}, status, clientMsg, true
	}
	return binding, 0, "", false
}

func (s *Server) buildBridgeIngressResponse(
	ctx context.Context,
	msg bridge.IngressMessage,
	binding bridge.IdentityBinding,
	in agentfeed.AppendEventInput,
	res agentfeed.AppendEventResult,
	threadRec bridge.ThreadRecord,
	hasThread bool,
	threadCreated bool,
) map[string]any {
	out := map[string]any{
		objects.FieldKeyStatus:       objects.ObjectStatusSuccess,
		agentfeed.JSONFieldEventID:   res.EventID,
		agentfeed.JSONFieldFeedID:    res.FeedID,
		agentfeed.JSONFieldEventPath: res.EventPath,
		objects.FieldKeyDeliveryMode: res.DeliveryMode,
		agentfeed.JSONFieldAgentID:   in.AgentID,
		agentfeed.JSONFieldSender:    in.Sender,
		objects.FieldKeyEventType:    in.EventType,
		fieldKeyChannel:              string(msg.Channel),
	}
	if msg.ExternalID != "" {
		out[fieldKeyExternalID] = msg.ExternalID
	}
	if msg.FromUser != "" {
		out[fieldKeyFromUser] = msg.FromUser
	}
	if msg.ThreadID != "" {
		out[fieldKeyThreadID] = msg.ThreadID
	}
	if hasThread {
		out[agentfeed.JSONFieldFeedThreadID] = threadRec.FeedThreadID
		out[agentfeed.JSONFieldThreadCreated] = threadCreated
	}
	if in.InReplyTo != "" {
		out[agentfeed.JSONFieldInReplyTo] = in.InReplyTo
	}
	if binding.AccountID != "" {
		out[fieldKeyAccountID] = binding.AccountID
		if binding.PersonaRef != "" {
			out[objects.FieldKeyPersonaRef] = binding.PersonaRef
		}
	}

	s.attachPeerWake(ctx, out, in.Message, in.AgentID, in.ToAgentID, res)

	if s.cfg.EgressRouter != nil && s.cfg.BridgeReplyHook != nil {
		if reply := s.cfg.BridgeReplyHook(ctx, msg, binding, res.EventID); reply != nil {
			if hasThread && s.cfg.ThreadStore != nil {
				bridge.AttachReplyThreadContext(s.cfg.ThreadStore, reply, threadRec.FeedThreadID)
			}
			if derr := s.DispatchBridgeEgress(ctx, *reply); derr != nil {
				out[fieldKeyEgressDispatched] = false
				out[fieldKeyEgressError] = derr.Error()
			} else {
				out[fieldKeyEgressDispatched] = true
			}
		}
	}
	return out
}

func (s *Server) handleBridgeSlashCommand(w http.ResponseWriter, r *http.Request, msg bridge.IngressMessage, binding bridge.IdentityBinding) {
	var identityPtr *bridge.IdentityBinding
	if binding.AccountID != "" {
		bCopy := binding
		identityPtr = &bCopy
	}
	cmdReq := bridge.NewCommandRequestFromIngress(msg, true, identityPtr)
	cmdRes, dispatchErr := s.cfg.CommandDispatcher.Dispatch(r.Context(), cmdReq)
	if dispatchErr != nil && strings.TrimSpace(cmdRes.ReplyText) == "" {
		cmdRes.ReplyText = dispatchErr.Error()
	}

	auditID := buildBridgeCommandAuditID(cmdRes.AuditEntry)
	replyText := bridge.RedactString(cmdRes.ReplyText)
	status := objects.ObjectStatusSuccess
	if cmdRes.Denied {
		status = bridgeStatusDenied
	}

	out := map[string]any{
		objects.FieldKeyStatus:    status,
		fieldKeyCommandDispatched: true,
		fieldKeyCommand:           string(cmdRes.Command.Name),
		fieldKeyDenied:            cmdRes.Denied,
		fieldKeyDenialCode:        string(cmdRes.DenialCode),
		fieldKeyReplyText:         replyText,
		fieldKeyAuditID:           auditID,
		fieldKeyChannel:           string(cmdRes.Channel),
	}
	if cmdRes.ThreadID != "" {
		out[fieldKeyThreadID] = cmdRes.ThreadID
	}
	if binding.AccountID != "" {
		out[fieldKeyAccountID] = binding.AccountID
		if binding.PersonaRef != "" {
			out[objects.FieldKeyPersonaRef] = binding.PersonaRef
		}
	}

	if s.cfg.EgressRouter != nil && strings.TrimSpace(replyText) != "" {
		reply := cmdRes.Reply
		reply.Text = replyText
		egressMsg := reply.ToEgressMessage(auditID)
		if derr := s.DispatchBridgeEgress(r.Context(), egressMsg); derr != nil {
			out[fieldKeyEgressDispatched] = false
			out[fieldKeyEgressError] = bridge.RedactString(derr.Error())
		} else {
			out[fieldKeyEgressDispatched] = true
		}
	}

	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleBridgeCommandsAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	limit := defaultBridgeAuditLimit
	if raw := strings.TrimSpace(r.URL.Query().Get(queryParamLimit)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeErr(w, http.StatusBadRequest, errMsgLimitPositiveInt)
			return
		}
		if n > maxBridgeAuditLimit {
			n = maxBridgeAuditLimit
		}
		limit = n
	}

	if s.cfg.CommandDispatcher == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			objects.FieldKeyStatus:      objects.ObjectStatusSuccess,
			fieldKeyConfigured:          false,
			fieldKeyCount:               0,
			fieldKeyCredentialsRedacted: true,
			fieldKeyEntries:             []bridge.CommandAuditEntry{},
		})
		return
	}

	redacted := redactCommandAuditEntries(s.cfg.CommandDispatcher.RecentAudit(limit))
	writeJSON(w, http.StatusOK, map[string]any{
		objects.FieldKeyStatus:      objects.ObjectStatusSuccess,
		fieldKeyConfigured:          true,
		fieldKeyCount:               len(redacted),
		fieldKeyCredentialsRedacted: true,
		fieldKeyEntries:             redacted,
	})
}

func buildBridgeCommandAuditID(entry bridge.CommandAuditEntry) string {
	ts := entry.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return bridgeAuditIDPrefix + strconv.FormatInt(ts.UnixNano(), 10)
}

func redactCommandAuditEntries(entries []bridge.CommandAuditEntry) []bridge.CommandAuditEntry {
	out := make([]bridge.CommandAuditEntry, len(entries))
	for i, e := range entries {
		e.ThreadID = bridge.RedactString(e.ThreadID)
		e.ExternalID = bridge.RedactString(e.ExternalID)
		e.SenderID = bridge.RedactString(e.SenderID)
		e.AccountID = bridge.RedactString(e.AccountID)
		e.TargetID = bridge.RedactString(e.TargetID)
		e.Error = bridge.RedactString(e.Error)
		out[i] = e
	}
	return out
}

func isFormURLEncoded(contentType string) bool {
	return bridge.IsFormURLEncoded(contentType)
}

func resolveBridgeRequestURL(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	if r.URL.Scheme != "" && r.URL.Host != "" {
		return r.URL.String()
	}
	// Forwarded headers are client-controlled unless a trusted proxy is configured.
	// Signature verification uses the connection scheme and the request Host only.
	scheme := schemeHTTP
	if r.TLS != nil {
		scheme = schemeHTTPS
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return r.URL.String()
	}
	return scheme + "://" + host + r.URL.RequestURI()
}

func classifyBridgeAuthError(err error) (int, string) {
	switch {
	case errors.Is(err, bridge.ErrSenderNotAllowed):
		return http.StatusForbidden, "forbidden: sender not allowlisted"
	case errors.Is(err, bridge.ErrReplayWindowExpired):
		return http.StatusUnauthorized, "unauthorized: webhook timestamp outside replay window"
	case errors.Is(err, bridge.ErrMissingTimestamp):
		return http.StatusUnauthorized, "unauthorized: missing replay timestamp"
	case errors.Is(err, bridge.ErrInvalidTimestamp):
		return http.StatusUnauthorized, "unauthorized: malformed replay timestamp"
	case errors.Is(err, bridge.ErrMissingSignature):
		return http.StatusUnauthorized, "unauthorized: missing webhook signature"
	case errors.Is(err, bridge.ErrInvalidSignature):
		return http.StatusUnauthorized, "unauthorized: invalid webhook signature"
	case errors.Is(err, bridge.ErrMissingSecret):
		return http.StatusUnauthorized, "unauthorized: webhook signing secret not configured"
	case errors.Is(err, bridge.ErrVerifierNotConfigured):
		return http.StatusUnauthorized, "unauthorized: bridge channel verifier not configured"
	default:
		return http.StatusUnauthorized, "unauthorized: bridge security verification failed"
	}
}
