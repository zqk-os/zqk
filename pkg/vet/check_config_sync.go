package vet

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/configsync"
)

// CheckConfigSync runs the registered configsync validators against projectRoot
// and converts their findings into vet.Findings.
func CheckConfigSync(projectRoot string, cfg *GatesConfig, rootCmd any) ([]Finding, error) {
	if cfg != nil && !cfg.ConfigSync.Enabled {
		return nil, nil
	}

	var cobraRoot *cobra.Command
	if cmd, ok := rootCmd.(*cobra.Command); ok {
		cobraRoot = cmd
	}

	reg := configsync.NewDefaultRegistry(configsync.Options{
		RootCommand: cobraRoot,
	})
	syncFindings, err := reg.RunAll(context.Background(), projectRoot)
	if err != nil {
		return nil, err
	}

	findings := make([]Finding, 0, len(syncFindings))
	for _, sf := range syncFindings {
		sev := SeverityError
		if sf.Severity == configsync.SeverityWarn {
			sev = SeverityWarn
		}
		findings = append(findings, Finding{
			CheckID:  "config_sync/" + sf.Validator + "/" + string(sf.Kind),
			Suite:    "config_sync",
			File:     sf.File,
			Line:     sf.Line,
			Message:  sf.Message,
			Severity: sev,
		})
	}
	return findings, nil
}
