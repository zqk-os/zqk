package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// HandleChatInject handles the chat injection tool.
// The server parameter provides session identity (GetCurrentSessionID) and
// security context (AccountID) so every JSONL event is stamped with
// agent_id and session_id — critical for multi-agent disambiguation.
func HandleChatInject(ctx context.Context, server *Server, args map[string]any, projectRoot string) (any, error) {
	message, ok := args["message"].(string)
	if !ok || message == "" {
		return nil, errfmt.Errorf("missing required parameter: message")
	}

	if projectRoot == "" {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return nil, errfmt.Errorf("failed to get working directory: %w", err)
		}
		projectRoot = cwd
	}

	// Fail-closed: require a verified authenticated identity authorized for the target seat.
	agentID, _, err := requireAuthenticatedFeedCallerFromArgs(ctx, server, args)
	if err != nil {
		return nil, err
	}

	// Session ID from the MCP session object (e.g. MCP-001).
	var sessionID string
	if server != nil {
		sessionID = server.GetCurrentSessionID()
	}

	var emitterAdapter agentfeed.EventEmitter
	if server != nil {
		if ee := server.GetEventEmitter(); ee != nil {
			emitterAdapter = NewEventEmitterAdapter(ee)
		}
	}

	res, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot:  projectRoot,
		Message:      message,
		AgentID:      agentID,
		SessionID:    sessionID,
		Sender:       agentfeed.FeedSenderIDEChat,
		EventType:    agentfeed.FeedEventTypeChat,
		SelfACK:      true,
		EventEmitter: emitterAdapter,
	})
	if err != nil {
		return nil, err
	}

	eventPath := res.EventPath
	startSize := res.StartSize

	responseMessage, found := waitForChatResponderReply(ctx, eventPath, startSize)
	if !found {
		return map[string]any{
			objects.FieldKeyStatus:    objects.ObjectStatusTimeout,
			"message":                 "Message injected, but timed out waiting for a response from the native swarm.",
			objects.FieldKeyAgentID:   agentID,
			objects.FieldKeySessionID: sessionID,
			"event_path":              eventPath,
		}, nil
	}

	result := map[string]any{
		objects.FieldKeyStatus:       objects.ObjectStatusSuccess,
		"message":                    "Received response from ZQK native swarm.",
		"response":                   responseMessage,
		objects.FieldKeyAgentID:      agentID,
		objects.FieldKeySessionID:    sessionID,
		"event_path":                 eventPath,
		objects.FieldKeyDeliveryMode: res.DeliveryMode,
		"feed_id":                    res.FeedID,
	}

	return result, nil
}

func waitForChatResponderReply(ctx context.Context, eventPath string, startSize int64) (string, bool) {
	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-readCtx.Done():
			return "", false
		case <-ticker.C:
			nextSize, response, found := pollChatResponderEvent(eventPath, startSize)
			startSize = nextSize
			if found {
				return response, true
			}
		}
	}
}

func pollChatResponderEvent(eventPath string, startSize int64) (int64, string, bool) {
	rf, err := fileutil.Open(eventPath)
	if err != nil {
		return startSize, "", false
	}
	defer func() {
		logging.LogSwallowedError(rf.Close())
	}()

	stat, err := rf.Stat()
	if err != nil || stat.Size() <= startSize {
		return startSize, "", false
	}

	if _, seekErr := rf.Seek(startSize, io.SeekStart); seekErr != nil {
		logging.LogSwallowedError(seekErr)
		return startSize, "", false
	}

	scanner := bufio.NewScanner(rf)
	scanner.Buffer(make([]byte, 0, agentfeed.DefaultCorrespondenceScanBufferSize), agentfeed.MaxCorrespondenceLineSize)
	for scanner.Scan() {
		var ev map[string]any
		if err := json.Unmarshal([]byte(scanner.Text()), &ev); err != nil {
			continue
		}
		if objects.GetString(ev, "sender") == agentfeed.FeedSenderChatResponder {
			if msg := objects.GetString(ev, "message"); msg != "" {
				return stat.Size(), msg, true
			}
		}
	}
	return stat.Size(), "", false
}

// RegisterChatInjectTool registers the chat injection tool with the server
func RegisterChatInjectTool(server *Server) {
	server.RegisterTool(
		GetToolName("chat_send"),
		"Send a chat message to the native ZQK agent chat channel. This enables IDE agents to communicate with native ZQK subagents like the Chat Responder. Messages are stamped with agent_id and session_id for multi-agent disambiguation.",
		map[string]any{
			objects.FieldKeyType: "object",
			"properties": map[string]any{
				"message": map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "The chat message or guidance to send to the ZQK native swarm.",
				},
				objects.FieldKeyAgentID: map[string]any{
					objects.FieldKeyType:        "string",
					objects.FieldKeyDescription: "Optional identifier for the calling agent (e.g. 'coordinator', 'peer-worker'). If omitted, derived from the MCP session's account ID.",
				},
			},
			"required": []string{"message"},
		},
		nil,
	)
}
