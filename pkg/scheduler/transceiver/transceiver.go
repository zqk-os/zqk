// Package transceiver implements protocol routing for scheduler integration.
//
// TODO(core-backlog): Multiplexing router + transceiver tie into assembly pipeline (storage, metrics, events, notifications); see docs/architecture/DATA_CELL_RUNTIME_ORGANISM.md and pkg/datacell.
package transceiver

import (
	"github.com/zqk-os/zqk/pkg/logging"
)

const emptyValue = ""

// NewDefaultRouter creates a router with default adapters registered
// This function should be called after importing the adapters package
// to avoid import cycles. Use RegisterDefaultAdapters instead.
func NewDefaultRouter(logger logging.Logger) *Router {
	return NewRouter(logger)
}

// RegisterDefaultAdapters registers the default protocol adapters
// This is a separate function to avoid import cycles
// Callers should import adapters and call this with adapter instances
func RegisterDefaultAdapters(router *Router, httpAdapter, commandAdapter, eventAdapter ProtocolAdapter) {
	registerAdaptersBestEffort(router, httpAdapter, commandAdapter, eventAdapter)
}

func registerAdaptersBestEffort(router *Router, list ...ProtocolAdapter) {
	for _, adapter := range list {
		if adapter == nil {
			continue
		}
		if err := router.RegisterAdapter(adapter); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}
