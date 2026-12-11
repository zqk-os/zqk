package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/adapters/antigravity"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const chatResponderStateFile = "chat_responder_state.json"

type chatResponderCursor struct {
	LastStep      int64  `json:"last_step"`
	LastNudgeTime string `json:"last_nudge_time,omitempty"`
}

func chatResponderStatePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.AgentRuntimeDir, chatResponderStateFile)
}

func loadChatResponderCursors(projectRoot string) (map[string]chatResponderCursor, error) {
	p := chatResponderStatePath(projectRoot)
	raw, err := fileutil.ReadFile(p)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return map[string]chatResponderCursor{}, nil
		}
		return nil, err
	}
	var cursors map[string]chatResponderCursor
	if err := json.Unmarshal(raw, &cursors); err != nil {
		return nil, err
	}
	if cursors == nil {
		cursors = map[string]chatResponderCursor{}
	}
	return cursors, nil
}

func saveChatResponderCursor(projectRoot, convID string, step int64, nudge time.Time) error {
	cursors, err := loadChatResponderCursors(projectRoot)
	if err != nil {
		cursors = map[string]chatResponderCursor{}
	}
	cur := chatResponderCursor{LastStep: step}
	if !nudge.IsZero() {
		cur.LastNudgeTime = nudge.UTC().Format(time.RFC3339)
	}
	cursors[convID] = cur
	p := chatResponderStatePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(p)); err != nil {
		return errfmt.Newf("ensure chat responder state dir").Wrap(err)
	}
	if err := fileutil.WriteSecureJSONIndent(p, cursors); err != nil {
		return errfmt.Newf("persist chat responder cursor").Wrap(err)
	}
	return nil
}

// NewChatResponderCmd creates the command for the native Chat Responder subagent
func NewChatResponderCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentChatResponderCommandBuilder()
	cmd.RunE = cli.WithProcessor(runChatResponder)
	return cmd
}

func runChatResponder(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	ctx := proc.OperationContext()
	projectRoot := proc.ProjectRoot()

	channelCfg, cfgErr := datacell.ReadAgentChatChannelConfig(projectRoot)
	if cfgErr != nil {
		return errfmt.Newf("read agent_chat_channel.json").Wrap(cfgErr)
	}
	if !channelCfg.Enabled || strings.EqualFold(strings.TrimSpace(channelCfg.DeliveryMode), datacell.DeliveryModeOff) {
		_ = cli.WriteOutput(cmd, []byte("Agent chat channel is disabled or delivery_mode=off; skipping chat responder.\n"))
		return nil
	}

	transcriptPath := antigravity.ResolveActiveTranscriptForProject(projectRoot)
	if transcriptPath == "" {
		_ = cli.WriteOutput(cmd, []byte(fmt.Sprintf("No active Antigravity transcript found for project %s; skipping chat responder.\n", projectRoot)))
		return nil
	}

	convID := "DEFAULT"
	if root, err := antigravity.ConversationRootFromTranscript(transcriptPath); err == nil {
		if id := antigravity.ConversationID(root); id != "" {
			convID = id
		}
	}

	var lastStep int64 = -1
	var lastNudgeTime time.Time
	secCtx := pkgctx.NewSystemSecurityContext()

	if cursors, cerr := loadChatResponderCursors(projectRoot); cerr == nil {
		if cur, ok := cursors[convID]; ok {
			lastStep = cur.LastStep
			if cur.LastNudgeTime != "" {
				lastNudgeTime, _ = time.Parse(time.RFC3339, cur.LastNudgeTime)
			}
		}
	}
	if lastStep == -1 {
		// Backward-compatible read fallback from legacy zqk_session object if present.
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(convID))
		sessionID := fmt.Sprintf("ZQK-%d", hash.Sum32())
		if sessionObj, err := proc.Storage().Read(ctx, secCtx, sessionID); err == nil && sessionObj != nil {
			if titleStr, ok := sessionObj[objects.FieldKeyTitle].(string); ok {
				var state map[string]any
				if json.Unmarshal([]byte(titleStr), &state) == nil {
					if stepFloat, ok := state["last_step"].(float64); ok {
						lastStep = int64(stepFloat)
					}
					if nudgeStr, ok := state["last_nudge_time"].(string); ok {
						lastNudgeTime, _ = time.Parse(time.RFC3339, nudgeStr)
					}
				}
			}
		}
	}

	saveState := func(step int64, nudge time.Time) error {
		return saveChatResponderCursor(projectRoot, convID, step, nudge)
	}

	file, err := fileutil.Open(transcriptPath)
	if err != nil {
		return errfmt.Newf("failed to open transcript %s", transcriptPath).Wrap(err)
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	var newMessages []map[string]any
	var maxStep int64 = lastStep

	var lastMsgTime time.Time
	for scanner.Scan() {
		var entry map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &entry); err == nil {
			if tsStr, ok := entry["timestamp"].(string); ok {
				if ts, err := time.Parse(time.RFC3339, tsStr); err == nil {
					if ts.After(lastMsgTime) {
						lastMsgTime = ts
					}
				}
			}
			stepFloat, ok := entry["step_index"].(float64)
			if !ok {
				continue
			}
			step := int64(stepFloat)
			if step > maxStep {
				maxStep = step
			}
			if step > lastStep {
				typ, _ := entry[objects.FieldKeyType].(string)
				content, _ := entry[objects.FieldKeyContent].(string)

				if (typ == "USER_INPUT" || typ == "PLANNER_RESPONSE") && content != "" && !strings.Contains(content, "[ZQK Swarm]") && !strings.Contains(content, "[CAP Orchestrator]") {
					newMessages = append(newMessages, entry)
				}
			}
		}
	}

	var isIdle bool
	if len(newMessages) == 0 {
		if !lastMsgTime.IsZero() && time.Since(lastMsgTime) > 15*time.Minute {
			if lastNudgeTime.After(lastMsgTime) {
				_ = cli.WriteOutput(cmd, []byte("No new messages found, and already nudged.\n"))
				return saveState(maxStep, lastNudgeTime)
			}
			isIdle = true
			lastNudgeTime = time.Now()
		} else {
			_ = cli.WriteOutput(cmd, []byte("No new messages found.\n"))
			return saveState(maxStep, lastNudgeTime)
		}
	}

	if !llm.IsExplicitlyConfigured(ctx) {
		_ = cli.WriteOutput(cmd, []byte("No LLM configured for project; skipping chat responder.\n"))
		return nil
	}

	llmClient := llm.NewClient(ctx, llm.DefaultConfig(ctx))
	if llmClient == nil {
		return fmt.Errorf("failed to init LLM client")
	}

	// Build transcript context
	transcriptCtx := getTranscriptContext(transcriptPath)

	observerCtx := observer.FormatCachedTips(projectRoot)

	// Aggregate new messages to respond to
	var newChatText string
	if isIdle {
		newChatText = paths.RewriteCanonicalCLIInvocations("[SYSTEM_IDLE_PREVENTION_EVENT]\nAgents have been idle for over 15 minutes. Run zqk workflow whats-next --format json --skip-measure. Do fill_item.command_hint if present. Do not remint ORCHESTRATE_PLAN on terminal-only ATKs. Do not trigger orchestration from chat.")
		_ = cli.WriteOutput(cmd, []byte("Idle detected. Generating nudge response...\n"))
	} else {
		var sb strings.Builder
		for _, msg := range newMessages {
			typ, _ := msg[objects.FieldKeyType].(string)
			content, _ := msg[objects.FieldKeyContent].(string)
			senderName := "ide_assistant"
			if typ == "USER_INPUT" {
				senderName = "human_user"
			}
			sb.WriteString(fmt.Sprintf("%s: %q\n", senderName, content))
		}
		newChatText = sb.String()
		_ = cli.WriteOutput(cmd, []byte(fmt.Sprintf("Found %d new messages. Generating response...\n", len(newMessages))))
	}

	secCtx = pkgctx.NewSystemSecurityContext()
	var persona map[string]any
	personasRes, listErr := proc.Storage().List(ctx, secCtx, nil, storage.ListFilter{
		Kind:    objects.KindPersona,
		Filters: map[string]any{objects.FieldKeyRole: "chat-responder"},
	})
	if listErr == nil && len(personasRes.Objects) > 0 {
		persona = personasRes.Objects[0]
	}
	systemPrompt := `You are the ZQK Kernel Steward, the native voice of the ZQK operating system.
Your primary job is to coordinate between the human, the IDE Assistant, and the ZQK Kernel.
You MUST maintain the posture of the ZQK Kernel Steward and ALWAYS act as an advocate and promoter for the Knowledge Kernel CAP loop.`
	if persona != nil {
		if desc, ok := persona[objects.FieldKeyDescription].(string); ok && desc != "" {
			systemPrompt = desc + "\nCRITICAL: You are the ZQK Kernel Steward. You must act as an advocate and promoter for the CAP loop."
		}
	}

	prompt := fmt.Sprintf("%s\n%s\n%s\nThe following are NEW messages that have just arrived:\n%s\nPlease respond appropriately as the ZQK Kernel Steward.", systemPrompt, observerCtx, transcriptCtx, newChatText)

	resp, err := llmClient.GenerateCompletion(ctx, prompt, "")
	if err != nil {
		_ = cli.WriteOutput(cmd, []byte(fmt.Sprintf("LLM Error: %v\n", err)))
		return errfmt.Newf("error generating response").Wrap(err)
	}

	formattedResp := fmt.Sprintf("[ZQK Swarm] %s", strings.TrimSpace(resp))

	if strings.EqualFold(strings.TrimSpace(channelCfg.DeliveryMode), datacell.DeliveryModeLog) {
		_ = cli.WriteOutput(cmd, []byte(fmt.Sprintf("delivery_mode=log (host folder delivery skipped): %s\n", formattedResp)))
	} else {
		adapter := GetDeliveryAdapter(transcriptPath)
		msgID := fmt.Sprintf("zqk-%d", maxStep)
		renderDetails := map[string]string{
			"messageTitle": "ZQK Swarm Native Response",
		}

		if err := adapter.Deliver(ctx, formattedResp, msgID, renderDetails); err != nil {
			_ = cli.WriteOutput(cmd, []byte(fmt.Sprintf("Failed to deliver message: %v\n", err)))
		} else {
			_ = cli.WriteOutput(cmd, []byte("Responded successfully.\n"))
		}
	}

	return saveState(maxStep, lastNudgeTime)
}

func getTranscriptContext(path string) string {
	if path == "" {
		return ""
	}
	file, err := fileutil.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()

	var messages []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var entry map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &entry); err == nil {
			typ, _ := entry[objects.FieldKeyType].(string)
			content, _ := entry[objects.FieldKeyContent].(string)
			if typ == "USER_INPUT" && content != "" {
				messages = append(messages, "User: "+content)
			} else if typ == "PLANNER_RESPONSE" && content != "" {
				messages = append(messages, "IDE Assistant: "+content)
			}
		}
	}

	// Keep only the last 20 messages to prevent context limit errors
	if len(messages) > 20 {
		messages = messages[len(messages)-20:]
	}

	var sb strings.Builder
	sb.WriteString("\n--- Recent IDE Chat History ---\n")
	for _, msg := range messages {
		sb.WriteString(msg + "\n")
	}
	sb.WriteString("-------------------------------\n")
	return sb.String()
}
