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
			if raw.Message == nil {
				continue
			}
			msgID := strings.TrimSpace(raw.Message.ID)
			blocks := decodeCCContentBlocks(raw.Message.Content)
			toolCalls, toolIDs, textContent, thinking := extractCCAssistantBlocks(blocks)

			var inTok, outTok, cacheCreate, cacheRead int64
			if raw.Message.Usage != nil {
				inTok = raw.Message.Usage.InputTokens
				outTok = raw.Message.Usage.OutputTokens
				cacheCreate = raw.Message.Usage.CacheCreationInputTokens
				cacheRead = raw.Message.Usage.CacheReadInputTokens
			}

			if msgID != "" {
				if existing, ok := assistantByMsgID[msgID]; ok {
					// Update token counts to the finalized chunk (higher output or total tokens).
					existingTotal := existing.step.InputTokens + existing.step.OutputTokens + existing.step.CacheCreationTokens + existing.step.CacheReadTokens
					candTotal := inTok + outTok + cacheCreate + cacheRead
					if outTok > existing.step.OutputTokens || (outTok == existing.step.OutputTokens && candTotal >= existingTotal) {
						existing.step.InputTokens = inTok
						existing.step.OutputTokens = outTok
						existing.step.CacheCreationTokens = cacheCreate
						existing.step.CacheReadTokens = cacheRead
					}
					if existing.step.Model == "" && strings.TrimSpace(raw.Message.Model) != "" {
						existing.step.Model = strings.TrimSpace(raw.Message.Model)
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
					continue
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
					InputTokens:         inTok,
					OutputTokens:        outTok,
					CacheCreationTokens: cacheCreate,
					CacheReadTokens:     cacheRead,
					Thinking:            thinking,
					ToolCalls:           toolCalls,
					Content:             textContent,
				},
			}
			events = append(events, ev)
			if msgID != "" {
				assistantByMsgID[msgID] = ev
			}

		case "user":
			if raw.Message == nil {
				continue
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
		}
	}

	steps := make([]TranscriptStep, 0, len(events))
	for i, ev := range events {
		ev.step.StepIndex = i
		steps = append(steps, ev.step)
	}
	return steps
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
