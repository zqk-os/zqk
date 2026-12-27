package ui

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/cmd/zqk/state"
	"github.com/zqk-os/zqk/cmd/zqk/swarm"
	testcmd "github.com/zqk-os/zqk/cmd/zqk/test"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/studio"
	"github.com/zqk-os/zqk/pkg/tui"
)

// NewUICmd creates the 'zqk ui' command for interactive terminal mission control.
func NewUICmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewUiCommandBuilder()
	cmd.Aliases = []string{"dashboard", "console"}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
			projectRoot := proc.ProjectRoot()
			if projectRoot == "" {
				projectRoot = cli.ResolveProjectRoot(".")
			}

			web, err := cmd.Flags().GetBool("web")
			if err != nil {
				return err
			}
			if web {
				port, err := cmd.Flags().GetInt("port")
				if err != nil {
					return err
				}
				if port <= 0 {
					port = 8080
				}
				if port > 65535 {
					return fmt.Errorf("invalid --port %d: must be <= 65535", port)
				}
				server := studio.NewServer(projectRoot)
				defer func() {
					cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cleanupCancel()
					logging.LogSwallowedError(server.Shutdown(cleanupCtx))
				}()

				if cmd.Flags().Changed("port") {
					if err := server.Start(fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
						return fmt.Errorf("port %d is already in use. Specify a different port with: %s ui -w --port <port> (or -p <port>): %w", port, brand.ExecutableName(), err)
					}
				} else {
					selectedPort, err := server.StartWithPortFallback("127.0.0.1", port, port+15)
					if err != nil {
						return fmt.Errorf("ports %d-%d are already in use. Specify an open port with: %s ui -w --port <port> (or -p <port>): %w", port, port+15, brand.ExecutableName(), err)
					}
					if selectedPort != port {
						if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf(strutil.GlyphInfo+"  Port %d was in use; automatically selected port %d (use --port / -p to override)\n", port, selectedPort))); err != nil {
							return err
						}
					}
				}

				if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf("⚡ ZQK Knowledge Kernel Visual Studio running at http://%s (Press Ctrl+C to stop)\n", server.Addr()))); err != nil {
					return err
				}
				sigCtx, sigCancel := signal.NotifyContext(proc.OperationContext(), os.Interrupt, syscall.SIGTERM)
				defer sigCancel()
				<-sigCtx.Done()
				shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer shutdownCancel()
				return server.Shutdown(shutdownCtx)
			}

			tab, err := cmd.Flags().GetString("tab")
			if err != nil {
				return err
			}
			sec := pkgctx.NewSystemSecurityContext()
			sp := proc.Storage()

			ports := tui.DataPorts{
				State: state.NewTUIPort(),
				Swarm: swarm.NewTUIPort(),
				QA:    testcmd.NewTUIPort(),
			}

			format := cli.GetFormat(cmd)
			if format == cli.FormatTable && proc != nil && proc.Format() != "" && proc.Format() != cli.FormatTable {
				format = proc.Format()
			}
			if format == cli.FormatJSON || format == cli.FormatJSONL || format == cli.FormatYAML {
				m := tui.NewUIModelWithPorts(projectRoot, tab, ports)
				m.RefreshMutations()
				m.RefreshAuditEvents()
				m.RefreshObjects()
				m.RefreshQA(proc.OperationContext(), sp, sec)
				m.RefreshHealth()
				if sp != nil && sec != nil {
					m.RefreshSwarm(proc.OperationContext(), sp, sec)
					m.RefreshPM(proc.OperationContext(), sp, sec)
					m.RefreshMetrics(proc.OperationContext(), sp, sec)
					m.RefreshScheduler(proc.OperationContext(), sp, sec)
				}
				return cli.FormatOutput(cmd, m)
			}

			return tui.RunTUIWithPorts(proc.OperationContext(), projectRoot, tab, sp, sec, ports)
		})(cmd, args)
	}

	return cmd
}
