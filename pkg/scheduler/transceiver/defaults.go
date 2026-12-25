package transceiver

import (
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/scheduler/transceiver/adapters"
)

// NewRouterWithDefaults creates a router with default adapters already registered
// This is a convenience function that avoids import cycles
func NewRouterWithDefaults(logger logging.Logger) *Router {
	router := NewRouter(logger)

	// Register default adapters
	registerAdaptersBestEffort(
		router,
		adapters.NewHTTPAdapter(logger),
		adapters.NewCommandAdapter(logger),
		adapters.NewEventAdapter(logger),
	)

	return router
}
