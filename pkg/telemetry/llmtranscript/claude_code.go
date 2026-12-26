package llmtranscript

import (
	"encoding/json"
	"strings"
)

type ccLine struct {
	Type      string     `json:"type"`
	SessionID string     `json:"sessionId"`
	Timestamp string     `json:"timestamp"`
	Message   *ccMessage `json:"message"`
}

type ccMessage struct {
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   *ccUsage        `json:"usage"`
}

type ccUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

type ccContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type ccEvent struct {
	kind       string // "user", "assistant", "tool_result"
	messageID  string
	step       TranscriptStep
	toolUseIDs map[string]struct{}
}

// isClaudeCodeTranscriptLines reports whether raw JSONL lines match Claude Code's transcript schema.
func isClaudeCodeTranscriptLines(lines []string) bool {
	for _, line := range lines {
		var probe ccLine
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			continue
		}
		if probe.Message != nil && (strings.EqualFold(probe.Type, "assistant") || strings.EqualFold(probe.Type, "user")) {
			return true
		}
		if strings.TrimSpace(probe.SessionID) != "" && strings.TrimSpace(probe.Type) != "" {
			return true
		}
	}
	return false
}

// parseClaudeCodeTranscriptLines converts Claude Code JSONL lines into vendor-neutral TranscriptStep
// entries, deduplicating repeated message.id assistant chunks and pairing tool_use/tool_result blocks.
func parseClaudeCodeTranscriptLines(lines []string) []TranscriptStep {
	events := make([]*ccEvent, 0, len(lines))
	assistantByMsgID := make(map[string]*ccEvent)

	for _, line := range lines {
		var raw ccLine
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(raw.Type)) {
		case "assistant":
			events = appendCCAssistantLine(raw, events, assistantByMsgID)
		case "user":
			events = appendCCUserLine(raw, events)
		}
	}

	steps := make([]TranscriptStep, 0, len(events))
	for i, ev := range events {
		ev.step.StepIndex = i
		steps = append(steps, ev.step)
	}
	return steps
}

func appendCCAssistantLine(raw ccLine, events []*ccEvent, assistantByMsgID map[string]*ccEvent) []*ccEvent {
	if raw.Message == nil {
		return events
	}
	msgID := strings.TrimSpace(raw.Message.ID)
	blocks := decodeCCContentBlocks(raw.Message.Content)
	toolCalls, toolIDs, textContent, thinking := extractCCAssistantBlocks(blocks)

	var usage ccUsage
	if raw.Message.Usage != nil {
		usage = *raw.Message.Usage
	}

	if msgID != "" {
		if existing, ok := assistantByMsgID[msgID]; ok {
			mergeCCAssistantChunk(existing, raw.Message, usage, toolCalls, toolIDs, textContent, thinking)
			return events
		}
	}

	seenIDs := make(map[string]struct{}, len(toolIDs))
	for _, tid := range toolIDs {
		if tid != "" {
			seenIDs[tid] = struct{}{}
		}
	}
	ev := &ccEvent{
		kind:       "assistant",
		messageID:  msgID,
		toolUseIDs: seenIDs,
		step: TranscriptStep{
			Source:              "MODEL",
			Type:                "PLANNER_RESPONSE",
			Status:              "DONE",
			CreatedAt:           strings.TrimSpace(raw.Timestamp),
			Model:               strings.TrimSpace(raw.Message.Model),
			InputTokens:         usage.InputTokens,
			OutputTokens:        usage.OutputTokens,
			CacheCreationTokens: usage.CacheCreationInputTokens,
			CacheReadTokens:     usage.CacheReadInputTokens,
			Thinking:            thinking,
			ToolCalls:           toolCalls,
			Content:             textContent,
		},
	}
	events = append(events, ev)
	if msgID != "" {
		assistantByMsgID[msgID] = ev
	}
	return events
}

func mergeCCAssistantChunk(existing *ccEvent, msg *ccMessage, usage ccUsage, toolCalls []ToolCall, toolIDs []string, textContent, thinking string) {
	// Update token counts to the finalized chunk (higher output or total tokens).
	existingTotal := existing.step.InputTokens + existing.step.OutputTokens + existing.step.CacheCreationTokens + existing.step.CacheReadTokens
	candTotal := usage.InputTokens + usage.OutputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens
	if usage.OutputTokens > existing.step.OutputTokens || (usage.OutputTokens == existing.step.OutputTokens && candTotal >= existingTotal) {
		existing.step.InputTokens = usage.InputTokens
		existing.step.OutputTokens = usage.OutputTokens
		existing.step.CacheCreationTokens = usage.CacheCreationInputTokens
		existing.step.CacheReadTokens = usage.CacheReadInputTokens
	}
	if existing.step.Model == "" && strings.TrimSpace(msg.Model) != "" {
		existing.step.Model = strings.TrimSpace(msg.Model)
	}
	for i, tc := range toolCalls {
		tid := toolIDs[i]
		if tid != "" {
			if _, dup := existing.toolUseIDs[tid]; dup {
				continue
			}
			existing.toolUseIDs[tid] = struct{}{}
		}
		existing.step.ToolCalls = append(existing.step.ToolCalls, tc)
	}
	if textContent != "" && existing.step.Content == "" {
		existing.step.Content = textContent
	}
	if thinking != "" && existing.step.Thinking == "" {
		existing.step.Thinking = thinking
	}
}

func appendCCUserLine(raw ccLine, events []*ccEvent) []*ccEvent {
	if raw.Message == nil {
		return events
	}
	blocks := decodeCCContentBlocks(raw.Message.Content)
	emittedToolResult := false
	for _, blk := range blocks {
		if blk.Type != "tool_result" {
			continue
		}
		emittedToolResult = true
		contentStr := decodeCCRawContent(blk.Content)
		status := "DONE"
		errMsg := ""
		if blk.IsError {
			status = "ERROR"
			errMsg = strings.TrimSpace(contentStr)
			if errMsg == "" {
				errMsg = "tool_result error"
			}
		}
		events = append(events, &ccEvent{
			kind: "tool_result",
			step: TranscriptStep{
				Source:    "MODEL",
				Type:      "GENERIC",
				Status:    status,
				CreatedAt: strings.TrimSpace(raw.Timestamp),
				Content:   contentStr,
				Error:     errMsg,
			},
		})
	}
	if !emittedToolResult {
		userText := decodeCCRawContent(raw.Message.Content)
		events = append(events, &ccEvent{
			kind: "user",
			step: TranscriptStep{
				Source:    "USER_EXPLICIT",
				Type:      "USER_INPUT",
				Status:    "DONE",
				CreatedAt: strings.TrimSpace(raw.Timestamp),
				Content:   userText,
			},
		})
	}
	return events
}

func decodeCCContentBlocks(raw json.RawMessage) []ccContentBlock {
	if len(raw) == 0 {
		return nil
	}
	var blocks []ccContentBlock
	if err := json.Unmarshal(raw, &blocks); err == nil {
		return blocks
	}
	return nil
}

func extractCCAssistantBlocks(blocks []ccContentBlock) ([]ToolCall, []string, string, string) {
	var toolCalls []ToolCall
	var toolIDs []string
	var textParts []string
	var thinkingParts []string

	for _, blk := range blocks {
		switch blk.Type {
		case "tool_use":
			if strings.TrimSpace(blk.Name) != "" {
				toolCalls = append(toolCalls, ToolCall{
					Name: strings.TrimSpace(blk.Name),
					Args: blk.Input,
				})
				toolIDs = append(toolIDs, strings.TrimSpace(blk.ID))
			}
		case "text":
			if blk.Text != "" {
				textParts = append(textParts, blk.Text)
			}
		case "thinking":
			if blk.Thinking != "" {
				thinkingParts = append(thinkingParts, blk.Thinking)
			}
		}
	}
	return toolCalls, toolIDs, strings.Join(textParts, "\n"), strings.Join(thinkingParts, "\n")
}

func decodeCCRawContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		return asStr
	}
	var blocks []ccContentBlock
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var parts []string
		for _, blk := range blocks {
			if blk.Text != "" {
				parts = append(parts, blk.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}
