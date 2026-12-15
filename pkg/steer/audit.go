package steer

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Feed routing mode constants and defaults for operator steering.
const (
	RouteModeSteer         = "steer"
	RouteModeWake          = "wake"
	DefaultOperatorAgentID = "human_operator"

	steerDirName           = "steer"
	steerAuditLogFilename  = "audit.jsonl"
	receiptIDPrefix        = "STR-"
	skipReasonFeedDisabled = "agent chat feed disabled"
	skipReasonDeliveryOff  = "agent chat feed delivery_mode=off"
)

// FeedRouteOptions configures how natural-language operator steering routes to agent_feed.
type FeedRouteOptions struct {
	Intent          string
	RouteMode       string
	AgentID         string
	ToAgentID       string
	FeedID          string
	NonInterrupting bool
	InFlightRePrime bool
	NoAck           bool
	RequireFeed     bool
}

// SteeringFeedPreview describes the intended agent_feed event for dry-run inspection.
type SteeringFeedPreview struct {
	RouteMode       string `json:"route_mode" yaml:"route_mode"`
	EventType       string `json:"event_type" yaml:"event_type"`
	Sender          string `json:"sender" yaml:"sender"`
	AgentID         string `json:"agent_id" yaml:"agent_id"`
	ToAgentID       string `json:"to_agent_id,omitempty" yaml:"to_agent_id,omitempty"`
	Message         string `json:"message" yaml:"message"`
	FeedID          string `json:"feed_id,omitempty" yaml:"feed_id,omitempty"`
	EventPath       string `json:"event_path" yaml:"event_path"`
	DeliveryMode    string `json:"delivery_mode,omitempty" yaml:"delivery_mode,omitempty"`
	ChannelEnabled  bool   `json:"channel_enabled" yaml:"channel_enabled"`
	SelfACK         bool   `json:"self_ack" yaml:"self_ack"`
	NonInterrupting bool   `json:"non_interrupting,omitempty" yaml:"non_interrupting,omitempty"`
	InFlightRePrime bool   `json:"in_flight_reprime,omitempty" yaml:"in_flight_reprime,omitempty"`
}

// SteeringReceipt is the persisted audit record for an executed operator steering command.
type SteeringReceipt struct {
	ReceiptID      string    `json:"receipt_id" yaml:"receipt_id"`
	Timestamp      time.Time `json:"timestamp" yaml:"timestamp"`
	Intent         string    `json:"intent" yaml:"intent"`
	RouteMode      string    `json:"route_mode" yaml:"route_mode"`
	AgentID        string    `json:"agent_id" yaml:"agent_id"`
	ToAgentID      string    `json:"to_agent_id,omitempty" yaml:"to_agent_id,omitempty"`
	FeedEventID    string    `json:"feed_event_id,omitempty" yaml:"feed_event_id,omitempty"`
	FeedEventType  string    `json:"feed_event_type" yaml:"feed_event_type"`
	FeedEventPath  string    `json:"feed_event_path,omitempty" yaml:"feed_event_path,omitempty"`
	FeedID         string    `json:"feed_id,omitempty" yaml:"feed_id,omitempty"`
	FeedRouted     bool      `json:"feed_routed" yaml:"feed_routed"`
	FeedSkipReason string    `json:"feed_skip_reason,omitempty" yaml:"feed_skip_reason,omitempty"`
	AuditPath      string    `json:"audit_path,omitempty" yaml:"audit_path,omitempty"`
}

// ValidateRouteMode normalizes and validates the operator steering feed route mode.
func ValidateRouteMode(mode string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if normalized == "" || normalized == RouteModeSteer {
		return RouteModeSteer, nil
	}
	if normalized == RouteModeWake {
		return RouteModeWake, nil
	}
	return "", fmt.Errorf("invalid steering mode %q: expected %q or %q", mode, RouteModeSteer, RouteModeWake)
}

// ValidateTargetAgentID rejects unsafe control/path characters and reserved identities in target agent IDs.
func ValidateTargetAgentID(target string) error {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil
	}
	if err := agentfeed.ValidateCallerAgentID(trimmed); err != nil {
		return fmt.Errorf("invalid target agent_id: %w", err)
	}
	return nil
}

// FeedEventTypeForMode maps a validated route mode to its canonical agent_feed event_type.
func FeedEventTypeForMode(mode string) string {
	if mode == RouteModeWake {
		return agentfeed.FeedEventTypeWake
	}
	return agentfeed.FeedEventTypeSteering
}

// NewReceiptID generates a unique steering receipt identifier (STR-<nano>-<hex>).
func NewReceiptID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s%d-00000000", receiptIDPrefix, time.Now().UTC().UnixNano())
	}
	return fmt.Sprintf("%s%d-%s", receiptIDPrefix, time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}

// AuditLogPath returns the append-only JSONL path for operator steering audit receipts.
func AuditLogPath(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		root = paths.ResolveProjectRoot(".")
	}
	return filepath.Join(root, paths.ProjectDataDir, steerDirName, steerAuditLogFilename)
}

// normalizeFeedRouteOptions validates and normalizes FeedRouteOptions before preview or execution.
func normalizeFeedRouteOptions(projectRoot string, opts FeedRouteOptions) (FeedRouteOptions, error) {
	intent := strings.TrimSpace(opts.Intent)
	if intent == "" {
		return FeedRouteOptions{}, errors.New("steering intent cannot be blank")
	}
	mode, err := ValidateRouteMode(opts.RouteMode)
	if err != nil {
		return FeedRouteOptions{}, err
	}
	if err := agentfeed.ValidateCallerAgentID(opts.AgentID); err != nil {
		return FeedRouteOptions{}, err
	}
	if err := ValidateTargetAgentID(opts.ToAgentID); err != nil {
		return FeedRouteOptions{}, err
	}
	if err := agentfeed.ValidateExpectedFeedID(projectRoot, opts.FeedID); err != nil {
		return FeedRouteOptions{}, err
	}

	agentID := strings.TrimSpace(opts.AgentID)
	if agentID == "" {
		agentID = DefaultOperatorAgentID
	}

	normalized := opts
	normalized.Intent = intent
	normalized.RouteMode = mode
	normalized.AgentID = agentID
	normalized.ToAgentID = strings.TrimSpace(opts.ToAgentID)
	normalized.FeedID = strings.TrimSpace(opts.FeedID)
	return normalized, nil
}

// BuildFeedPreview constructs the intended agent_feed event without mutating any files or streams.
func BuildFeedPreview(projectRoot string, opts FeedRouteOptions) (SteeringFeedPreview, error) {
	norm, err := normalizeFeedRouteOptions(projectRoot, opts)
	if err != nil {
		return SteeringFeedPreview{}, err
	}

	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return SteeringFeedPreview{}, fmt.Errorf("read agent chat channel config: %w", err)
	}

	eventPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)
	return SteeringFeedPreview{
		RouteMode:       norm.RouteMode,
		EventType:       FeedEventTypeForMode(norm.RouteMode),
		Sender:          agentfeed.FeedSenderHumanSteer,
		AgentID:         norm.AgentID,
		ToAgentID:       norm.ToAgentID,
		Message:         norm.Intent,
		FeedID:          strings.TrimSpace(cfg.FeedID),
		EventPath:       eventPath,
		DeliveryMode:    strings.TrimSpace(cfg.DeliveryMode),
		ChannelEnabled:  cfg.Enabled,
		SelfACK:         !norm.NoAck,
		NonInterrupting: norm.NonInterrupting,
		InFlightRePrime: norm.InFlightRePrime,
	}, nil
}

// RouteToFeed appends the steering/wake event to agent_feed (when enabled) and records an audited receipt.
func RouteToFeed(projectRoot string, opts FeedRouteOptions) (SteeringReceipt, error) {
	norm, err := normalizeFeedRouteOptions(projectRoot, opts)
	if err != nil {
		return SteeringReceipt{}, err
	}

	cfg, err := datacell.ReadAgentChatChannelConfig(projectRoot)
	if err != nil {
		return SteeringReceipt{}, fmt.Errorf("read agent chat channel config: %w", err)
	}

	eventType := FeedEventTypeForMode(norm.RouteMode)
	receipt := SteeringReceipt{
		ReceiptID:     NewReceiptID(),
		Timestamp:     time.Now().UTC(),
		Intent:        norm.Intent,
		RouteMode:     norm.RouteMode,
		AgentID:       norm.AgentID,
		ToAgentID:     norm.ToAgentID,
		FeedEventType: eventType,
		FeedID:        strings.TrimSpace(cfg.FeedID),
	}

	if err := applyFeedAppend(projectRoot, norm, cfg, &receipt); err != nil {
		return SteeringReceipt{}, err
	}

	return RecordAuditReceipt(projectRoot, receipt)
}

func applyFeedAppend(projectRoot string, norm FeedRouteOptions, cfg datacell.AgentChatChannelConfig, receipt *SteeringReceipt) error {
	if !cfg.Enabled {
		if norm.RequireFeed {
			return errors.New("agent chat feed is disabled (enabled=false); cannot deliver directed steer/wake")
		}
		receipt.FeedSkipReason = skipReasonFeedDisabled
		return nil
	}
	if strings.TrimSpace(cfg.DeliveryMode) == datacell.DeliveryModeOff {
		if norm.RequireFeed {
			return errors.New("agent chat feed delivery_mode=off; cannot deliver directed steer/wake")
		}
		receipt.FeedSkipReason = skipReasonDeliveryOff
		return nil
	}

	res, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot:     projectRoot,
		Message:         norm.Intent,
		AgentID:         norm.AgentID,
		ToAgentID:       norm.ToAgentID,
		Sender:          agentfeed.FeedSenderHumanSteer,
		EventType:       receipt.FeedEventType,
		SelfACK:         !norm.NoAck,
		NonInterrupting: norm.NonInterrupting,
		InFlightRePrime: norm.InFlightRePrime,
		Metadata: map[string]any{
			"receipt_id": receipt.ReceiptID,
			"route_mode": norm.RouteMode,
		},
	})
	if err != nil {
		return fmt.Errorf("append steering event to agent feed: %w", err)
	}

	receipt.FeedRouted = true
	receipt.FeedEventID = res.EventID
	receipt.FeedEventPath = res.EventPath
	if res.FeedID != "" {
		receipt.FeedID = res.FeedID
	}
	return nil
}

// RecordAuditReceipt appends a SteeringReceipt as a single JSONL line to the steering audit log.
func RecordAuditReceipt(projectRoot string, receipt SteeringReceipt) (SteeringReceipt, error) {
	if receipt.ReceiptID == "" {
		receipt.ReceiptID = NewReceiptID()
	}
	if receipt.Timestamp.IsZero() {
		receipt.Timestamp = time.Now().UTC()
	}

	auditPath := AuditLogPath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(auditPath)); err != nil {
		return SteeringReceipt{}, fmt.Errorf("ensure steer audit dir: %w", err)
	}
	receipt.AuditPath = auditPath

	line, err := json.Marshal(receipt)
	if err != nil {
		return SteeringReceipt{}, fmt.Errorf("marshal steering receipt: %w", err)
	}

	f, err := fileutil.OpenAppend(auditPath)
	if err != nil {
		return SteeringReceipt{}, fmt.Errorf("open steer audit log: %w", err)
	}

	if _, writeErr := f.Write(append(line, '\n')); writeErr != nil {
		if closeErr := f.Close(); closeErr != nil {
			return SteeringReceipt{}, fmt.Errorf("write steering receipt: %w (close: %v)", writeErr, closeErr)
		}
		return SteeringReceipt{}, fmt.Errorf("write steering receipt: %w", writeErr)
	}
	if closeErr := f.Close(); closeErr != nil {
		return SteeringReceipt{}, fmt.Errorf("close steer audit log: %w", closeErr)
	}
	return receipt, nil
}

// ReadAuditReceipts loads all recorded steering audit receipts from the project audit log.
func ReadAuditReceipts(projectRoot string) ([]SteeringReceipt, error) {
	auditPath := AuditLogPath(projectRoot)
	data, err := fileutil.ReadFile(auditPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read steer audit log: %w", err)
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	receipts := make([]SteeringReceipt, 0, len(lines))
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		var r SteeringReceipt
		if err := json.Unmarshal([]byte(trimmed), &r); err != nil {
			return nil, fmt.Errorf("parse steering audit receipt: %w", err)
		}
		receipts = append(receipts, r)
	}
	return receipts, nil
}
