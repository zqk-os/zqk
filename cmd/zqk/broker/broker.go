// Package broker implements the `zqk broker` command group for inspecting and
// diagnosing the local privileged capability broker daemon.
package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	emptyValue = ""

	statusHealthy   = "healthy"
	statusDegraded  = "degraded"
	statusUnhealthy = "unhealthy"

	checkPass = "pass"
	checkWarn = "warn"
	checkFail = "fail"

	reachabilityHealthy      = "healthy"
	reachabilityNotListening = "not_listening"
	reachabilityUnreachable  = "unreachable"
	reachabilityInsecure     = "insecure"

	groupWorldPermMask os.FileMode = 0o077
	doctorPingTimeout              = 2 * time.Second
)

// SocketDiagnostic captures the local Unix domain socket preflight checks.
type SocketDiagnostic struct {
	Path          string `json:"path"`
	Exists        bool   `json:"exists"`
	IsSocket      bool   `json:"is_socket"`
	Mode          string `json:"mode,omitempty"`
	PermissionsOK bool   `json:"permissions_ok"`
	OwnerUID      int    `json:"owner_uid"`
	ExpectedUID   int    `json:"expected_uid"`
	OwnerMatches  bool   `json:"owner_matches"`
	Reachability  string `json:"reachability"`
	Status        string `json:"status"`
	Detail        string `json:"detail"`
}

// GrantsDiagnostic captures the signed capability grant inventory summary.
type GrantsDiagnostic struct {
	ActiveCount int    `json:"active_count"`
	TotalCount  int    `json:"total_count"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
}

// AuditDiagnostic captures the tamper-evident broker audit chain verification result.
type AuditDiagnostic struct {
	Path        string `json:"path"`
	IntegrityOK bool   `json:"integrity_ok"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
}

// DoctorReport is the structured diagnostic output of `zqk broker doctor`.
type DoctorReport struct {
	Status           string           `json:"status"`
	ProjectRoot      string           `json:"project_root"`
	Socket           SocketDiagnostic `json:"socket"`
	CapabilityGrants GrantsDiagnostic `json:"capability_grants"`
	AuditChain       AuditDiagnostic  `json:"audit_chain"`
	Failures         []string         `json:"failures,omitempty"`
	Warnings         []string         `json:"warnings,omitempty"`
}

// NewBrokerCmd creates the top-level `zqk broker` command group.
func NewBrokerCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerCommandBuilder()
	cmd.AddCommand(newDoctorCmd(), newServeCmd(), newGrantsCmd(), newAuditCmd())
	return cmd
}

func resolveProjectRoot(cmd *cobra.Command) (string, error) {
	if ctx := cli.GetContext(cmd); ctx != nil && strings.TrimSpace(ctx.ProjectRoot) != emptyValue {
		return strings.TrimSpace(ctx.ProjectRoot), nil
	}
	root := cli.ResolveProjectRoot(".")
	if strings.TrimSpace(root) == emptyValue {
		return emptyValue, errfmt.Errorf("project root not found; run inside a ZQK project")
	}
	return root, nil
}

func newDoctorCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerDoctorCommandBuilder()
	cmd.RunE = executeDoctorCmd
	return cmd
}

func executeDoctorCmd(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveProjectRoot(cmd)
	if err != nil {
		return err
	}
	socketOverride, err := cmd.Flags().GetString("socket")
	if err != nil {
		return err
	}
	jsonOut, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	report := RunDoctor(ctx, projectRoot, strings.TrimSpace(socketOverride))
	if jsonOut {
		if err := printJSON(cmd, report); err != nil {
			return err
		}
	} else {
		printHumanReport(cmd, report)
	}

	if len(report.Failures) > 0 {
		return errfmt.Errorf("broker doctor failed (%d issue(s)): %s", len(report.Failures), strings.Join(report.Failures, "; "))
	}
	return nil
}

// RunDoctor executes all local broker preflight checks without exposing any secret material.
func RunDoctor(ctx context.Context, projectRoot, socketOverride string) DoctorReport {
	report := DoctorReport{
		Status:      statusHealthy,
		ProjectRoot: projectRoot,
	}

	sockPath := strings.TrimSpace(socketOverride)
	if sockPath == emptyValue {
		sockPath = pkgbroker.ResolveBrokerSocketPath(projectRoot)
	}

	report.Socket = diagnoseSocket(ctx, sockPath, &report)
	report.CapabilityGrants = diagnoseGrants(projectRoot, &report)
	report.AuditChain = diagnoseAuditChain(projectRoot, &report)

	switch {
	case len(report.Failures) > 0:
		report.Status = statusUnhealthy
	case len(report.Warnings) > 0:
		report.Status = statusDegraded
	default:
		report.Status = statusHealthy
	}

	return report
}

func diagnoseSocket(ctx context.Context, sockPath string, report *DoctorReport) SocketDiagnostic {
	expectedUID := os.Getuid()
	diag := SocketDiagnostic{
		Path:        sockPath,
		OwnerUID:    -1,
		ExpectedUID: expectedUID,
	}

	info, err := fileutil.Lstat(sockPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			diag.Exists = false
			diag.Reachability = reachabilityNotListening
			diag.Status = checkWarn
			diag.Detail = "socket file does not exist (broker daemon not listening)"
			report.Warnings = append(report.Warnings, diag.Detail)
			return diag
		}
		diag.Reachability = reachabilityUnreachable
		diag.Status = checkFail
		diag.Detail = pkgbroker.RedactCredentials(fmt.Sprintf("unable to stat socket: %v", err), nil)
		report.Failures = append(report.Failures, diag.Detail)
		return diag
	}

	diag.Exists = true
	perm := info.Mode().Perm()
	diag.Mode = fmt.Sprintf("%04o", perm)
	diag.IsSocket = info.Mode()&os.ModeSocket != 0

	if ownerUID, known := ownerUIDFromFileInfo(info); known {
		diag.OwnerUID = ownerUID
		diag.OwnerMatches = ownerUID == expectedUID
	} else {
		diag.OwnerMatches = true
	}

	if !diag.IsSocket {
		diag.Reachability = reachabilityInsecure
		diag.Status = checkFail
		diag.Detail = fmt.Sprintf("path %s exists but is not a Unix domain socket (mode %s)", sockPath, diag.Mode)
		report.Failures = append(report.Failures, diag.Detail)
		return diag
	}

	if perm&groupWorldPermMask != 0 {
		diag.PermissionsOK = false
		diag.Reachability = reachabilityInsecure
		diag.Status = checkFail
		diag.Detail = fmt.Sprintf("insecure socket permissions %s (expected 0600; group/world access forbidden)", diag.Mode)
		report.Failures = append(report.Failures, diag.Detail)
		return diag
	}
	diag.PermissionsOK = true

	if !diag.OwnerMatches {
		diag.Reachability = reachabilityInsecure
		diag.Status = checkFail
		diag.Detail = fmt.Sprintf("socket owner uid %d does not match current uid %d", diag.OwnerUID, diag.ExpectedUID)
		report.Failures = append(report.Failures, diag.Detail)
		return diag
	}

	pingCtx, cancel := context.WithTimeout(ctx, doctorPingTimeout)
	defer cancel()
	client := pkgbroker.NewSocketClient(sockPath)
	client.DialTimeout = doctorPingTimeout
	if pingErr := client.Ping(pingCtx); pingErr != nil {
		diag.Reachability = reachabilityNotListening
		diag.Status = checkWarn
		diag.Detail = pkgbroker.RedactCredentials(fmt.Sprintf("socket present but not listening: %v", pingErr), nil)
		report.Warnings = append(report.Warnings, diag.Detail)
		return diag
	}

	diag.Reachability = reachabilityHealthy
	diag.Status = checkPass
	diag.Detail = "listening and verified (mode 0600, owner UID matches)"
	return diag
}

func diagnoseGrants(projectRoot string, report *DoctorReport) GrantsDiagnostic {
	store, err := guard.NewCapabilityGrantStore(projectRoot, nil)
	if err != nil {
		detail := pkgbroker.RedactCredentials(fmt.Sprintf("capability grant store error: %v", err), nil)
		report.Failures = append(report.Failures, detail)
		return GrantsDiagnostic{
			Status: checkFail,
			Detail: detail,
		}
	}

	active, err := store.ListCapabilityGrants(guard.CapabilityGrantFilter{})
	if err != nil {
		detail := pkgbroker.RedactCredentials(fmt.Sprintf("list active capability grants failed: %v", err), nil)
		report.Failures = append(report.Failures, detail)
		return GrantsDiagnostic{
			Status: checkFail,
			Detail: detail,
		}
	}

	all, err := store.ListCapabilityGrants(guard.CapabilityGrantFilter{
		IncludeRevoked:  true,
		IncludeExpired:  true,
		IncludeConsumed: true,
	})
	if err != nil {
		detail := pkgbroker.RedactCredentials(fmt.Sprintf("list all capability grants failed: %v", err), nil)
		report.Failures = append(report.Failures, detail)
		return GrantsDiagnostic{
			Status: checkFail,
			Detail: detail,
		}
	}

	return GrantsDiagnostic{
		ActiveCount: len(active),
		TotalCount:  len(all),
		Status:      checkPass,
		Detail:      fmt.Sprintf("%d active capability grant(s) (%d total)", len(active), len(all)),
	}
}

func diagnoseAuditChain(projectRoot string, report *DoctorReport) AuditDiagnostic {
	auditLog, err := pkgbroker.NewAuditLog(projectRoot)
	if err != nil {
		detail := pkgbroker.RedactCredentials(fmt.Sprintf("audit log initialization failed: %v", err), nil)
		report.Failures = append(report.Failures, detail)
		return AuditDiagnostic{
			IntegrityOK: false,
			Status:      checkFail,
			Detail:      detail,
		}
	}

	if verifyErr := auditLog.VerifyChain(); verifyErr != nil {
		detail := pkgbroker.RedactCredentials(fmt.Sprintf("audit chain verification failed: %v", verifyErr), nil)
		report.Failures = append(report.Failures, detail)
		return AuditDiagnostic{
			Path:        auditLog.Path(),
			IntegrityOK: false,
			Status:      checkFail,
			Detail:      detail,
		}
	}

	return AuditDiagnostic{
		Path:        auditLog.Path(),
		IntegrityOK: true,
		Status:      checkPass,
		Detail:      "hash chain verified",
	}
}

func printHumanReport(cmd *cobra.Command, r DoctorReport) {
	cmd.Printf("Broker Doctor: %s\n", strings.ToUpper(r.Status))
	cmd.Printf("  Project Root:       %s\n", r.ProjectRoot)
	cmd.Printf("  Socket Path:        %s\n", r.Socket.Path)
	cmd.Printf("  Socket Status:      [%s] reachability=%s exists=%v is_socket=%v mode=%s uid=%d\n",
		strings.ToUpper(r.Socket.Status),
		r.Socket.Reachability,
		r.Socket.Exists,
		r.Socket.IsSocket,
		nonEmptyOr(r.Socket.Mode, "n/a"),
		r.Socket.OwnerUID,
	)
	cmd.Printf("  Socket Detail:      %s\n", r.Socket.Detail)
	cmd.Printf("  Capability Grants:  [%s] %s\n", strings.ToUpper(r.CapabilityGrants.Status), r.CapabilityGrants.Detail)
	cmd.Printf("  Audit Chain:        [%s] %s (%s)\n", strings.ToUpper(r.AuditChain.Status), r.AuditChain.Detail, r.AuditChain.Path)
	for _, w := range r.Warnings {
		cmd.Printf("  WARNING: %s\n", w)
	}
	for _, f := range r.Failures {
		cmd.Printf("  FAILURE: %s\n", f)
	}
}

func printJSON(cmd *cobra.Command, v any) error {
	out, err := json.MarshalIndent(v, emptyValue, "  ")
	if err != nil {
		return errfmt.Newf("marshal json").Wrap(err)
	}
	cmd.Println(string(out))
	return nil
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) != emptyValue {
		return val
	}
	return fallback
}
