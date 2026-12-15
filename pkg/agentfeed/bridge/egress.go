package bridge

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// EgressMessage is the normalized outbound agent_feed payload dispatched to remote channels.
type EgressMessage struct {
	EventID   string            `json:"event_id,omitempty"`
	InReplyTo string            `json:"in_reply_to,omitempty"`
	Channel   Channel           `json:"channel,omitempty"`
	Target    string            `json:"target,omitempty"`
	Recipient string            `json:"recipient,omitempty"`
	ThreadID  string            `json:"thread_id,omitempty"`
	AgentID   string            `json:"agent_id,omitempty"`
	EventType string            `json:"event_type,omitempty"`
	Summary   string            `json:"summary,omitempty"`
	Body      string            `json:"body,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
	Timestamp time.Time         `json:"timestamp,omitempty"`
}

// EgressAdapter delivers normalized agent_feed events to an external messaging channel.
type EgressAdapter interface {
	Channel() Channel
	Send(ctx context.Context, msg EgressMessage) error
}

// EgressRegistry maintains a thread-safe mapping of normalized channels to outbound adapters.
type EgressRegistry struct {
	mu       sync.RWMutex
	adapters map[Channel]EgressAdapter
}

// NewEgressRegistry creates an empty, isolated EgressRegistry.
func NewEgressRegistry() *EgressRegistry {
	return &EgressRegistry{
		adapters: make(map[Channel]EgressAdapter),
	}
}

func normalizeChannel(ch Channel) Channel {
	return Channel(strings.ToLower(strings.TrimSpace(string(ch))))
}

// Register adds an EgressAdapter to the registry, failing closed on nil adapter,
// empty channel name, or duplicate registration.
func (r *EgressRegistry) Register(a EgressAdapter) error {
	if a == nil {
		return errfmt.Errorf("egress bridge: nil adapter")
	}
	ch := normalizeChannel(a.Channel())
	if ch == "" {
		return errfmt.Errorf("egress bridge: empty channel")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.adapters == nil {
		r.adapters = make(map[Channel]EgressAdapter)
	}
	if _, exists := r.adapters[ch]; exists {
		return errfmt.Errorf("egress bridge: duplicate adapter for channel %q", ch)
	}
	r.adapters[ch] = a
	return nil
}

// Unregister removes the adapter registered for channel and reports whether one existed.
func (r *EgressRegistry) Unregister(channel Channel) bool {
	ch := normalizeChannel(channel)
	if ch == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.adapters[ch]; !exists {
		return false
	}
	delete(r.adapters, ch)
	return true
}

// Lookup returns the registered EgressAdapter for channel, failing closed if unknown.
func (r *EgressRegistry) Lookup(channel Channel) (EgressAdapter, error) {
	ch := normalizeChannel(channel)
	if ch == "" {
		return nil, errfmt.Errorf("egress bridge: empty channel")
	}
	r.mu.RLock()
	a, ok := r.adapters[ch]
	r.mu.RUnlock()
	if !ok {
		return nil, errfmt.Errorf("unknown egress bridge channel %q", channel)
	}
	return a, nil
}

// ListChannels returns a sorted snapshot of all registered egress channels.
func (r *EgressRegistry) ListChannels() []Channel {
	return sortedChannelKeys(&r.mu, r.adapters)
}

func sortedChannelKeys[V any](mu *sync.RWMutex, m map[Channel]V) []Channel {
	mu.RLock()
	out := make([]Channel, 0, len(m))
	for ch := range m {
		out = append(out, ch)
	}
	mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i] < out[j]
	})
	return out
}

var defaultEgressRegistry = NewEgressRegistry()

// DefaultEgressRegistry returns the package-level default egress adapter registry.
func DefaultEgressRegistry() *EgressRegistry {
	return defaultEgressRegistry
}

// RegisterEgress registers an outbound adapter in the package-level egress registry.
func RegisterEgress(a EgressAdapter) error {
	return defaultEgressRegistry.Register(a)
}

// UnregisterEgress removes an outbound adapter from the package-level egress registry.
func UnregisterEgress(channel Channel) bool {
	return defaultEgressRegistry.Unregister(channel)
}

// LookupEgress resolves an outbound adapter from the package-level egress registry.
func LookupEgress(channel Channel) (EgressAdapter, error) {
	return defaultEgressRegistry.Lookup(channel)
}

// ListEgressChannels returns a sorted list of channels registered in the package-level egress registry.
func ListEgressChannels() []Channel {
	return defaultEgressRegistry.ListChannels()
}
