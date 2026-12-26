package object

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/process"
)

// wave2StorageContext is a package-local alias for pkgctx.StorageContext (and storage.StorageContext)
// preserving 100% caller compatibility while decoupling helper signatures from concrete cross-package names.
type wave2StorageContext = pkgctx.StorageContext

func wave2LogBestEffortErr(err error) {
	if err != nil {
		logging.LogSwallowedError(err)
	}
}

func wave2RegisterFlagCompletion(
	cmd *cobra.Command,
	flagName string,
	fn func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective),
) {
	if err := cmd.RegisterFlagCompletionFunc(flagName, fn); err != nil {
		logging.LogSwallowedError(err)
	}
}

func wave2MarkFlagRequired(cmd *cobra.Command, flagName string) {
	if err := cmd.MarkFlagRequired(flagName); err != nil {
		logging.LogSwallowedError(err)
	}
}

func wave2OptionalBoolFlag(cmd *cobra.Command, name string) bool {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return false
	}
	v, err := cmd.Flags().GetBool(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return false
	}
	return v
}

func wave2OptionalStringFlag(cmd *cobra.Command, name string) string {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return ""
	}
	v, err := cmd.Flags().GetString(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return ""
	}
	return v
}

func wave2OptionalStringArrayFlag(cmd *cobra.Command, name string) []string {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return nil
	}
	v, err := cmd.Flags().GetStringArray(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	return v
}

func wave2Fprintf(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		logging.LogSwallowedError(err)
	}
}

func wave2WriteString(w io.StringWriter, s string) {
	if _, err := w.WriteString(s); err != nil {
		logging.LogSwallowedError(err)
	}
}

func wave2StartActivityHeartbeat(label, desc string) func() {
	stopCh := make(chan struct{})
	goroutinelabels.NewGoroutine(label, desc).
		StartSimple(func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopCh:
					return
				case <-ticker.C:
					process.TouchMeaningfulActivity()
				}
			}
		})
	return func() {
		close(stopCh)
	}
}
