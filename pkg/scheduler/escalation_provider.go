package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/stringutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Compile-time interface checks
var (
	_ EscalationProvider = (*InboxEscalationProvider)(nil)
	_ EscalationProvider = (*CommandEscalationProvider)(nil)
	_ EscalationProvider = (*WebhookEscalationProvider)(nil)
	_ EscalationProvider = (*MacOSNotificationProvider)(nil)
	_ EscalationProvider = (*MultiEscalationProvider)(nil)
)

// EscalationSeverity indicates the urgency of an escalation.
type EscalationSeverity string

const (
	EscalationSeverityWarning  EscalationSeverity = "warning"
	EscalationSeverityCritical EscalationSeverity = "critical"
)

// EscalationNotice is the vendor-neutral data structure passed to any escalation provider.
// It contains all context needed for diagnosis without coupling to any specific
// agent, model provider, or delivery mechanism.
type EscalationNotice struct {
	Title            string             `json:"title"`
	Severity         EscalationSeverity `json:"severity"`
	Timestamp        string             `json:"timestamp,omitempty"`
	Issues           []string           `json:"issues"`
	Context          map[string]any     `json:"context,omitempty"`
	SuggestedActions []string           `json:"suggested_actions,omitempty"`
}

// EscalationProvider is the interface for delivering escalation notices.
// Implementations handle the specifics of how to reach the target:
//   - InboxEscalationProvider: writes JSON to a filesystem inbox directory
//   - CommandEscalationProvider: runs an arbitrary command (osascript, curl, custom CLI)
//   - WebhookEscalationProvider: POST to Slack, Discord, or generic webhook
//   - MacOSNotificationProvider: native desktop notification banner + sound
//   - MultiEscalationProvider: fan-out to multiple delivery channels
type EscalationProvider interface {
	Escalate(ctx context.Context, notice EscalationNotice) error
}

// EscalationTier pairs a failure threshold with a provider.
type EscalationTier struct {
	Threshold int
	Provider  EscalationProvider
	Name      string // For logging: "agent", "human", etc.
}

// EscalationChain evaluates failure counts against an ordered list of tiers
// and routes to the highest matching provider. Tiers must be ordered by
// threshold ascending.
type EscalationChain struct {
	Tiers []EscalationTier
}

// Evaluate checks the failure count against tiers and calls the highest
// matching provider. Only one provider is called per evaluation.
func (c *EscalationChain) Evaluate(ctx context.Context, failures int, notice EscalationNotice) error {
	var matched *EscalationTier
	for i := range c.Tiers {
		if failures >= c.Tiers[i].Threshold {
			matched = &c.Tiers[i]
		}
	}
	if matched == nil {
		return nil
	}
	return matched.Provider.Escalate(ctx, notice)
}

// --- Concrete Providers ---

// InboxEscalationProvider writes escalation notices as JSON files to a directory.
// Works for both human and agent inboxes. Maintains a canonical LATEST_ESCALATION.json
// and auto-prunes older timestamped files when MaxHistory > 0.
type InboxEscalationProvider struct {
	InboxDir   string
	MaxHistory int
	nowFn      func() time.Time
}

func (p *InboxEscalationProvider) Escalate(_ context.Context, notice EscalationNotice) error {
	now := time.Now
	if p.nowFn != nil {
		now = p.nowFn
	}
	nowUTC := now().UTC()
	if notice.Timestamp == "" {
		notice.Timestamp = nowUTC.Format(time.RFC3339)
	}
	logging.LogSwallowedError(fileutil.EnsureDir(p.InboxDir))

	data, err := json.MarshalIndent(notice, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal escalation notice: %w", err)
	}

	// Always write/overwrite the single latest escalation file atomically for easy inspection
	latestFile := filepath.Join(p.InboxDir, "LATEST_ESCALATION.json")
	if err := fileutil.WriteFileAtomic(latestFile, data, paths.FilePerm600); err != nil {
		return err
	}

	filename := fmt.Sprintf("CAP-ESCALATION-%s.json", nowUTC.Format("20060102-150405"))
	if err := fileutil.WriteFileAtomic(filepath.Join(p.InboxDir, filename), data, paths.FilePerm600); err != nil {
		return err
	}

	if p.MaxHistory > 0 {
		p.pruneHistory()
	}
	return nil
}

func (p *InboxEscalationProvider) pruneHistory() {
	entries, err := fileutil.ReadDir(p.InboxDir)
	if err != nil {
		return
	}
	var escalationFiles []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "CAP-ESCALATION-") && strings.HasSuffix(name, ".json") {
			escalationFiles = append(escalationFiles, name)
		}
	}
	if len(escalationFiles) <= p.MaxHistory {
		return
	}
	sort.Strings(escalationFiles)
	toRemove := len(escalationFiles) - p.MaxHistory
	for i := 0; i < toRemove; i++ {
		logging.LogSwallowedError(fileutil.Remove(filepath.Join(p.InboxDir, escalationFiles[i])))
	}
}

// WebhookEscalationProvider posts escalation notices to a webhook URL (e.g. Slack incoming webhook).
type WebhookEscalationProvider struct {
	WebhookURL string
	HTTPClient *http.Client
}

func (p *WebhookEscalationProvider) Escalate(ctx context.Context, notice EscalationNotice) error {
	if p.WebhookURL == "" {
		return fmt.Errorf("webhook URL is empty")
	}
	parsedURL, err := url.Parse(p.WebhookURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return fmt.Errorf("webhook URL must be a valid http or https URL with host: %q", p.WebhookURL)
	}

	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "🚨 *[CRITICAL] ZQK Alert*: %s\n", notice.Title)
	if len(notice.Issues) > 0 {
		sb.WriteString("*Issues:*\n")
		for _, issue := range notice.Issues {
			fmt.Fprintf(&sb, "• %s\n", issue)
		}
	}
	if len(notice.Context) > 0 {
		sb.WriteString("*Context:*\n")
		keys := make([]string, 0, len(notice.Context))
		for k := range notice.Context {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&sb, "• `%s`: %v\n", k, notice.Context[k])
		}
	}
	if len(notice.SuggestedActions) > 0 {
		sb.WriteString("*Suggested Actions:*\n")
		for i, act := range notice.SuggestedActions {
			fmt.Fprintf(&sb, "%d. `%s`\n", i+1, act)
		}
	}

	payload := map[string]any{
		"text": sb.String(),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal webhook payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook delivery failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		logging.LogSwallowedError(readErr)
		return fmt.Errorf("webhook rejected with status %d: %s", resp.StatusCode, string(respBody))
	}
	_, copyErr := io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	logging.LogSwallowedError(copyErr)
	return nil
}

// ResolveSlackWebhookURL resolves the Slack incoming webhook URL for CAP escalations and scheduler alerts.
// It checks environment variables (ZQK_AGENT_WEBHOOK_SLACK_ALL_AGENT_FARM, SLACK_WEBHOOK_URL, ESCALATION_SLACK_WEBHOOK_URL),
// .zqk/agent-runtime/escalation.json, .zqk/agent-runtime/agent_git_identity.env, and the project root .env,
// stripping surrounding whitespace and quotes.
func ResolveSlackWebhookURL(projectRoot string) string {
	// 1. Check environment variables
	if url := zqkenv.AgentWebhookSlackAllAgentFarm().Get(); strings.TrimSpace(url) != "" {
		return strings.Trim(strings.TrimSpace(url), "\"'")
	}
	if url := os.Getenv("SLACK_WEBHOOK_URL"); strings.TrimSpace(url) != "" {
		return strings.Trim(strings.TrimSpace(url), "\"'")
	}
	if url := os.Getenv("ESCALATION_SLACK_WEBHOOK_URL"); strings.TrimSpace(url) != "" {
		return strings.Trim(strings.TrimSpace(url), "\"'")
	}

	// 2. Check .zqk/agent-runtime/escalation.json
	if projectRoot != "" {
		configPath := paths.AgentRuntimeFile(projectRoot, "escalation.json")
		if data, err := fileutil.ReadFile(configPath); err == nil {
			var config struct {
				SlackWebhookURL string `json:"slack_webhook_url"`
			}
			if json.Unmarshal(data, &config) == nil && strings.TrimSpace(config.SlackWebhookURL) != "" {
				return strings.Trim(strings.TrimSpace(config.SlackWebhookURL), "\"'")
			}
		}

		// 3. Check .zqk/agent-runtime/agent_git_identity.env
		identityPath := paths.AgentRuntimeFile(projectRoot, paths.AgentGitIdentityFile)
		if data, err := fileutil.ReadFile(identityPath); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, zqkenv.AgentWebhookSlackAllAgentFarm().Name()+"=") {
					val := strings.TrimSpace(strings.TrimPrefix(line, zqkenv.AgentWebhookSlackAllAgentFarm().Name()+"="))
					if val != "" {
						return strings.Trim(val, "\"'")
					}
				}
				if strings.HasPrefix(line, "SLACK_WEBHOOK_URL=") {
					val := strings.TrimSpace(strings.TrimPrefix(line, "SLACK_WEBHOOK_URL="))
					if val != "" {
						return strings.Trim(val, "\"'")
					}
				}
			}
		}

		// 4. Check projectRoot .env
		envPath := filepath.Join(projectRoot, ".env")
		if data, err := fileutil.ReadFile(envPath); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, zqkenv.AgentWebhookSlackAllAgentFarm().Name()+"=") {
					val := strings.TrimSpace(strings.TrimPrefix(line, zqkenv.AgentWebhookSlackAllAgentFarm().Name()+"="))
					if val != "" {
						return strings.Trim(val, "\"'")
					}
				}
				if strings.HasPrefix(line, "SLACK_WEBHOOK_URL=") {
					val := strings.TrimSpace(strings.TrimPrefix(line, "SLACK_WEBHOOK_URL="))
					if val != "" {
						return strings.Trim(val, "\"'")
					}
				}
			}
		}
	}

	return ""
}

// MacOSNotificationProvider displays a native macOS desktop notification banner with sound.
type MacOSNotificationProvider struct {
	ProjectRoot string
}

func (p *MacOSNotificationProvider) Escalate(ctx context.Context, notice EscalationNotice) error {
	if runtime.GOOS != "darwin" {
		return nil
	}

	root := ""
	if p != nil {
		root = p.ProjectRoot
	}
	title, msg := macOSEscalationText(root, notice)

	out, err := runDesktopNotificationCommand(func() *exec.Cmd {
		return execwrap.CommandContext(ctx, "osascript",
			"-e", "on run argv",
			"-e", "display notification (item 1 of argv) with title (item 2 of argv) sound name \"Sosumi\"",
			"-e", "end run",
			"--", msg, title,
		)
	})
	if err != nil {
		return fmt.Errorf("macos notification failed: %s: %w", string(out), err)
	}
	return nil
}

const (
	macOSEscalationTitle         = "ZQK Scheduler Alert"
	macOSCriticalEscalationTitle = "🚨 ZQK Critical Escalation"
	macOSEscalationBodyLimit     = 120
	macOSEscalationBodyTrim      = 117
)

func macOSEscalationText(projectRoot string, notice EscalationNotice) (string, string) {
	msg := notice.Title
	if len(notice.Issues) > 0 {
		msg = notice.Issues[0]
	}
	if runes := []rune(msg); len(runes) > macOSEscalationBodyLimit {
		msg = string(runes[:macOSEscalationBodyTrim]) + "..."
	}

	title := macOSEscalationTitle
	if notice.Severity == EscalationSeverityCritical {
		title = macOSCriticalEscalationTitle
	}
	return hostservice.QualifyNotificationText(projectRoot, title, msg)
}

// MultiEscalationProvider broadcasts escalation notices to multiple providers.
type MultiEscalationProvider struct {
	Providers []EscalationProvider
}

func (m *MultiEscalationProvider) Escalate(ctx context.Context, notice EscalationNotice) error {
	var errs []string
	for _, p := range m.Providers {
		if p == nil {
			continue
		}
		if err := p.Escalate(ctx, notice); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("multi escalation encountered errors: %s", strings.Join(errs, "; "))
	}
	return nil
}

// CommandEscalationProvider runs an arbitrary command to deliver the escalation.
// The prompt is written to a temp file and the special token {prompt_file} in
// Args is replaced with its path. This supports:
//   - osascript (AppleScript for macOS chat injection)
//   - curl (HTTP POST to any API)
//   - custom CLIs (zqk agent prompt, model-specific CLIs)
//   - any future delivery mechanism
type CommandEscalationProvider struct {
	Command     string   // The command to run (e.g., "osascript", "curl", "zqk")
	Args        []string // Arguments, may contain {prompt_file} for substitution
	ProjectRoot string   // Used for temp file location
}

func (p *CommandEscalationProvider) Escalate(ctx context.Context, notice EscalationNotice) error {
	if err := stringutil.ErrorOnBlank(p.Command, "escalation command is empty"); err != nil {
		return err
	}
	// Build the prompt text from the notice
	prompt := notice.buildPrompt()

	// Write prompt to temp file for command to read
	promptDir := filepath.Join(fileutil.TempDir(), "zqk_escalation")
	if p.ProjectRoot != "" {
		promptDir = filepath.Join(p.ProjectRoot, paths.ProjectDataDir, paths.StateDir)
	}
	logging.LogSwallowedError(fileutil.EnsureDir(promptDir))
	promptFile := filepath.Join(promptDir, "cap_escalation_prompt.txt")
	if err := fileutil.WriteFileAtomic(promptFile, []byte(prompt), paths.FilePerm600); err != nil {
		return fmt.Errorf("failed to write prompt file: %w", err)
	}

	// Substitute {prompt_file} in args
	args := make([]string, len(p.Args))
	for i, arg := range p.Args {
		args[i] = strings.ReplaceAll(arg, "{prompt_file}", promptFile)
	}

	cmd := execwrap.CommandContext(ctx, p.Command, args...)
	cmd.Dir = p.ProjectRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("escalation command failed: %s: %w", string(out), err)
	}

	return nil
}

// buildPrompt creates a human/agent-readable prompt from the escalation notice.
func (n *EscalationNotice) buildPrompt() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\n\n", n.Title)

	if len(n.Issues) > 0 {
		sb.WriteString("Issues:\n")
		for _, issue := range n.Issues {
			fmt.Fprintf(&sb, "- %s\n", issue)
		}
		sb.WriteString("\n")
	}

	if len(n.Context) > 0 {
		sb.WriteString("Context:\n")
		keys := make([]string, 0, len(n.Context))
		for k := range n.Context {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&sb, "  %s: %v\n", k, n.Context[k])
		}
		sb.WriteString("\n")
	}

	if len(n.SuggestedActions) > 0 {
		sb.WriteString("Suggested actions:\n")
		for i, action := range n.SuggestedActions {
			fmt.Fprintf(&sb, "  %d. %s\n", i+1, action)
		}
	}

	return sb.String()
}
