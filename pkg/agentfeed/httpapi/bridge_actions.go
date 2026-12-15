package httpapi

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	errMsgBridgeActionMethodNotAllowed = "POST required"
	errMsgBridgeActionSecurityUnset    = "unauthorized: bridge security gate not configured"
	errMsgBridgeActionRouterUnset      = "bridge action router not configured"
	errMsgBridgeActionChannelRequired  = "bridge action channel path parameter is required"
	errMsgBridgeActionReadBody         = "read bridge action payload"
	errMsgBridgeActionBodyTooLarge     = "bridge action payload exceeds maximum allowed size (1 MiB)"
	errMsgBridgeActionBodyRequired     = "bridge action payload is required"
	errMsgBridgeActionUnauthorized     = "forbidden: actor is not authorized for interactive action"
	errMsgBridgeActionNotFound         = "not found: approval target not found or expired"
	errMsgBridgeActionConflict         = "conflict: conflicting decision for already-resolved approval"
	errMsgBridgeActionInternal         = "internal error routing interactive action"
)

func (s *Server) handleBridgeAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, errMsgBridgeActionMethodNotAllowed)
		return
	}

	rawChannel := strings.TrimPrefix(r.URL.Path, pathBridgeActionsPrefix)
	channel := strings.TrimSpace(rawChannel)
	if channel == "" || strings.Contains(channel, "/") {
		writeErr(w, http.StatusBadRequest, errMsgBridgeActionChannelRequired)
		return
	}
	if err := validateSafeField(fieldKeyChannel, channel); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, errfmt.Newf(errMsgBridgeActionReadBody).Wrap(err).Error())
		return
	}
	if len(body) > maxBodyBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, errMsgBridgeActionBodyTooLarge)
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		writeErr(w, http.StatusBadRequest, errMsgBridgeActionBodyRequired)
		return
	}

	ch := bridge.Channel(strings.ToLower(channel))
	if s.cfg.BridgeSecurity == nil {
		writeErr(w, http.StatusUnauthorized, errMsgBridgeActionSecurityUnset)
		return
	}
	verifyInput := bridge.WebhookVerifyInput{
		Channel:    ch,
		Headers:    r.Header,
		Body:       body,
		RequestURL: resolveBridgeRequestURL(r),
	}
	if verifyErr := s.cfg.BridgeSecurity.VerifySignature(verifyInput); verifyErr != nil {
		status, clientMsg := classifyBridgeAuthError(verifyErr)
		writeErr(w, status, clientMsg)
		return
	}

	if s.cfg.ActionRouter == nil {
		writeErr(w, http.StatusServiceUnavailable, errMsgBridgeActionRouterUnset)
		return
	}

	headers := flattenHTTPHeaders(r.Header)
	res, routeErr := s.routeVerifiedBridgeAction(r, ch, headers, body)
	if routeErr != nil {
		status, clientMsg := classifyBridgeActionError(routeErr)
		writeErr(w, status, clientMsg)
		return
	}
	writeJSON(w, http.StatusOK, redactActionResult(res))
}

func (s *Server) routeVerifiedBridgeAction(
	r *http.Request,
	ch bridge.Channel,
	headers map[string]string,
	body []byte,
) (bridge.ActionResult, error) {
	parsers := s.cfg.ActionParsers
	if parsers == nil {
		parsers = bridge.DefaultActionParserRegistry()
	}
	if parser, lookupErr := parsers.Lookup(ch); lookupErr == nil {
		action, parseErr := parser.ParseAction(r.Context(), headers, body)
		if parseErr != nil {
			return bridge.ActionResult{}, parseErr
		}
		if action.Channel == "" {
			action.Channel = ch
		}
		return s.cfg.ActionRouter.Route(r.Context(), action)
	}
	return s.cfg.ActionRouter.RouteRaw(r.Context(), ch, headers, body)
}

func redactActionResult(res bridge.ActionResult) bridge.ActionResult {
	res.ApprovalID = bridge.RedactString(res.ApprovalID)
	res.Message = bridge.RedactString(res.Message)
	return res
}

func flattenHTTPHeaders(hdr http.Header) map[string]string {
	if len(hdr) == 0 {
		return nil
	}
	out := make(map[string]string, len(hdr))
	for k, vals := range hdr {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}

func classifyBridgeActionError(err error) (int, string) {
	switch {
	case isBridgeSignatureError(err):
		return classifyBridgeAuthError(err)
	case errors.Is(err, bridge.ErrUnauthorizedActionActor):
		return http.StatusForbidden, errMsgBridgeActionUnauthorized
	case errors.Is(err, bridge.ErrActionApprovalNotFound):
		return http.StatusNotFound, errMsgBridgeActionNotFound
	case errors.Is(err, bridge.ErrActionConflict):
		return http.StatusConflict, errMsgBridgeActionConflict
	case errors.Is(err, bridge.ErrInvalidAction):
		return http.StatusBadRequest, bridge.RedactString(err.Error())
	default:
		return http.StatusInternalServerError, errMsgBridgeActionInternal
	}
}

func isBridgeSignatureError(err error) bool {
	return errors.Is(err, bridge.ErrMissingSignature) ||
		errors.Is(err, bridge.ErrInvalidSignature) ||
		errors.Is(err, bridge.ErrMissingTimestamp) ||
		errors.Is(err, bridge.ErrInvalidTimestamp) ||
		errors.Is(err, bridge.ErrReplayWindowExpired) ||
		errors.Is(err, bridge.ErrMissingSecret) ||
		errors.Is(err, bridge.ErrVerifierNotConfigured)
}
