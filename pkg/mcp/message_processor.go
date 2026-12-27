package mcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// MessageProcessor coordinates message reading, processing, and response handling
// This provides thread-safe operations and clear separation of concerns
type MessageProcessor struct {
	server                 *Server
	handler                Handler
	transport              Transport
	authenticated          atomic.Bool
	connState              *mcpConnectionState
	messagesProcessedTotal atomic.Int64
	processErrorsTotal     atomic.Int64
}

// GetMessageProcessorStats returns lifetime counters for messages processed and process errors.
func (mp *MessageProcessor) GetMessageProcessorStats() (processed, errors int64) {
	if mp == nil {
		return 0, 0
	}
	return mp.messagesProcessedTotal.Load(), mp.processErrorsTotal.Load()
}

// NewMessageProcessor creates a new message processor
func NewMessageProcessor(server *Server, handler Handler, transport Transport) *MessageProcessor {
	return &MessageProcessor{
		server:    server,
		handler:   handler,
		transport: transport,
		connState: newMCPConnectionState(),
	}
}

// SetTLSConnectionState binds the verified TLS connection state to this processor's connection context.
func (mp *MessageProcessor) SetTLSConnectionState(state *tls.ConnectionState) {
	if mp == nil || mp.connState == nil {
		return
	}
	mp.connState.setTLSConnectionState(state)
}

// ReadResult represents the result of a message read operation
type ReadResult struct {
	Msg    []byte
	Format *MessageFormat
	Err    error
}

// ReadMessageAsync reads a message asynchronously with panic recovery
func (mp *MessageProcessor) ReadMessageAsync(reader *bufio.Reader) <-chan ReadResult {
	resultChan := make(chan ReadResult, 1)
	goroutinelabels.NewGoroutine("mcp_message_reader", "reading MCP message asynchronously").
		WithPanicHandler(func(r any) {
			stackTrace := string(debug.Stack())
			err := errfmt.Errorf("panic in transport.ReadMessage: %v\n\nStack trace:\n%s", r, stackTrace)
			resultChan <- ReadResult{Msg: nil, Format: nil, Err: err}
		}).
		StartSimple(func() {
			msg, format, err := mp.transport.ReadMessage(reader)
			resultChan <- ReadResult{Msg: msg, Format: format, Err: err}
		})
	return resultChan
}

// ProcessMessage processes a received message and returns a response
func (mp *MessageProcessor) ProcessMessage(ctx context.Context, msg []byte, format *MessageFormat, writer *bufio.Writer, baseCtx context.Context, operationTracker *OperationTracker) error {
	mp.messagesProcessedTotal.Add(1)
	err := mp.doProcessMessage(ctx, msg, format, writer, baseCtx, operationTracker)
	if err != nil {
		mp.processErrorsTotal.Add(1)
	}
	return err
}

func (mp *MessageProcessor) doProcessMessage(ctx context.Context, msg []byte, format *MessageFormat, writer *bufio.Writer, baseCtx context.Context, operationTracker *OperationTracker) error {
	// Update transport state (thread-safe).
	// dials (feed steer PublishDaemonEvent) must not steal IDE's transportWriter.
	runInSystemLock(&mp.server.transportMu, LockNameMcpMessageProcessorUpdateTransport, func() {
		if mp.server.multiClient.Load() {
			if mp.server.transportWriter == nil {
				mp.server.transportFormat = format
				mp.server.transportWriter = writer
			}
			return
		}
		mp.server.transportFormat = format
		mp.server.transportWriter = writer
	})

	// Update client connection (thread-safe)
	mp.updateClientConnection(writer, format)

	// Unmarshal request
	req, parseErr := UnmarshalRequest(msg)
	if parseErr != nil {
		return mp.handleParseError(parseErr, format, writer)
	}

	// Create request-specific context with tracking
	reqID := fmt.Sprintf("%v", req.ID)
	if baseCtx != nil && baseCtx.Err() != nil {
		mp.server.traceLogf("[MCP_ERROR] ProcessMessage baseCtx already done method=%s id=%s err=%v", req.Method, reqID, baseCtx.Err())
	}
	reqCtx, cancel := operationTracker.StartOperation(reqID, req.Method, baseCtx)
	defer cancel()
	if reqCtx.Err() != nil {
		mp.server.traceLogf("[MCP_ERROR] ProcessMessage reqCtx already done method=%s id=%s err=%v", req.Method, reqID, reqCtx.Err())
	}

	// Refresh mcp_session last_activity lease (throttled persist; non-blocking).
	TouchSessionLastActivity(mp.server)

	// Handle notification vs request
	// Notifications have null ID
	if req.ID == nil {
		return mp.handleNotification(reqCtx, req)
	}

	return mp.handleRequest(reqCtx, req, format, writer, operationTracker)
}

// updateClientConnection updates client connection state (thread-safe)
func (mp *MessageProcessor) updateClientConnection(writer *bufio.Writer, format *MessageFormat) {
	// Check if shutdown is in progress - if so, skip client connection update to avoid deadlock
	if mp.server.isShuttingDown() {
		return // Don't update client connections during shutdown
	}

	var currentClientID string
	if mp.server.multiClient.Load() && mp.connState != nil {
		currentClientID = mp.connState.getClientID()
	}
	if currentClientID == emptyValue {
		currentClientID = mp.readServerClientID(LockNameMcpMessageProcessorUpdateClientConnection)
	}

	if currentClientID == emptyValue {
		return
	}

	// For write operations, we still need direct lock access (write lock)
	// But we check shutdown first to avoid deadlock
	if mp.server.isShuttingDown() {
		return
	}

	runInSystemLock(&mp.server.clientsMu, LockNameMcpMessageProcessorUpdateClientConnectionWrite, func() {
		// Final shutdown check after acquiring write lock
		if mp.server.isShuttingDown() {
			return
		}

		if client, exists := mp.server.clients[currentClientID]; exists {
			// Multi-client TCP shares one Server.clientID. Always bind Writer to the
			// connection currently processing a message so reconnect after EOF works.
			// Responses still route only when queue.Writer matches this connection
			// (queueForConnectionWriter) so a brief ephemeral dial cannot enqueue onto
			// IDE's socket. TRACK: remove when
			// per-connection Server isolates client identity.
			if mp.server.multiClient.Load() && client.Writer != nil && client.Writer != writer {
				mp.server.traceLogf("[MCP_DEBUG] multi-client: rebinding Writer for client_id=%s (reconnect or peer dial)", currentClientID)
			}
			client.Writer = writer
			client.Format = format
			client.LastSeen = time.Now()
			if mp.connState != nil {
				if connSec := mp.connState.getSecurityContext(); connSec != nil {
					client.SecCtx = connSec
				}
			}
			mp.ensureClientQueue(client, writer, format)
		} else {
			// Register new client connection
			mp.registerNewClient(currentClientID, writer, format)
		}
	})
}

func (mp *MessageProcessor) readServerClientID(lockName string) string {
	var clientID string
	runInSystemRLock(&mp.server.clientIDMu, lockName, func() {
		clientID = mp.server.clientID
	})
	return clientID
}

// ensureClientQueue ensures a client has a live message queue bound to writer.
func (mp *MessageProcessor) ensureClientQueue(client *ClientConnection, writer *bufio.Writer, format *MessageFormat) {
	// Multi-client: one queue per TCP writer (shared with sendResponse path).
	if mp.server.multiClient.Load() {
		client.Queue = mp.server.queueForWriter(writer, format)
		return
	}
	if client.Queue != nil && client.Queue.IsActive() {
		client.Queue.UpdateWriter(writer, format)
		return
	}
	// Prior session marked the queue inactive (or writerLoop died). Replace
	// without Stop()-wait under clientsMu — that deadlocks welcome callbacks.
	if client.Queue != nil {
		client.Queue.Abandon()
	}
	// Bind to the single per-writer connection queue so responses, parse errors,
	// notifications, and broadcasts serialize through one writerLoop on writer.
	client.Queue = mp.server.queueForWriter(writer, format)
}

// registerNewClient registers a new client connection. Respects server max_clients limit (0 = unlimited).
func (mp *MessageProcessor) registerNewClient(clientID string, writer *bufio.Writer, format *MessageFormat) {
	if mp.server.maxClients > 0 && len(mp.server.clients) >= mp.server.maxClients {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Warn("mcp: max clients reached, not registering new client").
			String("client_id", clientID).
			Int("max_clients", mp.server.maxClients).
			Log()
		return
	}
	queue := mp.server.queueForWriter(writer, format)
	var connSec *pkgctx.SecurityContext
	if mp.connState != nil {
		connSec = mp.connState.getSecurityContext()
	}
	mp.server.clients[clientID] = &ClientConnection{
		ID:       clientID,
		Writer:   writer,
		Format:   format,
		LastSeen: time.Now(),
		Queue:    queue,
		SecCtx:   connSec,
	}
}

// handleParseError handles parse errors
// CRITICAL: Must use message queue to prevent interleaving with other writes
func (mp *MessageProcessor) handleParseError(parseErr error, format *MessageFormat, writer *bufio.Writer) error {
	resp := NewErrorResponse(nil, ParseError, "Parse error", nil)
	data, err := resp.Marshal()
	if err != nil {
		return errfmt.Newf("failed to marshal parse error response").Wrap(err)
	}

	queue := mp.queueForConnectionWriter(writer, format)
	if queue != nil {
		// Parse error responses are high priority - they must be sent immediately
		if !queue.Enqueue(data, format, "high", nil) {
			if !queue.IsActive() {
				// Queue inactive - fallback to direct write
				mp.server.traceLogf("[MCP_WARN] Parse error response queue inactive, writing directly")
				if writeErr := mp.transport.WriteMessage(writer, data, format); writeErr != nil {
					return errfmt.Newf("failed to write parse error response (direct fallback)").Wrap(writeErr)
				}
			} else {
				// Queue full and active. Writing directly would block the ServeLoop and deadlock.
				// We must drop the response and disconnect the client, because a full queue means
				// the client is not reading from the TCP socket.
				err := errfmt.Errorf("client queue full, dropping parse error response to avoid deadlock")
				mp.server.traceLogf("[MCP_ERR] %v", err)
				mp.server.shutdownOnConnectionFault(err.Error())
				return err
			}
		}
		// Response queued successfully
		return nil // Continue serving after parse error
	}

	// No queue for this connection — write on the request writer (multi-client reconnect /
	// ephemeral dial must not steal another client's queue).
	mp.server.traceLogf("[MCP_WARN] No message queue available for parse error response, writing directly (this may cause interleaving)")
	if writeErr := mp.transport.WriteMessage(writer, data, format); writeErr != nil {
		return errfmt.Newf("failed to write parse error response").Wrap(writeErr)
	}
	return nil // Continue serving after parse error
}

func (mp *MessageProcessor) recoverHandlerPanic(kind, method string, requestID any, r any) error {
	stackTrace := string(debug.Stack())
	panicErr := errfmt.Errorf("panic in %s handler: %v\n\nStack trace:\n%s", kind, r, stackTrace)
	mp.server.traceLogf("[MCP_ERROR] "+strutil.GlyphFailure+" PANIC in %s handler: method=%s, error=%v", kind, method, panicErr)
	fields := map[string]any{
		objects.FieldKeyMethod: method,
		"panic":                fmt.Sprintf("%v", r),
		"stack_trace":          stackTrace,
		logMapKeyComponent:     "mcp_server",
	}
	if requestID != nil {
		fields["request_id"] = requestID
	}
	if logErr := mp.server.SendLogError(fmt.Sprintf("Panic in %s handler", kind), fields); logErr != nil {
		mp.server.traceLogf("[MCP_DEBUG] best-effort panic log emission failed: method=%s err=%v", method, logErr)
	}
	return panicErr
}

// handleNotification handles a notification (no response)
func (mp *MessageProcessor) handleNotification(ctx context.Context, req *JSONRPCRequest) error {
	// CRITICAL: Do NOT call SendLogDebug here - it queues a log notification
	// that can interleave with response writes, causing JSON parsing errors
	// Use traceLogf instead (doesn't go through message queue)
	mp.server.traceLogf("[MCP_DEBUG] Notification received: method=%s", req.Method)

	// Fail closed on unauthenticated TLS/mTLS event injection in multiClient mode.
	if mp.server != nil && mp.server.multiClient.Load() && !mp.authenticated.Load() && req.Method == notificationMethodEvent {
		if mp.connState != nil && mp.connState.getTLSConnectionState() != nil {
			mp.server.traceLogf("[MCP_WARN] Rejected unauthenticated TLS/mTLS notification: method=%s", req.Method)
			return nil
		}
	}

	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = mp.recoverHandlerPanic("notification", req.Method, nil, r)
			}
		}()
		_, err = mp.handler.Handle(mp.attachConnectionContext(ctx), req.Method, req.Params)
	}()

	var sentinel *NotificationSentinel
	if errors.As(err, &sentinel) {
		// CRITICAL: Do NOT call SendLogDebug here - it queues a log notification
		// that can interleave with response writes, causing JSON parsing errors
		// Use traceLogf instead (doesn't go through message queue)
		mp.server.traceLogf("[MCP_DEBUG] Notification processed: method=%s state=handled", req.Method)
		return nil
	}

	if err != nil {
		if mp.server.getTraceWriter() != nil {
			mp.server.traceLogf("[MCP_ERROR] "+strutil.GlyphFailure+" Notification error: method=%s, error=%v", req.Method, err)
		}
	}
	return nil
}

func (mp *MessageProcessor) checkRequestGuards(req *JSONRPCRequest, format *MessageFormat, writer *bufio.Writer) (bool, error) {
	// BLI-645: rate limit check before handling
	if rl := mp.server.GetRateLimiter(); rl != nil {
		perAccount := false
		if cfg := mp.server.GetConfig(); cfg != nil {
			perAccount = cfg.MCPServer.RateLimit.PerAccount
		}
		key := mp.server.getRateLimitKey(perAccount)
		if perAccount && mp.connState != nil {
			if connSec := mp.connState.getSecurityContext(); connSec != nil && connSec.AccountID != emptyValue {
				key = connSec.AccountID
			}
		}
		if !rl.Allow(key) {
			resp := NewErrorResponse(req.ID, RateLimitExceeded, "rate limit exceeded", map[string]any{"retry_after_seconds": 60})
			return true, mp.sendResponse(resp, format, writer, nil)
		}
	}

	// Unauthenticated TCP control plane protection (CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001 / REQ-CEF-R2-SEC-MCP-TCP-AUTH)
	if mp.server.multiClient.Load() && !mp.authenticated.Load() {
		// On plain loopback TCP, allow initialize, ping, events/list (diagnostic), and shutdown before authentication.
		// On TLS/mTLS listeners, events/list also requires prior initialize authentication.
		isTLS := mp.connState != nil && mp.connState.getTLSConnectionState() != nil
		allowedPreAuth := req.Method == "initialize" || req.Method == "ping" || req.Method == "shutdown" || (!isTLS && req.Method == "events/list")
		if !allowedPreAuth {
			resp := NewErrorResponse(req.ID, Unauthenticated, "Authentication required: loopback/TCP MCP requests must authenticate via initialize before calling tools or accessing kernel resources (CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001)", nil)
			return true, mp.sendResponse(resp, format, writer, nil)
		}
	}
	return false, nil
}

func (mp *MessageProcessor) prepareRequestContext(ctx context.Context, req *JSONRPCRequest) context.Context {
	// Extract actor context from _meta only in single-client/unauthenticated stdio mode.
	// In multiClient mode, authenticated connections must never escalate via request _meta.
	if mp.server == nil || !mp.server.multiClient.Load() {
		ctx = ExtractActorContext(ctx, req.Params)
	}
	ctx = mp.attachConnectionContext(ctx)
	if req.ID != nil {
		ctx = context.WithValue(ctx, mcpRequestIDKey{}, req.ID)
	}
	return ctx
}

func (mp *MessageProcessor) invokeRequestHandler(ctx context.Context, req *JSONRPCRequest) (result any, err error, skipResponse bool) {
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = mp.recoverHandlerPanic("request", req.Method, req.ID, r)
			}
		}()
		result, err = mp.handler.Handle(ctx, req.Method, req.Params)
	}()

	if err == nil {
		return result, nil, false
	}

	var elicitationErr *ElicitationError
	if errors.As(err, &elicitationErr) {
		if elicitErr := mp.handleElicitationError(req, elicitationErr); elicitErr != nil {
			mp.server.traceLogf("[MCP_DEBUG] elicitation tracking error: method=%s err=%v", req.Method, elicitErr)
		}
		// Convert ElicitationError to JSONRPCError so buildResponse sends it to the client
		return result, &JSONRPCError{
			Code:    InvalidParams,
			Message: elicitationErr.Message,
			Data: map[string]any{
				objects.FieldKeyParameters: elicitationErr.Parameters,
				"data":                     elicitationErr.Data,
				"error_type":               "elicitation",
			},
		}, false
	}

	var sentinel *NotificationSentinel
	if errors.As(err, &sentinel) {
		// Shouldn't happen for requests, but handle gracefully
		return nil, nil, true
	}
	return result, err, false
}

func (mp *MessageProcessor) buildInitializeWriteCallback(writer *bufio.Writer, format *MessageFormat) func() {
	mp.authenticated.Store(true)
	// IMPORTANT: Ensure client connection/queue is created now that clientID is set!
	mp.updateClientConnection(writer, format)

	clientID := mp.server.getClientIDWithRole()
	if clientID == emptyValue {
		clientID = mp.readServerClientID(LockNameMcpMessageProcessorGetClientIdFallback)
	}
	toolCount := mp.server.getToolCount()
	promptCount := mp.server.getPromptCount()

	return func() {
		if mp.isServerShutdown() {
			return
		}
		// CRITICAL: Small delay to ensure flush is fully complete
		// bufio.Writer.Flush() may return before OS-level write completes
		time.Sleep(10 * time.Millisecond)
		if mp.isServerShutdown() {
			return
		}
		// CRITICAL: Do NOT send log notifications from callback - they can interleave with responses.
		// Use traceLogf instead (doesn't go through message queue, doesn't pollute stdout).
		mp.server.traceLogf("[MCP_DEBUG] Server initialization complete: initialized=%v tools_count=%d", mp.server.initialized.Load(), toolCount)
		if clientID != emptyValue {
			mp.server.traceLogf("[MCP_INFO] Client initialized and ready: client_id=%s tools=%d prompts=%d", clientID, toolCount, promptCount)
		}
	}
}

func (mp *MessageProcessor) isServerShutdown() bool {
	if mp.server.shutdownFlag.Load() == 1 {
		return true
	}
	select {
	case <-mp.server.shutdownCtx.Done():
		return true
	default:
		return false
	}
}

// handleRequest handles a request (needs response)
func (mp *MessageProcessor) handleRequest(ctx context.Context, req *JSONRPCRequest, format *MessageFormat, writer *bufio.Writer, operationTracker *OperationTracker) error {
	// CRITICAL: Do NOT call SendLogDebug here - it queues a log notification
	// that can interleave with the response write, causing JSON parsing errors
	// Use traceLogf instead (doesn't go through message queue)
	mp.server.traceLogf("[MCP_DEBUG] Request received: method=%s id=%v", req.Method, req.ID)

	if handled, guardErr := mp.checkRequestGuards(req, format, writer); handled {
		return guardErr
	}

	reqCtx := mp.prepareRequestContext(ctx, req)
	result, err, skipResponse := mp.invokeRequestHandler(reqCtx, req)
	if skipResponse {
		return nil
	}

	// Build and send response
	resp := mp.buildResponse(req, result, err)

	// Set up callback for initialize response after write.
	// Do not claim "ready" after auth elicitation errors (IDE shows green, zero tools).
	var onWriteComplete func()
	if req.Method == "initialize" && err == nil {
		onWriteComplete = mp.buildInitializeWriteCallback(writer, format)
	}

	return mp.sendResponse(resp, format, writer, onWriteComplete)
}

// handleElicitationError handles elicitation errors (sent as notifications)
func (mp *MessageProcessor) handleElicitationError(req *JSONRPCRequest, elicitationErr *ElicitationError) error {
	eventCtx := mp.server.getClientEventContext()
	fields := map[string]any{
		objects.FieldKeyMethod: req.Method,
		"message":              elicitationErr.Message,
	}
	if elicitationErr.Data != nil {
		if paramCount, ok := elicitationErr.Data["param_count"].(int); ok {
			fields["param_count"] = paramCount
		}
	}
	eventCtx.RecordEvent("elicitation_required", fields)

	if mp.server.getTraceWriter() != nil {
		clientTag := mp.server.getClientIDWithRole()
		if clientTag != emptyValue {
			clientTag = fmt.Sprintf(" client_id=%s", clientTag)
		}
		mp.server.traceLogf("[MCP_TRACE] ← Elicitation sent: method=%s%s", req.Method, clientTag)
	}
	return nil
}

// attachConnectionContext binds per-connection identity/security context to ctx.
func (mp *MessageProcessor) attachConnectionContext(ctx context.Context) context.Context {
	if mp == nil || mp.connState == nil {
		return ctx
	}
	ctx = withMCPConnectionState(ctx, mp.connState)
	if connSec := mp.connState.getSecurityContext(); connSec != nil {
		if mp.server != nil && mp.server.multiClient.Load() {
			ctx = pkgctx.WithSecurityContext(ctx, connSec)
		} else if pkgctx.GetSecurityContext(ctx) == nil {
			ctx = pkgctx.WithSecurityContext(ctx, connSec)
		}
	}
	return ctx
}

// buildResponse builds a response from result or error
func (mp *MessageProcessor) buildResponse(req *JSONRPCRequest, result any, err error) *JSONRPCResponse {
	if err != nil {
		var code int
		var message string
		var data any

		var jsonrpcErr *JSONRPCError
		if errors.As(err, &jsonrpcErr) {
			code = jsonrpcErr.Code
			message = jsonrpcErr.Message
			data = jsonrpcErr.Data
		} else {
			code = InternalError
			message = err.Error()
			data = nil
		}
		return NewErrorResponse(req.ID, code, message, data)
	}

	resp := NewResponse(req.ID)
	resp.Result = result
	return resp
}

// queueForConnectionWriter returns the queue that serializes writes for this
// connection. Both stdio (pre-registered in ServeLoop before first read) and
// multi-client TCP use the per-writer queue so responses never race with each other
// or with notifications.
func (mp *MessageProcessor) queueForConnectionWriter(writer *bufio.Writer, format *MessageFormat) *MessageQueue {
	if mp == nil || mp.server == nil || writer == nil {
		return nil
	}
	if format == nil {
		format = &MessageFormat{IsRawJSON: true}
	}
	if mp.server.multiClient.Load() {
		return mp.server.queueForWriter(writer, format)
	}
	if q := mp.server.getWriterQueue(writer); q != nil {
		return q
	}
	currentClientID := mp.readServerClientID(LockNameMcpMessageProcessorGetClientIdParseError)
	if currentClientID != emptyValue {
		client, exists := mp.server.findClientByID(currentClientID)
		if exists && client.Queue != nil && client.Writer == writer && client.Queue.IsActive() {
			return client.Queue
		}
	}
	return mp.server.findClientQueue()
}

// sendResponse sends a response to the client
// CRITICAL: All writes must go through the message queue to prevent interleaving
// Direct writes can corrupt the JSON-RPC stream when log notifications are also being written
// onWriteComplete is an optional callback invoked after the response is successfully written
func (mp *MessageProcessor) sendResponse(resp *JSONRPCResponse, format *MessageFormat, writer *bufio.Writer, onWriteComplete func()) error {
	data, err := resp.Marshal()
	if err != nil {
		logErr := errfmt.Newf("failed to marshal response").Wrap(err)
		logTraceError("Failed to marshal response", logErr)
		reason := fmt.Sprintf("marshal error: %v", logErr)
		mp.server.traceLogf("[MCP_INFO] Shutdown triggered: %s", reason)
		mp.server.shutdownOnConnectionFault(reason)
		return logErr
	}

	queue := mp.queueForConnectionWriter(writer, format)

	// If queue is available, use it (ensures proper serialization)
	if queue != nil {
		onWritten := onWriteComplete
		writeDone := func() {
			mp.server.traceLogf("[MCP_DEBUG] Response written: id=%v success=%v", resp.ID, resp.Error == nil)
			if onWritten != nil {
				onWritten()
			}
		}
		// Responses are high priority - they must be sent immediately
		// Pass callback to be invoked after write completes
		if !queue.Enqueue(data, format, "high", writeDone) {
			if !queue.IsActive() {
				// Queue inactive (e.g. writer released) - fallback to direct write
				mp.server.traceLogf("[MCP_WARN] Message queue inactive, writing response directly id=%v", resp.ID)
				if err := mp.transport.WriteMessage(writer, data, format); err != nil {
					if isBrokenPipeError(err) {
						mp.server.traceLogf("[MCP_DEBUG] Client disconnected during response write: %v", err)
						return err
					}
					return errfmt.Newf("failed to write response (direct fallback)").Wrap(err)
				}
				writeDone()
			} else {
				// Queue is full and active. Writing directly would block the ServeLoop and deadlock.
				// We must drop the response and disconnect the client, because a full queue means
				// the client is not reading from the TCP socket.
				err := errfmt.Errorf("client queue full, dropping response to avoid deadlock")
				mp.server.traceLogf("[MCP_ERR] %v id=%v", err, resp.ID)
				mp.server.shutdownOnConnectionFault(err.Error())
				return err
			}
		} else {
			// Response queued successfully — write confirmation comes via writeDone.
			mp.server.traceLogf("[MCP_DEBUG] Response queued: id=%v success=%v active=%v", resp.ID, resp.Error == nil, queue.IsActive())
		}
		return nil
	}

	// No queue for this writer — write on the request connection (reconnect / ephemeral).
	mp.server.traceLogf("[MCP_WARN] No message queue available for response, writing directly (this may cause interleaving)")
	if err := mp.transport.WriteMessage(writer, data, format); err != nil {
		// Check if this is a broken pipe or client disconnect - don't shutdown for these
		// Broken pipe errors are expected when client disconnects
		if isBrokenPipeError(err) {
			// Client disconnected - this is expected, just log and continue
			mp.server.traceLogf("[MCP_DEBUG] Client disconnected during response write: %v", err)
			return err // Return error but don't shutdown - let ServeLoop handle it
		}

		logErr := errfmt.Newf("failed to write response").Wrap(err)
		logTraceError("Failed to write response", logErr)
		reason := fmt.Sprintf("write error: %v", logErr)
		mp.server.traceLogf("[MCP_INFO] Shutdown triggered: %s", reason)
		mp.server.shutdownOnConnectionFault(reason)
		return logErr
	}

	// CRITICAL: Do NOT call SendLogDebug here - direct write path should not queue log notifications
	// that could interfere with the response write
	// Use traceLogf instead for debugging (doesn't go through message queue)
	mp.server.traceLogf("[MCP_DEBUG] Response written directly: method=%v success=%v", resp.ID, resp.Error == nil)
	if onWriteComplete != nil {
		onWriteComplete()
	}

	return nil
}

// isBrokenPipeError checks if an error is a broken pipe or connection error
// These errors are expected when the client disconnects and shouldn't trigger shutdown
func isBrokenPipeError(err error) bool {
	if err == nil {
		return false
	}

	// Check for EOF (client disconnect)
	if errors.Is(err, io.EOF) {
		return true
	}

	// Check for syscall.EPIPE (broken pipe)
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if errno == syscall.EPIPE {
			return true
		}
	}

	// Check error message for common connection error patterns
	errStr := strings.ToLower(err.Error())
	brokenPipePatterns := []string{
		"broken pipe",
		"connection reset",
		"connection refused",
		"use of closed network connection",
		"write: broken pipe",
		"short write: wrote 0 of",
	}

	for _, pattern := range brokenPipePatterns {
		if strings.Contains(errStr, pattern) {
			return true
		}
	}

	return false
}
