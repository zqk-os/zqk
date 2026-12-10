package plugins

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const maxPayloadScanDepth = 64

// GraphExclusiveStatePlugin enforces that agent state and task tracking
// is recorded exclusively in the ZQK graph or .zqk-state/system-state.csnap,
// rejecting paths associated with external brain reliance like .gemini or .ide.
type GraphExclusiveStatePlugin struct {
	restrictedPaths []string
}

// NewGraphExclusiveStatePlugin creates a new GraphExclusiveStatePlugin.
func NewGraphExclusiveStatePlugin() *GraphExclusiveStatePlugin {
	return &GraphExclusiveStatePlugin{
		restrictedPaths: []string{".gemini", ".ide", ".claude"},
	}
}

// Name returns the unique string identifier for the plugin.
func (p *GraphExclusiveStatePlugin) Name() string {
	return "GraphExclusiveStatePlugin"
}

// Execute scans the payload for restricted paths.
func (p *GraphExclusiveStatePlugin) Execute(ctx context.Context, payload map[string]any) (map[string]any, error) {
	if p == nil {
		return nil, fmt.Errorf("graph exclusive state plugin is nil")
	}
	if payload == nil {
		payload = make(map[string]any)
	}

	if err := p.checkPayload(payload, "", 0); err != nil {
		return nil, fmt.Errorf("state tracking violation: %w", err)
	}

	payload["graph_exclusive_state_enforced"] = true
	return payload, nil
}

func (p *GraphExclusiveStatePlugin) checkValue(val any, fullKey string, depth int) error {
	if depth > maxPayloadScanDepth {
		return fmt.Errorf("field %q exceeds maximum nesting depth %d", fullKey, maxPayloadScanDepth)
	}
	switch v := val.(type) {
	case string:
		for _, rp := range p.restrictedPaths {
			if strings.Contains(v, rp) {
				return fmt.Errorf("field %q contains restricted external path %q", fullKey, rp)
			}
		}
	case map[string]any:
		return p.checkPayload(v, fullKey, depth+1)
	case []string:
		for i, item := range v {
			if err := p.checkValue(item, fmt.Sprintf("%s[%d]", fullKey, i), depth+1); err != nil {
				return err
			}
		}
	case []any:
		for i, item := range v {
			if err := p.checkValue(item, fmt.Sprintf("%s[%d]", fullKey, i), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *GraphExclusiveStatePlugin) checkPayload(payload map[string]any, prefix string, depth int) error {
	if depth > maxPayloadScanDepth {
		return fmt.Errorf("field %q exceeds maximum nesting depth %d", prefix, maxPayloadScanDepth)
	}
	keys := make([]string, 0, len(payload))
	for k := range payload {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		if err := p.checkValue(payload[k], fullKey, depth); err != nil {
			return err
		}
	}
	return nil
}

// Validate ensures the output of this plugin satisfies the next stage's requirements.
func (p *GraphExclusiveStatePlugin) Validate(ctx context.Context, output map[string]any) error {
	if _, ok := output["graph_exclusive_state_enforced"]; !ok {
		return fmt.Errorf("graph exclusive state enforcement failed: marker missing")
	}
	return nil
}
