package scheduler

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/strutil"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

var stdoutIsTerminal atomic.Bool

func init() {
	stdoutIsTerminal.Store(isTerminal(os.Stdout))
}

// NotificationPriority represents the priority/urgency of a notification
type NotificationPriority string

const (
	PriorityLow      NotificationPriority = "low"
	PriorityMedium   NotificationPriority = "medium"
	PriorityHigh     NotificationPriority = "high"
	PriorityCritical NotificationPriority = "critical"
)

// Level returns numeric priority ranking (1=low, 2=medium, 3=high, 4=critical).
func (p NotificationPriority) Level() int {
	switch p {
	case PriorityCritical:
		return 4
	case PriorityHigh:
		return 3
	case PriorityMedium:
		return 2
	case PriorityLow:
		return 1
	default:
		return 1
	}
}

// IsAtLeast returns true if p has equal or higher priority than min.
func (p NotificationPriority) IsAtLeast(min NotificationPriority) bool {
	return p.Level() >= min.Level()
}

const (
	notificationEventCompleted    = "completed"
	notificationEventFailed       = "failed"
	notificationEventStatusUpdate = "status_update"
)

// JobNotification represents a user-facing notification about a job
type JobNotification struct {
	JobID     string
	JobType   string
	Category  string
	Event     string // "completed", "failed", "status_update"
	Priority  NotificationPriority
	Title     string
	Message   string
	Duration  time.Duration
	Error     error
	Timestamp time.Time
	Metadata  map[string]any
}

// NotificationDisplay displays a notification to the user in an attention-grabbing way
type NotificationDisplay struct {
	logger      logging.Logger
	projectRoot string
}

// NewNotificationDisplay creates a new notification display
// NewNotificationDisplay creates a new notification display
func NewNotificationDisplay(logger logging.Logger) NotificationDisplayInterface {
	return NewNotificationDisplayForRoot(logger, "")
}

// NewNotificationDisplayForRoot creates a notification display bound to one kernel root.
func NewNotificationDisplayForRoot(logger logging.Logger, projectRoot string) NotificationDisplayInterface {
	return &NotificationDisplay{
		logger:      logger,
		projectRoot: projectRoot,
	}
}

// Display shows a notification to the user with attention-grabbing formatting
func (nd *NotificationDisplay) Display(notif *JobNotification) {
	// Always log to structured logger
	nd.logNotification(notif)

	// Display to terminal with attention-grabbing formatting
	nd.displayTerminalNotification(notif)

	// Try desktop notification (if available and appropriate)
	if notif.Priority.IsAtLeast(PriorityHigh) {
		nd.displayDesktopNotification(notif)
	}
}

// logNotification logs the notification to the structured logger
// DisplayTerminalNotification displays a notification in the terminal
func (nd *NotificationDisplay) DisplayTerminalNotification(notif *JobNotification) {
	nd.displayTerminalNotification(notif)
}

// DisplayDesktopNotification displays a notification on the desktop
func (nd *NotificationDisplay) DisplayDesktopNotification(notif *JobNotification) {
	nd.displayDesktopNotification(notif)
}

func (nd *NotificationDisplay) logNotification(notif *JobNotification) {
	fields := []logging.Field{
		logging.String(KeyJobID, notif.JobID),
		logging.String(KeyJobType, notif.JobType),
		logging.String(KeyCategory, notif.Category),
		logging.String("event", notif.Event),
		logging.String("priority", string(notif.Priority)),
	}

	if notif.Duration > 0 {
		fields = append(fields, logging.String(KeyDuration, notif.Duration.String()))
	}

	when.When(func() bool { return notif.Error != nil }).Then(func() {
		logging.Fluent(nd.logger).Error(notif.Title, notif.Error).WithFields(fields...).Log()
	}).OrElse(func() {
		logging.Fluent(nd.logger).Info(notif.Title).WithFields(fields...).Log()
	}).Run()
}

// displayTerminalNotification displays a prominent terminal notification
func (nd *NotificationDisplay) displayTerminalNotification(notif *JobNotification) {
	if nd == nil || notif == nil {
		return
	}
	// Check if we're in a TTY (interactive terminal)
	if !stdoutIsTerminal.Load() {
		// Not a TTY - just log, don't display fancy formatting
		return
	}

	// Build attention-grabbing message
	var icon string
	var colorCode string
	var resetCode = "\033[0m"

	switch notif.Event {
	case notificationEventCompleted:
		icon = strutil.GlyphSuccessEmoji
		colorCode = "\033[32m" // Green
	case notificationEventFailed:
		icon = strutil.GlyphFailureEmoji
		colorCode = "\033[31m" // Red
	case notificationEventStatusUpdate:
		icon = strutil.GlyphInfo
		colorCode = "\033[36m" // Cyan
	default:
		icon = "🔔"
		colorCode = "\033[33m" // Yellow
	}

	// Add priority indicator
	var priorityIndicator string
	switch notif.Priority {
	case PriorityCritical:
		priorityIndicator = "🚨 CRITICAL"
		colorCode = "\033[31;1m" // Bright red
	case PriorityHigh:
		priorityIndicator = strutil.GlyphWarning + "  HIGH"
		colorCode = "\033[33;1m" // Bright yellow
	case PriorityMedium:
		priorityIndicator = "📢 MEDIUM"
	case PriorityLow:
		priorityIndicator = strutil.GlyphInfo + "  LOW"
	}

	// Build message
	var lines []string
	lines = append(lines,
		"",
		fmt.Sprintf("%s%s═══════════════════════════════════════════════════════════%s", colorCode, strings.Repeat("═", 10), resetCode),
		fmt.Sprintf("%s%s %s %s%s", colorCode, icon, priorityIndicator, notif.Title, resetCode),
		fmt.Sprintf("%s%s═══════════════════════════════════════════════════════════%s", colorCode, strings.Repeat("═", 10), resetCode),
		fmt.Sprintf("  Job ID:    %s", notif.JobID),
		fmt.Sprintf("  Job Type:  %s", notif.JobType))
	if notif.Category != emptyValue {
		lines = append(lines, fmt.Sprintf("  Category:  %s", notif.Category))
	}
	if label := hostservice.InstanceLabel(nd.projectRoot); label != emptyValue {
		lines = append(lines, fmt.Sprintf("  Kernel:    %s", label))
	}
	if notif.Duration > 0 {
		lines = append(lines, fmt.Sprintf("  Duration:  %s", strutil.FormatDurationRoundedSeconds(notif.Duration)))
	}
	if notif.Message != emptyValue {
		lines = append(lines, fmt.Sprintf("  Message:   %s", notif.Message))
	}
	if notif.Error != nil {
		lines = append(lines, fmt.Sprintf("  Error:     %s", notif.Error.Error()))
	}
	lines = append(lines,
		fmt.Sprintf("  Time:      %s", zqktime.FormatLayoutUTC(notif.Timestamp, zqktime.LayoutDateTimeSpace)),
		fmt.Sprintf("%s%s═══════════════════════════════════════════════════════════%s", colorCode, strings.Repeat("═", 10), resetCode),
		"")

	// Write formatted notification through logger to ensure proper routing
	// In MCP mode, this will go to stderr via the logging framework
	// In normal mode, it will go to stdout (if logger is configured for stdout)
	formattedMsg := strings.Join(lines, "\n")
	SLog(nd.logger).Info(formattedMsg).NotifyType("terminal_display").Log()
}

// displayDesktopNotification displays a desktop notification (if available)
func (nd *NotificationDisplay) displayDesktopNotification(notif *JobNotification) {
	// Only show desktop notifications for high-priority events
	if !notif.Priority.IsAtLeast(PriorityHigh) {
		return
	}

	title, body := desktopNotificationText(nd.projectRoot, notif)
	_, err := runDesktopNotificationCommand(func() *exec.Cmd {
		return desktopNotificationCommand(runtime.GOOS, title, body, notif.Priority)
	})
	// Best effort: desktop notifications are optional.
	if err != nil && nd.logger != nil {
		SchedulerNotificationsLog(nd.logger).Debug(LogEventSchedulerNotificationsDesktopDisplayFailed).
			WithFields(append([]logging.Field{logging.String("os", runtime.GOOS)}, logErrField(err)...)...).
			Log()
	}
}

// desktopNotificationCommand builds the OS banner command for goos, or nil when unsupported.
func desktopNotificationCommand(goos, title, body string, priority NotificationPriority) *exec.Cmd {
	switch goos {
	case "darwin": // macOS
		// Use osascript to show notification with strict escaping (L:F-SEC-02)
		cleanBody := strings.ReplaceAll(strings.ReplaceAll(body, `\`, `\\`), `"`, `\"`)
		cleanTitle := strings.ReplaceAll(strings.ReplaceAll(title, `\`, `\\`), `"`, `\"`)
		script := fmt.Sprintf(`display notification "%s" with title "%s"`, cleanBody, cleanTitle)
		return execwrap.Command("osascript", "-e", script)
	case "linux":
		// Try notify-send (most common on Linux)
		urgency := "normal"
		if priority == PriorityCritical {
			urgency = "critical"
		}
		return execwrap.Command("notify-send", "-u", urgency, title, body)
	case "windows":
		// Use PowerShell for Windows 10+ notifications with XML escaping (L:F-SEC-02)
		xmlEscape := func(s string) string {
			s = strings.ReplaceAll(s, "&", "&amp;")
			s = strings.ReplaceAll(s, "<", "&lt;")
			s = strings.ReplaceAll(s, ">", "&gt;")
			s = strings.ReplaceAll(s, `"`, "&quot;")
			s = strings.ReplaceAll(s, "'", "&apos;")
			return s
		}
		cleanTitle := xmlEscape(title)
		cleanBody := xmlEscape(body)
		script := fmt.Sprintf(`[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null; [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] > $null; $xml = [Windows.Data.Xml.Dom.XmlDocument]::new(); $xml.LoadXml('<toast><visual><binding template="ToastText02"><text id="1">%s</text><text id="2">%s</text></binding></visual></toast>'); $toast = [Windows.UI.Notifications.ToastNotification]::new($xml); [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier("ZQK").Show($toast);`, cleanTitle, cleanBody)
		return execwrap.Command("powershell", "-Command", script)
	default:
		return nil
	}
}

// desktopNotificationText builds the OS banner title and body for one kernel.
func desktopNotificationText(projectRoot string, notif *JobNotification) (string, string) {
	if notif == nil {
		return hostservice.QualifyNotificationText(projectRoot, "", "")
	}
	body := notif.Message
	if body == emptyValue {
		body = fmt.Sprintf("Job %s (%s)", notif.JobID, notif.JobType)
	}
	return hostservice.QualifyNotificationText(projectRoot, notif.Title, body)
}

// isTerminal checks if the file descriptor is a terminal
func isTerminal(f *fileutil.File) bool {
	fileInfo, err := f.Stat()
	if err != nil {
		return false
	}
	return (fileInfo.Mode() & fileutil.ModeCharDevice) != 0
}

func populateCompletedNotification(notif *JobNotification, jobID, jobTitle, jobDescription string, duration time.Duration) {
	when.When(func() bool { return jobTitle != emptyValue }).Then(func() {
		notif.Title = fmt.Sprintf("%s - Completed", jobTitle)
	}).OrElse(func() {
		notif.Title = "Job Completed Successfully"
	}).Run()
	if jobTitle != emptyValue {
		when.When(func() bool { return duration > 0 }).Then(func() {
			notif.Message = fmt.Sprintf("%s (%s) completed in %s", jobTitle, jobID, strutil.FormatDurationRoundedSeconds(duration))
		}).OrElse(func() {
			notif.Message = fmt.Sprintf("%s (%s) completed", jobTitle, jobID)
		}).Run()
		if jobDescription != emptyValue {
			notif.Message += fmt.Sprintf("\n  %s", truncateNotificationDescription(jobDescription))
		}
		return
	}
	when.When(func() bool { return duration > 0 }).Then(func() {
		notif.Message = fmt.Sprintf("Job %s completed in %s", jobID, strutil.FormatDurationRoundedSeconds(duration))
	}).OrElse(func() {
		notif.Message = fmt.Sprintf("Job %s completed", jobID)
	}).Run()
}

func populateExecutionFailureNotification(notif *JobNotification, jobID, jobTitle, jobDescription string, err error) {
	when.When(func() bool { return jobTitle != emptyValue }).Then(func() {
		notif.Title = fmt.Sprintf("%s - Failed", jobTitle)
	}).OrElse(func() {
		notif.Title = "Job Failed"
	}).Run()
	if jobTitle != emptyValue {
		when.When(func() bool { return err != nil }).Then(func() {
			notif.Message = fmt.Sprintf("%s (%s) failed: %v", jobTitle, jobID, err)
		}).OrElse(func() {
			notif.Message = fmt.Sprintf("%s (%s) failed", jobTitle, jobID)
		}).Run()
		if jobDescription != emptyValue {
			notif.Message += fmt.Sprintf("\n  %s", truncateNotificationDescription(jobDescription))
		}
		return
	}
	when.When(func() bool { return err != nil }).Then(func() {
		notif.Message = fmt.Sprintf("Job %s failed: %v", jobID, err)
	}).OrElse(func() {
		notif.Message = fmt.Sprintf("Job %s failed", jobID)
	}).Run()
}

func ensureMinimumFailurePriority(notif *JobNotification, priority NotificationPriority) {
	priorityOrder := map[NotificationPriority]int{
		PriorityCritical: 4,
		PriorityHigh:     3,
		PriorityMedium:   2,
		PriorityLow:      1,
	}
	priorityValue := priorityOrder[priority]
	if priorityValue == 0 {
		priorityValue = 1
	}
	if priorityValue < priorityOrder[PriorityMedium] {
		notif.Priority = PriorityMedium
	}
}

// CreateJobNotification creates a notification from job execution details
func CreateJobNotification(jobID, jobType, category, event string, priority NotificationPriority, duration time.Duration, err error, metadata map[string]any) *JobNotification {
	jobTitle, _ := metadata[objects.FieldKeyJobTitle].(string)
	jobDescription, _ := metadata["job_description"].(string)

	notif := &JobNotification{
		JobID:     jobID,
		JobType:   jobType,
		Category:  category,
		Event:     event,
		Priority:  priority,
		Duration:  duration,
		Error:     err,
		Timestamp: time.Now(),
		Metadata:  metadata,
	}

	switch event {
	case notificationEventCompleted:
		populateCompletedNotification(notif, jobID, jobTitle, jobDescription, duration)
	case notificationEventFailed:
		populateExecutionFailureNotification(notif, jobID, jobTitle, jobDescription, err)
		ensureMinimumFailurePriority(notif, priority)
	case notificationEventStatusUpdate:
		notif.Title = "Job Status Update"
		status, statusOk := metadata[objects.FieldKeyStatus].(string)
		when.When(func() bool { return statusOk }).Then(func() {
			notif.Message = fmt.Sprintf("Job %s status: %s", jobID, status)
		}).OrElse(func() {
			notif.Message = fmt.Sprintf("Job %s status updated", jobID)
		}).Run()
	default:
		notif.Title = "Job Notification"
		notif.Message = fmt.Sprintf("Job %s: %s", jobID, event)
	}

	return notif
}

const notificationDescriptionMaxRunes = 100

func truncateNotificationDescription(desc string) string {
	if idx := strings.Index(desc, "\n"); idx > 0 {
		desc = desc[:idx]
	}
	return strutil.TruncateRunesWithSuffix(desc, notificationDescriptionMaxRunes)
}
