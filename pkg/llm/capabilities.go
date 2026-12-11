package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Capability identifies a discrete feature supported by a model provider adapter.
type Capability string

const (
	CapabilityText       Capability = "text"
	CapabilityTools      Capability = "tools"
	CapabilityEmbeddings Capability = "embeddings"
	CapabilityStreaming  Capability = "streaming"
	CapabilityAsync      Capability = "async"
	CapabilityVision     Capability = "vision"
)

// ErrCapabilityUnsupported is returned when a caller requests a capability not supported by a provider.
var ErrCapabilityUnsupported = errors.New("llm capability unsupported")

// CapabilityUnsupportedError describes which provider lacks which requested capability.
type CapabilityUnsupportedError struct {
	Provider   string
	Capability Capability
}

// Error returns a clear diagnostic naming the provider and missing capability.
func (e *CapabilityUnsupportedError) Error() string {
	p := strings.TrimSpace(e.Provider)
	if p == "" {
		p = "provider"
	}
	return fmt.Sprintf("%s does not support capability %q", p, e.Capability)
}

// Unwrap supports errors.Is(err, ErrCapabilityUnsupported).
func (e *CapabilityUnsupportedError) Unwrap() error {
	return ErrCapabilityUnsupported
}

// TextCompleter is the focused capability interface for synchronous text completions.
type TextCompleter interface {
	GenerateCompletion(ctx context.Context, prompt string, system string) (string, error)
}

// ToolCaller is the focused capability interface for structured tool-calling completions.
type ToolCaller interface {
	GenerateStructuredCompletion(ctx context.Context, messages []Message, tools []ToolDefinition) (StructuredCompletionResponse, error)
}

// Embedder is the focused capability interface for vector embedding generation.
type Embedder interface {
	GenerateEmbedding(ctx context.Context, text string) ([]float32, error)
}

// StreamCompleter is the focused capability interface for streaming chat completions.
type StreamCompleter interface {
	StreamChatCompletion(ctx context.Context, req ChatCompletionRequest) (<-chan StreamChunk, error)
}

// AsyncInvoker is the focused capability interface for non-blocking submit-and-collect invocations.
type AsyncInvoker interface {
	SubmitAsync(ctx context.Context, req ChatCompletionRequest) (*InvocationHandle, error)
}

// CapabilityReporter may be implemented by providers or wrappers to declare supported capabilities explicitly.
type CapabilityReporter interface {
	Capabilities() []Capability
}

// ProviderNamed may be implemented by clients to report their provider identifier in diagnostics.
type ProviderNamed interface {
	ProviderName() string
}

func providerLabel(c any) string {
	if c == nil {
		return "nil"
	}
	if named, ok := c.(ProviderNamed); ok {
		if n := strings.TrimSpace(named.ProviderName()); n != "" {
			return n
		}
	}
	if rc, ok := c.(*ResilientClient); ok && rc != nil {
		if rc.provider != "" {
			return rc.provider
		}
		return providerLabel(rc.primary)
	}
	return fmt.Sprintf("%T", c)
}

func hasDeclaredCapability(c any, cap Capability) (declared bool, supported bool) {
	if rep, ok := c.(CapabilityReporter); ok {
		for _, item := range rep.Capabilities() {
			if item == cap {
				return true, true
			}
		}
		return true, false
	}
	if rc, ok := c.(*ResilientClient); ok && rc != nil && rc.primary != nil {
		return hasDeclaredCapability(rc.primary, cap)
	}
	return false, false
}

// AsTextCompleter asserts that c supports synchronous text completion.
func AsTextCompleter(c any) (TextCompleter, error) {
	if c == nil {
		return nil, &CapabilityUnsupportedError{Provider: "nil", Capability: CapabilityText}
	}
	if declared, ok := hasDeclaredCapability(c, CapabilityText); declared && !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityText}
	}
	tc, ok := c.(TextCompleter)
	if !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityText}
	}
	return tc, nil
}

// AsToolCaller asserts that c supports structured tool calling.
func AsToolCaller(c any) (ToolCaller, error) {
	if c == nil {
		return nil, &CapabilityUnsupportedError{Provider: "nil", Capability: CapabilityTools}
	}
	if declared, ok := hasDeclaredCapability(c, CapabilityTools); declared && !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityTools}
	}
	tc, ok := c.(ToolCaller)
	if !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityTools}
	}
	return tc, nil
}

// AsEmbedder asserts that c supports vector embeddings.
func AsEmbedder(c any) (Embedder, error) {
	if c == nil {
		return nil, &CapabilityUnsupportedError{Provider: "nil", Capability: CapabilityEmbeddings}
	}
	if declared, ok := hasDeclaredCapability(c, CapabilityEmbeddings); declared && !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityEmbeddings}
	}
	emb, ok := c.(Embedder)
	if !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityEmbeddings}
	}
	return emb, nil
}

// AsStreamCompleter asserts that c supports streaming chat completions.
func AsStreamCompleter(c any) (StreamCompleter, error) {
	if c == nil {
		return nil, &CapabilityUnsupportedError{Provider: "nil", Capability: CapabilityStreaming}
	}
	if declared, ok := hasDeclaredCapability(c, CapabilityStreaming); declared && !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityStreaming}
	}
	sc, ok := c.(StreamCompleter)
	if !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityStreaming}
	}
	return sc, nil
}

// AsAsyncInvoker asserts that c supports asynchronous submit-and-collect invocations.
func AsAsyncInvoker(c any) (AsyncInvoker, error) {
	if c == nil {
		return nil, &CapabilityUnsupportedError{Provider: "nil", Capability: CapabilityAsync}
	}
	if declared, ok := hasDeclaredCapability(c, CapabilityAsync); declared && !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityAsync}
	}
	ai, ok := c.(AsyncInvoker)
	if !ok {
		return nil, &CapabilityUnsupportedError{Provider: providerLabel(c), Capability: CapabilityAsync}
	}
	return ai, nil
}

// CapabilitiesOf returns the set of capabilities supported by c.
func CapabilitiesOf(c any) []Capability {
	if c == nil {
		return nil
	}
	if rep, ok := c.(CapabilityReporter); ok {
		caps := rep.Capabilities()
		out := make([]Capability, len(caps))
		copy(out, caps)
		return out
	}
	if rc, ok := c.(*ResilientClient); ok && rc != nil && rc.primary != nil {
		return CapabilitiesOf(rc.primary)
	}
	var out []Capability
	if _, ok := c.(TextCompleter); ok {
		out = append(out, CapabilityText)
	}
	if _, ok := c.(ToolCaller); ok {
		out = append(out, CapabilityTools)
	}
	if _, ok := c.(Embedder); ok {
		out = append(out, CapabilityEmbeddings)
	}
	if _, ok := c.(StreamCompleter); ok {
		out = append(out, CapabilityStreaming)
	}
	if _, ok := c.(AsyncInvoker); ok {
		out = append(out, CapabilityAsync)
	}
	if _, ok := c.(MultimodalAnalyzer); ok {
		out = append(out, CapabilityVision)
	}
	return out
}
