package httpapi

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

func (s *Server) handleBridgeIngress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	rawChannel := strings.TrimPrefix(r.URL.Path, pathBridgePrefix)
	channel := strings.TrimSpace(rawChannel)
	if channel == "" || strings.Contains(channel, "/") {
		writeErr(w, http.StatusBadRequest, "bridge channel path parameter is required")
		return
	}
	if err := validateSafeField("channel", channel); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, errfmt.Newf("read bridge payload").Wrap(err).Error())
		return
	}
	if len(body) > maxBodyBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "bridge payload exceeds maximum allowed size (1 MiB)")
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		writeErr(w, http.StatusBadRequest, "bridge payload is required")
		return
	}

	msg, err := bridge.Parse(channel, body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !validateAgentPair(w, msg.AgentID, msg.ToAgentID) {
		return
	}

	in, err := bridge.ToSteerInput(s.cfg.ProjectRoot, msg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.AgentID == "" {
		in.AgentID = defaultAgentID
	}

	res, err := agentfeed.AppendEvent(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	out := map[string]any{
		objects.FieldKeyStatus:       objects.ObjectStatusSuccess,
		agentfeed.JSONFieldEventID:   res.EventID,
		agentfeed.JSONFieldFeedID:    res.FeedID,
		agentfeed.JSONFieldEventPath: res.EventPath,
		objects.FieldKeyDeliveryMode: res.DeliveryMode,
		agentfeed.JSONFieldAgentID:   in.AgentID,
		agentfeed.JSONFieldSender:    in.Sender,
		objects.FieldKeyEventType:    in.EventType,
		"channel":                    string(msg.Channel),
	}
	if msg.ExternalID != "" {
		out["external_id"] = msg.ExternalID
	}
	if msg.FromUser != "" {
		out["from_user"] = msg.FromUser
	}
	if msg.ThreadID != "" {
		out["thread_id"] = msg.ThreadID
	}
	if in.InReplyTo != "" {
		out[agentfeed.JSONFieldInReplyTo] = in.InReplyTo
	}

	s.attachPeerWake(r.Context(), out, in.Message, in.AgentID, in.ToAgentID, res)
	writeJSON(w, http.StatusOK, out)
}
