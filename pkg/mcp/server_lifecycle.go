package mcp

import (
	"context"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// RequestShutdown is the client-facing shutdown request (JSON-RPC shutdown,
// notifications/cancelled client_shutdown, server_shutdown tool).
// On a multi-client TCP/TLS daemon this must NOT arm process shutdown — IDE
// (and other proxies) send shutdown on reload/disconnect; killing the listener
// surfaces as "transport closed" / ECONNREFUSED for every client.
func (s *Server) RequestShutdown(reason string) {
	if s == nil {
		return
	}
	if s.multiClient.Load() {
		s.traceLogf("[MCP_INFO] Ignoring client shutdown on multi-client daemon (connection will end on EOF): %s", reason)
		return
	}
	s.RequestProcessShutdown(reason)
}

// RequestProcessShutdown arms process-wide shutdown (OS signals, operator stop).
// Always takes effect, including multi-client TCP daemons. Runs shutdownSequence
// so the TCP Accept loop wakes (listener close via shutdownCtx) even when no
// ServeLoop is mid-iteration to observe IsShutdownRequested.
func (s *Server) RequestProcessShutdown(reason string) {
	if s == nil {
		return
	}
	if !s.shutdownRequested.CompareAndSwap(false, true) {
		return
	}
	s.shutdownMu.Lock()
	s.shutdownReason = reason
	s.shutdownMu.Unlock()
	s.traceLogf("[MCP_INFO] Process shutdown requested: %s", reason)
	s.shutdownSequence(reason)
}

// shutdownOnConnectionFault shuts down stdio (single-client) servers on write/marshal faults.
// Multi-client TCP/TLS daemons must keep the listener up — one dead IDE proxy must not
// cancel shutdownCtx / close Accept.
func (s *Server) shutdownOnConnectionFault(reason string) {
	if s == nil {
		return
	}
	if s.multiClient.Load() {
		s.traceLogf("[MCP_INFO] Connection fault (multi-client, ending connection only): %s", reason)
		return
	}
	s.shutdownSequence(reason)
}

func (s *Server) stopCompressionTicker() {
	withWave4SystemLock(&s.compressionTickerMu, LockNameMcpServerStopCompression, func() {
		if s.compressionCancel != nil {
			s.compressionCancel()
			s.compressionCancel = nil
		}
		if s.compressionTicker != nil {
			s.compressionTicker.Stop()
			s.compressionTicker = nil
			s.traceLogf("[MCP_DEBUG] Compression ticker stopped: component=mcp_server")
		}
		s.compressionCtx = nil
	})
}

func (s *Server) stopClientAndWriterQueues(reason string) {
	// CRITICAL: Use TryRLock() to avoid deadlock - if a goroutine holds a lock,
	// we must not block on Lock() or shutdown never completes.
	var clientIDs []string
	var clientQueues []*MessageQueue
	const tryLockTimeout = 50 * time.Millisecond
	const tryLockInterval = 2 * time.Millisecond
	deadline := time.Now().Add(tryLockTimeout)
	gotLock := false
	for time.Now().Before(deadline) {
		if s.clientsMu.TryRLock() {
			gotLock = true
			for clientID, client := range s.clients {
				if client != nil && client.Queue != nil {
					clientIDs = append(clientIDs, clientID)
					clientQueues = append(clientQueues, client.Queue)
				}
			}
			s.clientsMu.RUnlock()
			break
		}
		time.Sleep(tryLockInterval)
	}
	if !gotLock {
		s.traceLogf("[MCP_DEBUG] Shutdown could not snapshot clientsMu; per-writer queues are stopped below: reason=%s", reason)
	}
	for _, q := range clientQueues {
		q.Stop()
	}

	// Stop all per-writer connection queues so no writerLoop can race with final flush.
	var writerQueues []*MessageQueue
	s.writerQueuesMu.Lock()
	for w, q := range s.writerQueues {
		if q != nil {
			writerQueues = append(writerQueues, q)
		}
		delete(s.writerQueues, w)
	}
	s.writerQueuesMu.Unlock()
	for _, q := range writerQueues {
		q.Stop()
	}

	for _, clientID := range clientIDs {
		s.traceLogf("[MCP_DEBUG] Stopped message queue for client: component=mcp_server client_id=%s", clientID)
	}
}

func (s *Server) cleanupShutdownSubsystems() {
	if metricsStore := s.GetClientMetricsStore(); metricsStore != nil {
		if err := metricsStore.Close(); err != nil {
			s.traceLogf("[MCP_WARN] Failed to save client metrics during shutdown: component=mcp_server error=%s", err.Error())
		} else {
			s.traceLogf("[MCP_DEBUG] Client metrics saved during shutdown: component=mcp_server")
		}
	}

	if s.eventEmitter != nil {
		s.eventEmitter.Cleanup()
		s.traceLogf("[MCP_DEBUG] Event emitter cleaned up: component=mcp_server")
	}

	if s.operationTracker != nil {
		operations := s.operationTracker.GetOperations()
		for _, op := range operations {
			if op.Cancel != nil {
				op.Cancel()
			}
		}
		s.traceLogf("[MCP_DEBUG] Operation tracker shutdown (operations cancelled): component=mcp_server operations_count=%d", len(operations))
	}

	concurrency.DoLocked(&s.traceCloserMu, func() {
		if s.traceCloser != nil {
			if err := s.traceCloser.Close(); err != nil {
				logging.LogSwallowedError(err)
			}
			s.traceCloser = nil
		}
	})

	concurrency.DoRLocked(&s.transportMu, func() {
		if s.transportWriter != nil {
			if err := s.transportWriter.Flush(); err != nil {
				s.traceLogf("[MCP_WARN] Failed to flush writer during shutdown: component=mcp_server error=%s", err.Error())
			}
		}
	})
}

// shutdownSequence performs cleanup operations before server shutdown
// This ensures all resources are properly closed and state is saved
// This method is idempotent - it can be called multiple times safely
func (s *Server) shutdownSequence(reason string) {
	if !s.shutdownFlag.CompareAndSwap(0, 1) {
		return // Already shutting down (another goroutine set the flag)
	}

	s.shutdownsInitiatedTotal.Add(1)

	concurrency.DoLocked(&s.shutdownMu, func() {
		s.shutdownReason = reason
	})

	// Cancel shutdown context FIRST to notify all registered hooks without acquiring locks.
	s.shutdownCancel()

	// Notify all registered hooks that shutdown has been ordered.
	for _, hookErr := range s.shutdownHookManager.NotifyHooks() {
		s.traceLogf("[MCP_WARN] Shutdown hook returned error: %v", hookErr)
	}

	if s.processGroupManager != nil {
		if err := s.processGroupManager.Shutdown(reason); err != nil {
			s.traceLogf("[MCP_WARN] Process group shutdown had issues: %v", err)
		}
	}

	s.traceLogf("[MCP_INFO] Shutdown initiated: reason=%s", reason)
	s.traceLogf("[MCP_DEBUG] Starting shutdown sequence: component=mcp_server reason=%s", reason)

	s.stopCompressionTicker()
	s.stopClientAndWriterQueues(reason)
	s.cleanupShutdownSubsystems()

	s.traceLogf("[MCP_INFO] Shutdown sequence completed: component=mcp_server reason=%s", reason)
	s.traceLogf("[MCP_INFO] Shutdown completed: reason=%s", reason)

	eventCtx := s.getClientEventContext()
	eventCtx.RecordEvent("shutdown_completed", map[string]any{
		objects.FieldKeyReason: reason,
	})
}
func (s *Server) isShuttingDown() bool {
	// CRITICAL: Use atomic load for lock-free, thread-safe check
	// This is the primary shutdown check - fast and non-blocking
	if s.shutdownFlag.Load() == 1 {
		return true
	}
	// Also check context as a secondary indicator (defensive)
	select {
	case <-s.shutdownCtx.Done():
		return true
	default:
		return false
	}
}

// GetShutdownContext returns the shutdown context
// Components should check ctx.Done() instead of trying to acquire locks during shutdown
func (s *Server) GetShutdownContext() context.Context {
	return s.shutdownCtx
}

// GetProcessGroupManager returns the process group manager for subprocess lifecycle (e.g. CLI tool invocations).
// Returns nil if not set. Used so CLI command execution can register subprocesses for deterministic shutdown.
func (s *Server) GetProcessGroupManager() *ProcessGroupManager {
	return s.processGroupManager
}

func (s *Server) RegisterShutdownHook(hook ShutdownHook) {
	s.shutdownHookManager.RegisterHook(hook)
}
