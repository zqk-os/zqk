package tde

import (
	"context"
	"fmt"
	"sync"
)

// ActionHandler defines the signature for a modular execution handler
// capable of processing an approved TDE Envelope.
type ActionHandler func(ctx context.Context, env Envelope) error

var (
	registryMu sync.RWMutex
	handlers   = make(map[string]ActionHandler)
)

// RegisterAction binds a modular operation (e.g., from an add-on) to a specific Envelope Operation string.
// Passing a nil handler unregisters the operation rather than storing a panicking nil callback.
func RegisterAction(operation string, handler ActionHandler) {
	if operation == "" {
		return
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if handler == nil {
		delete(handlers, operation)
		return
	}
	handlers[operation] = handler
}

// ExecuteAction dispatches the approved envelope to the corresponding registered module.
func ExecuteAction(ctx context.Context, env Envelope) error {
	registryMu.RLock()
	handler, ok := handlers[env.Operation]
	registryMu.RUnlock()

	if !ok || handler == nil {
		return fmt.Errorf("no registered action handler for operation: %s", env.Operation)
	}

	return handler(ctx, env)
}
