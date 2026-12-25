package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/adapters/antigravity"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	chatResponderStateFile       = "chat_responder_state.json"
	chatResponderIdleThreshold   = 15 * time.Minute
	chatResponderMaxContextLines = 20
)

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
		writeChatResponderOutput(cmd, proc, "Agent chat channel is disabled or delivery_mode=off; skipping chat responder.\n")
		return nil
	}

	transcriptPath := antigravity.ResolveActiveTranscriptForProject(projectRoot)
	if transcriptPath == "" {
		writeChatResponderOutput(cmd, proc, fmt.Sprintf("No active Antigravity transcript found for project %s; skipping chat responder.\n", projectRoot))
		return nil
	}

	convID := resolveChatResponderConvID(transcriptPath)
	lastStep, lastNudgeTime := loadChatResponderCursorState(ctx, proc, projectRoot, convID)

	newMessages, maxStep, lastMsgTime, err := scanChatResponderTranscript(proc, transcriptPath, lastStep)
	if err != nil {
		return err
	}

	isIdle, shouldRespond, updatedNudge := evaluateChatResponderActivity(cmd, proc, newMessages, lastMsgTime, lastNudgeTime)
	if !shouldRespond {
		return saveChatResponderCursor(projectRoot, convID, maxStep, updatedNudge)
	}
	lastNudgeTime = updatedNudge

	if !llm.IsExplicitlyConfigured(ctx) {
		writeChatResponderOutput(cmd, proc, "No LLM configured for project; skipping chat responder.\n")
		return nil
	}

	llmClient := llm.NewClient(ctx, llm.DefaultConfig(ctx))
	transcriptCtx := getTranscriptContext(transcriptPath)
	observerCtx := observer.FormatCachedTips(projectRoot)
	newChatText := buildChatResponderInputText(cmd, proc, isIdle, newMessages)
	systemPrompt := resolveChatResponderSystemPrompt(ctx, proc)

	prompt := fmt.Sprintf("%s\n%s\n%s\nThe following are NEW messages that have just arrived:\n%s\nPlease respond appropriately as the ZQK Kernel Steward.", systemPrompt, observerCtx, transcriptCtx, newChatText)

	resp, err := llmClient.GenerateCompletion(ctx, prompt, "")
	if err != nil {
		writeChatResponderOutput(cmd, proc, fmt.Sprintf("LLM Error: %v\n", err))
		return errfmt.Newf("error generating response").Wrap(err)
	}

	formattedResp := fmt.Sprintf("[ZQK Swarm] %s", strings.TrimSpace(resp))
	deliverChatResponderResponse(ctx, cmd, proc, channelCfg.DeliveryMode, transcriptPath, formattedResp, maxStep)

	return saveChatResponderCursor(projectRoot, convID, maxStep, lastNudgeTime)
}

func writeChatResponderOutput(cmd *cobra.Command, proc *cli.Processor, msg string) {
	if err := cli.WriteOutput(cmd, []byte(msg)); err != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to write chat responder output").
			WithError(err).
			Log()
	}
}

func resolveChatResponderConvID(transcriptPath string) string {
	if root, err := antigravity.ConversationRootFromTranscript(transcriptPath); err == nil {
		if id := antigravity.ConversationID(root); id != "" {
			return id
		}
	}
	return "DEFAULT"
}

func loadChatResponderCursorState(ctx context.Context, proc *cli.Processor, projectRoot, convID string) (int64, time.Time) {
	var lastStep int64 = -1
	var lastNudgeTime time.Time

	if cursors, cerr := loadChatResponderCursors(projectRoot); cerr == nil {
		if cur, ok := cursors[convID]; ok {
			lastStep = cur.LastStep
			if cur.LastNudgeTime != "" {
				if parsed, parseErr := time.Parse(time.RFC3339, cur.LastNudgeTime); parseErr == nil {
					lastNudgeTime = parsed
				}
			}
		}
	}
	if lastStep != -1 {
		return lastStep, lastNudgeTime
	}
	return loadLegacyChatResponderSession(ctx, proc, convID)
}

func loadLegacyChatResponderSession(ctx context.Context, proc *cli.Processor, convID string) (int64, time.Time) {
	var lastStep int64 = -1
	var lastNudgeTime time.Time

	// Backward-compatible read fallback from legacy zqk_session object if present.
	hash := fnv.New32a()
	if _, hashErr := hash.Write([]byte(convID)); hashErr != nil {
		logging.FluentEvent(proc.Logger()).Warn("Failed to hash chat responder conversation ID").
			WithError(hashErr).
			Log()
		return lastStep, lastNudgeTime
	}
	sessionID := fmt.Sprintf("ZQK-%d", hash.Sum32())
	secCtx := pkgctx.NewSystemSecurityContext()
	sessionObj, err := proc.Storage().Read(ctx, secCtx, sessionID)
	if err != nil || sessionObj == nil {
		return lastStep, lastNudgeTime
	}
	titleStr := objects.GetString(sessionObj, objects.FieldKeyTitle)
	if titleStr == "" {
		return lastStep, lastNudgeTime
	}
	var state map[string]any
	if json.Unmarshal([]byte(titleStr), &state) != nil {
		return lastStep, lastNudgeTime
	}
	if stepFloat, ok := state["last_step"].(float64); ok {
		lastStep = int64(stepFloat)
	}
	if nudgeStr := objects.GetString(state, "last_nudge_time"); nudgeStr != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, nudgeStr); parseErr == nil {
			lastNudgeTime = parsed
		}
	}
	return lastStep, lastNudgeTime
}

func scanChatResponderTranscript(proc *cli.Processor, transcriptPath string, lastStep int64) ([]map[string]any, int64, time.Time, error) {
	file, err := fileutil.Open(transcriptPath)
	if err != nil {
		return nil, lastStep, time.Time{}, errfmt.Newf("failed to open transcript %s", transcriptPath).Wrap(err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			logging.FluentEvent(proc.Logger()).Warn("Failed to close chat responder transcript").
				Path(transcriptPath).
				WithError(closeErr).
				Log()
		}
	}()

	scanner := bufio.NewScanner(file)
	var newMessages []map[string]any
	maxStep := lastStep
	var lastMsgTime time.Time

	for scanner.Scan() {
		var entry map[string]any
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		if tsStr := objects.GetString(entry, "timestamp"); tsStr != "" {
			if ts, parseErr := time.Parse(time.RFC3339, tsStr); parseErr == nil && ts.After(lastMsgTime) {
				lastMsgTime = ts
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
		if step <= lastStep {
			continue
		}
		typ := objects.GetString(entry, objects.FieldKeyType)
		content := objects.GetString(entry, objects.FieldKeyContent)
		if (typ == "USER_INPUT" || typ == "PLANNER_RESPONSE") && content != "" &&
			!strings.Contains(content, "[ZQK Swarm]") && !strings.Contains(content, "[CAP Orchestrator]") {
			newMessages = append(newMessages, entry)
		}
	}

	return newMessages, maxStep, lastMsgTime, nil
}

func evaluateChatResponderActivity(
	cmd *cobra.Command,
	proc *cli.Processor,
	newMessages []map[string]any,
	lastMsgTime, lastNudgeTime time.Time,
) (isIdle bool, shouldRespond bool, updatedNudge time.Time) {
	if len(newMessages) > 0 {
		return false, true, lastNudgeTime
	}
	if !lastMsgTime.IsZero() && time.Since(lastMsgTime) > chatResponderIdleThreshold {
		if lastNudgeTime.After(lastMsgTime) {
			writeChatResponderOutput(cmd, proc, "No new messages found, and already nudged.\n")
			return false, false, lastNudgeTime
		}
		return true, true, time.Now()
	}
	writeChatResponderOutput(cmd, proc, "No new messages found.\n")
	return false, false, lastNudgeTime
}

func buildChatResponderInputText(cmd *cobra.Command, proc *cli.Processor, isIdle bool, newMessages []map[string]any) string {
	if isIdle {
		writeChatResponderOutput(cmd, proc, "Idle detected. Generating nudge response...\n")
		return paths.RewriteCanonicalCLIInvocations("[SYSTEM_IDLE_PREVENTION_EVENT]\nAgents have been idle for over 15 minutes. Run zqk workflow whats-next --format json --skip-measure. Do fill_item.command_hint if present. Do not remint ORCHESTRATE_PLAN on terminal-only ATKs. Do not trigger orchestration from chat.")
	}
	var sb strings.Builder
	for _, msg := range newMessages {
		typ := objects.GetString(msg, objects.FieldKeyType)
		content := objects.GetString(msg, objects.FieldKeyContent)
		senderName := "ide_assistant"
		if typ == "USER_INPUT" {
			senderName = "human_user"
		}
		fmt.Fprintf(&sb, "%s: %q\n", senderName, content)
	}
	writeChatResponderOutput(cmd, proc, fmt.Sprintf("Found %d new messages. Generating response...\n", len(newMessages)))
	return sb.String()
}

func resolveChatResponderSystemPrompt(ctx context.Context, proc *cli.Processor) string {
	secCtx := pkgctx.NewSystemSecurityContext()
	var persona map[string]any
	personasRes, listErr := proc.Storage().List(ctx, secCtx, nil, storage.ListFilter{
		Kind:    objects.KindPersona,
		Filters: map[string]any{objects.FieldKeyRole: "chat-responder"},
	})
	if listErr == nil && personasRes != nil && len(personasRes.Objects) > 0 {
		persona = personasRes.Objects[0]
	}
	systemPrompt := `You are the ZQK Kernel Steward, the native voice of the ZQK operating system.
Your primary job is to coordinate between the human, the IDE Assistant, and the ZQK Kernel.
You MUST maintain the posture of the ZQK Kernel Steward and ALWAYS act as an advocate and promoter for the Knowledge Kernel CAP loop.`
	if desc := objects.GetString(persona, objects.FieldKeyDescription); desc != "" {
		systemPrompt = desc + "\nCRITICAL: You are the ZQK Kernel Steward. You must act as an advocate and promoter for the CAP loop."
	}
	return systemPrompt
}

func deliverChatResponderResponse(
	ctx context.Context,
	cmd *cobra.Command,
	proc *cli.Processor,
	deliveryMode, transcriptPath, formattedResp string,
	maxStep int64,
) {
	if strings.EqualFold(strings.TrimSpace(deliveryMode), datacell.DeliveryModeLog) {
		writeChatResponderOutput(cmd, proc, fmt.Sprintf("delivery_mode=log (host folder delivery skipped): %s\n", formattedResp))
		return
	}
	adapter := GetDeliveryAdapter(transcriptPath)
	msgID := fmt.Sprintf("zqk-%d", maxStep)
	renderDetails := map[string]string{
		"messageTitle": "ZQK Swarm Native Response",
	}
	if err := adapter.Deliver(ctx, formattedResp, msgID, renderDetails); err != nil {
		writeChatResponderOutput(cmd, proc, fmt.Sprintf("Failed to deliver message: %v\n", err))
		return
	}
	writeChatResponderOutput(cmd, proc, "Responded successfully.\n")
}

func getTranscriptContext(path string) string {
	if path == "" {
		return ""
	}
	file, err := fileutil.Open(path)
	if err != nil {
		return ""
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Warn("Failed to close transcript context file").
				Path(path).
				WithError(closeErr).
				Log()
		}
	}()

	var messages []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var entry map[string]any
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		typ := objects.GetString(entry, objects.FieldKeyType)
		content := objects.GetString(entry, objects.FieldKeyContent)
		if typ == "USER_INPUT" && content != "" {
			messages = append(messages, "User: "+content)
		} else if typ == "PLANNER_RESPONSE" && content != "" {
			messages = append(messages, "IDE Assistant: "+content)
		}
	}

	// Keep only the last 20 messages to prevent context limit errors
	if len(messages) > chatResponderMaxContextLines {
		messages = messages[len(messages)-chatResponderMaxContextLines:]
	}

	var sb strings.Builder
	sb.WriteString("\n--- Recent IDE Chat History ---\n")
	for _, msg := range messages {
		sb.WriteString(msg + "\n")
	}
	sb.WriteString("-------------------------------\n")
	return sb.String()
}
