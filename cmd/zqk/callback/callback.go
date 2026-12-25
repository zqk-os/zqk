package callback

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/outputtypes"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const emptyValue = ""

// NewCallbackCmd creates the callback command
func NewCallbackCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Handle scheduler job callbacks and notifications",
		"Handle scheduler job callbacks and notifications.",
		"",
		"This command receives callback events from scheduler jobs and routes them",
		"to designated log files based on the current account or specified path.",
	).
		ExcludeCommonFlags()

	callbackCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewCallbackCommandBuilder(

	// Apply help builder to command
	), &cobra.Command{
		Use: "callback",
	})

	helpBuilder.ApplyToCommand(callbackCmd)

	callbackCmd.AddCommand(NewNotifyCmd())

	return callbackCmd
}

// NewNotifyCmd creates the notify command for receiving callback events
func NewNotifyCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Receive and log scheduler job callback events",
		"Receive scheduler job callback events and write them to a log file.",
		"",
		"This command reads JSON payload from stdin (provided by scheduler callback system)",
		"and writes formatted output to a log file. The log file location can be:",
		"- Account-based: Automatically determined from current account (default)",
		"- Custom: Specified via --log-file flag",
		"",
		"The command is designed to be used as a callback handler:",
		"  "+paths.CLICommandName+" scheduler submit \"command\" --callback-completion \""+paths.CLICommandName+" callback notify\"",
		"",
		"Output formats:",
		"  - text (default): Human-readable formatted logs",
		"  - jsonl: JSONL format (newline-delimited JSON) - ideal for log aggregation",
		"  - json: Pretty-printed JSON format",
	).
		AddExample("Use account-based log file with default text format", "%s callback notify < callback-payload.json").
		AddExample("Use JSONL format for structured logging", "%s callback notify --format jsonl --log-file event-log.json < callback-payload.json").
		AddExample("Use custom log file with text format", "%s callback notify --log-file /tmp/job-results.log < callback-payload.json").
		AddExample("Use as callback in scheduler submit with JSONL format", "%s scheduler submit \"echo test\" --callback-completion \"%s callback notify --format jsonl\"").
		ExcludeCommonFlags()

	notifyCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewCallbackNotifyCommandBuilder(), &cobra.Command{
		Use: "notify",
	})
	cli.BindAsyncProgress(notifyCmd, func(cmd *cobra.Command, args []string) error {
		ctx := cli.GetContext(cmd)
		if ctx == nil {
			return errfmt.Errorf("failed to get context")
		}
		return handleCallback(ctx, cmd)
	})

	// Apply help builder to command
	helpBuilder.ApplyToCommand(notifyCmd)

	notifyCmd.Flags().StringP("log-file", "l", "", fmt.Sprintf("Log file path (default: system.log in %s/%s/)", paths.ProjectDataDir, paths.CallbackDir))
	notifyCmd.Flags().BoolP("append", "a", true, "Append to log file")
	notifyCmd.Flags().Int("queue-size", 0, "Queue size for buffering (0 = disabled, no queue)")
	notifyCmd.Flags().String("sort", callbackSortTimestamp, "Sorting strategy: timestamp (oldest first) or priority (highest first)")
	// Default off: log-only notify stays unchanged for existing public callers.
	// Seat workers pass --stamp-mesh-status so hourglass completion is visible
	// without undirected wake → inbox_unacked floods.
	notifyCmd.Flags().Bool("stamp-mesh-status", false, "After logging, stamp undirected mesh_status on the agent feed (hourglass observability; does not fill inbox_unacked)")
	notifyCmd.Flags().String("clear-inflight", "", "Remove this inflight lock file after a successful log write (agent-commit / hourglass)")

	cli.AddCommonFlags(notifyCmd)
	return notifyCmd
}

type callbackOptions struct {
	logFile       string
	appendMode    bool
	queueSize     int
	sortStrategy  string
	stampMesh     bool
	clearInflight string
}

func getCallbackStringFlag(cmd *cobra.Command, name, fallback string) string {
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return fallback
	}
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		return fallback
	}
	return val
}

func getCallbackBoolFlag(cmd *cobra.Command, name string, fallback bool) bool {
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return fallback
	}
	val, err := cmd.Flags().GetBool(name)
	if err != nil {
		return fallback
	}
	return val
}

func getCallbackIntFlag(cmd *cobra.Command, name string, fallback int) int {
	if cmd == nil || cmd.Flags() == nil || cmd.Flags().Lookup(name) == nil {
		return fallback
	}
	val, err := cmd.Flags().GetInt(name)
	if err != nil {
		return fallback
	}
	return val
}

func readCallbackOptions(cmd *cobra.Command) callbackOptions {
	return callbackOptions{
		logFile:       getCallbackStringFlag(cmd, "log-file", ""),
		appendMode:    getCallbackBoolFlag(cmd, "append", true),
		queueSize:     getCallbackIntFlag(cmd, "queue-size", 0),
		sortStrategy:  getCallbackStringFlag(cmd, "sort", callbackSortTimestamp),
		stampMesh:     getCallbackBoolFlag(cmd, "stamp-mesh-status", false),
		clearInflight: getCallbackStringFlag(cmd, "clear-inflight", ""),
	}
}

func resolveCallbackLogFile(projectRoot, logFile string) (string, error) {
	if logFile != emptyValue {
		return logFile, nil
	}
	// Use system account as default (standard pattern in CLI commands).
	// Users can specify custom log file via --log-file if needed.
	logsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CallbackDir)
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm755); err != nil {
		return "", errfmt.Newf("failed to create logs directory").Wrap(err)
	}
	return filepath.Join(logsDir, fmt.Sprintf("%s.log", callbackSystemAccountID)), nil
}

func readCallbackPayload(cmd *cobra.Command) (map[string]any, error) {
	in := io.Reader(os.Stdin)
	if cmd != nil {
		if r, ok := pkgctx.GetStdinReaderFromContext(cmd.Context()); ok && r != nil {
			in = r
		}
	}
	payloadBytes, err := io.ReadAll(in)
	if err != nil {
		return nil, errfmt.Newf("failed to read stdin").Wrap(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return nil, errfmt.Newf("failed to parse JSON payload").Wrap(err)
	}
	return payload, nil
}

func resolveCallbackSorter(sortStrategy string) (Sorter, error) {
	switch sortStrategy {
	case callbackSortPriority:
		return &PrioritySorter{}, nil
	case callbackSortTimestamp, "":
		return &TimestampSorter{}, nil
	default:
		return nil, errfmt.Errorf("invalid sort strategy: %s (must be '%s' or '%s')", sortStrategy, callbackSortTimestamp, callbackSortPriority)
	}
}

func resolveCallbackFormat(cmd *cobra.Command) string {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSONL:
		return outputtypes.IDJSONL
	case cli.FormatJSON:
		return outputtypes.IDJSON
	case cli.FormatYAML:
		return outputtypes.IDYAML
	case cli.FormatTable:
		return outputtypes.IDText
	default:
		return outputtypes.IDText
	}
}

func handleCallback(cliCtx *cli.Context, cmd *cobra.Command) error {
	projectRoot := cliCtx.ProjectRoot
	if projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
		if projectRoot == emptyValue {
			return errfmt.Errorf("project root not found")
		}
	}

	opts := readCallbackOptions(cmd)
	logFile, err := resolveCallbackLogFile(projectRoot, opts.logFile)
	if err != nil {
		return err
	}
	payload, err := readCallbackPayload(cmd)
	if err != nil {
		return err
	}
	sorter, err := resolveCallbackSorter(opts.sortStrategy)
	if err != nil {
		return err
	}
	format := resolveCallbackFormat(cmd)

	processor := GetProcessor()
	if opts.queueSize > 0 {
		if err := processor.Initialize(projectRoot, logFile, opts.appendMode, opts.queueSize, sorter, format); err != nil {
			return errfmt.Newf("failed to initialize processor").Wrap(err)
		}
		if err := processor.Enqueue(payload); err != nil {
			return errfmt.Newf("failed to enqueue callback").Wrap(err)
		}
		maybeStampSchedulerMeshStatus(opts.stampMesh, projectRoot, payload)
		maybeClearInflight(opts.clearInflight)
		return nil
	}

	if err := processor.ProcessDirect(projectRoot, logFile, opts.appendMode, payload, format); err != nil {
		return err
	}
	maybeStampSchedulerMeshStatus(opts.stampMesh, projectRoot, payload)
	maybeClearInflight(opts.clearInflight)
	return nil
}

// maybeStampSchedulerMeshStatus is best-effort: durable log already succeeded.
func maybeStampSchedulerMeshStatus(enabled bool, projectRoot string, payload map[string]any) {
	if !enabled {
		return
	}
	if err := stampSchedulerCallbackMeshStatus(projectRoot, payload); err != nil {
		logging.LogSwallowedError(err)
	}
}

func maybeClearInflight(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if err := fileutil.Remove(path); err != nil && !fileutil.IsNotExist(err) {
		logging.LogSwallowedError(err)
	}
}
