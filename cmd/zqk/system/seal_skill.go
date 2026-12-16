package system

import (
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewSealSkillCmd wires seal-skill from the command-spec builder.
func NewSealSkillCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSealSkillCommandBuilder()
	cmd.RunE = runSealSkill
	return cmd
}

func runSealSkill(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		if len(args) != 1 {
			return errfmt.Errorf("skill name required")
		}
		verifyOnly, err := cmd.Flags().GetBool("verify")
		if err != nil {
			return err
		}
		version, err := cmd.Flags().GetString("version")
		if err != nil {
			return err
		}
		issuer, err := cmd.Flags().GetString("issuer")
		if err != nil {
			return err
		}

		projectRoot := proc.ProjectRoot()
		if projectRoot == "" {
			return errfmt.Errorf("project root not found")
		}

		skillName := args[0]
		skillsBase := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SkillsSubdir)
		skillDir, err := safepath.JoinUnderRoot(skillsBase, skillName)
		if err != nil {
			return errfmt.Newf("invalid skill path for %s", skillName).Wrap(err)
		}
		skillPath, err := safepath.JoinUnderRoot(skillDir, "SKILL.md")
		if err != nil {
			return errfmt.Newf("invalid skill path for %s", skillName).Wrap(err)
		}

		if _, err := fileutil.ReadFile(skillPath); err != nil {
			return errfmt.Newf("read skill file %s", skillPath).Wrap(err)
		}

		logger := logging.GetLoggerFromProfile("system")
		if verifyOnly {
			res := skill.VerifySkillDir(skillDir)
			payload := map[string]any{
				"skill":                 skillName,
				objects.FieldKeyPath:    skillPath,
				"valid":                 res.Valid,
				objects.FieldKeyVersion: res.Version,
				"issuer":                res.Issuer,
				objects.FieldKeyStatus:  "ok",
			}
			if !res.Date.IsZero() {
				payload[objects.FieldKeyDate] = res.Date.Format(time.RFC3339)
			}
			if !res.Valid {
				payload[objects.FieldKeyStatus] = "failed"
				payload["error"] = res.Error
				if fmtErr := cli.FormatOutput(cmd, payload); fmtErr != nil {
					logger.Warn("Failed to format seal verification error payload", logging.String("error", fmtErr.Error()))
				}
				return errfmt.Errorf("seal verification failed: %s", res.Error)
			}
			logger.Info("Skill seal verified", logging.String("skill", skillName), logging.String("path", skillPath))
			return cli.FormatOutput(cmd, payload)
		}

		if version == "" {
			version = "1.0.0"
		}
		if issuer == "" {
			issuer = "system:cli"
		}
		skillContent, _, _, err := skill.SealSkillDir(skillDir, version, issuer, time.Now())
		if err != nil {
			return errfmt.Newf("seal skill pack %s", skillName).Wrap(err)
		}

		if err := fileutil.WriteSecureFile(skillPath, []byte(skillContent)); err != nil {
			return errfmt.Newf("save sealed skill").Wrap(err)
		}

		logger.Info("Successfully sealed skill", logging.String("skill", skillName), logging.String("path", skillPath))
		return cli.FormatOutput(cmd, map[string]any{
			"skill":                 skillName,
			objects.FieldKeyPath:    skillPath,
			objects.FieldKeyVersion: version,
			"issuer":                issuer,
			objects.FieldKeyStatus:  "sealed",
		})
	})(cmd, args)
}
