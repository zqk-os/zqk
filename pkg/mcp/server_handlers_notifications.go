package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func (s *Server) rolePrefixFromContext(ctx context.Context) string {
	secCtx := s.effectiveSecurityContext(ctx)
	if secCtx == nil {
		return emptyValue
	}
	roles := secCtx.GetRoles()
	if len(roles) == 0 {
		return emptyValue
	}
	return strings.Join(roles, "_") + "_"
}

func (s *Server) ensureNotificationClientID(ctx context.Context) (clientID string, wasNewClient bool) {
	withWave4SystemLock(&s.clientIDMu, LockNameMcpServerNotificationInitialized, func() {
		wasNewClient = s.clientID == emptyValue
		currentClientID := s.clientID

		// Only add role prefix to generated client IDs ("client_*"), preserving client-provided IDs.
		if currentClientID != emptyValue && strings.HasPrefix(currentClientID, "client_") && !strings.Contains(currentClientID, "_client_") {
			if rolePrefix := s.rolePrefixFromContext(ctx); rolePrefix != emptyValue {
				s.clientID = fmt.Sprintf("%s%s", rolePrefix, currentClientID)
			}
		} else if currentClientID == emptyValue {
			rolePrefix := s.rolePrefixFromContext(ctx) + DefaultClientIDPrefix
			s.clientID = fmt.Sprintf("%s%d_%d", rolePrefix, time.Now().UnixNano(), time.Now().Unix())
		}
		clientID = s.clientID
	})
	return clientID, wasNewClient
}

func (s *Server) maybeSwitchToClientTrace(logClientID string) {
	config := s.GetConfig()
	traceEnabled := false
	if config != nil {
		traceEnabled = config.MCPServer.Trace.Enabled
	}
	if traceEnv := zqkenv.MCPTrace().Get(); traceEnv != emptyValue {
		traceEnabled = traceEnv != "0" && traceEnv != "false" && traceEnv != "off" && traceEnv != "no"
	}
	if traceEnabled {
		s.switchToClientSpecificTrace(logClientID)
	}
}

// handleNotificationInitialized handles the notifications/initialized notification
// This is the trigger to establish a unique client ID for notification routing
// Notifications are fire-and-forget, so we return nil and handle internally
func (s *Server) handleNotificationInitialized(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
	if s.multiClient.Load() {
		s.clientInitialized.Store(true)
		s.traceLogf("[MCP_INFO] Client initialized notification processed: client_id=%s", s.effectiveClientID(ctx))
		return nil, &NotificationSentinel{}
	}

	// Record event (before client ID is set, so we'll use the connecting ID)
	eventCtx := s.getClientEventContext()
	connectingClientID := eventCtx.GetClientID()
	if connectingClientID == emptyValue {
		connectingClientID = fmt.Sprintf("connecting_%d", time.Now().UnixNano())
	}
	eventCtx.RecordEventWithClientID("notification_initialized", connectingClientID, map[string]any{})

	clientID, wasNewClient := s.ensureNotificationClientID(ctx)

	// Flush buffered events now that clientID is available
	sequenceID := s.getOrCreateSequenceID()
	if metricsStore := s.GetClientMetricsStore(); metricsStore != nil {
		if err := metricsStore.UpdateClientID(sequenceID, clientID); err != nil {
			s.traceLogf("[MCP_DEBUG] Non-critical metrics client ID update error: %v", err)
		}
	}

	logClientID := s.getClientIDWithRole()
	if logClientID == emptyValue {
		logClientID = clientID
	}

	if wasNewClient {
		s.maybeSwitchToClientTrace(logClientID)
	}

	// Client is now ready - mark MCP handshake complete so server-initiated notifications are permitted.
	s.clientInitialized.Store(true)
	s.traceLogf("[MCP_INFO] Client initialized notification processed: client_id=%s", logClientID)

	return nil, &NotificationSentinel{}
}

// handleNotificationCancelled handles the notifications/cancelled notification.
// If requestId is present, the in-flight operation is cancelled so the server stops
// blocking on that request (e.g. tool call subprocess is killed and handler returns).
func (s *Server) handleNotificationCancelled(_ context.Context, _ string, params json.RawMessage) (any, error) {
	var cancelParams CancelledParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &cancelParams); err != nil {
			s.traceLogf("[MCP_DEBUG] Ignoring malformed notifications/cancelled params: %v", err)
		}
	}

	// Record event using context object
	eventCtx := s.getClientEventContext()
	eventCtx.RecordEvent("notification_cancelled", map[string]any{
		objects.FieldKeyReason: cancelParams.Reason,
	})

	// Cancel in-flight operation by request ID so we stop blocking (subprocess killed, handler returns)
	if cancelParams.RequestID != nil {
		reqID := fmt.Sprintf("%v", cancelParams.RequestID)
		if s.operationTracker != nil && s.operationTracker.CancelOperation(reqID) {
			s.traceLogf("[MCP_DEBUG] Cancelled in-flight operation: request_id=%s reason=%s", reqID, cancelParams.Reason)
		}
	}

	if strings.EqualFold(cancelParams.Reason, "client_shutdown") {
		s.RequestShutdown("client requested shutdown via cancellation")
	}

	// No response needed for notifications
	return nil, &NotificationSentinel{}
}
