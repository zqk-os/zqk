// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// VerifyEntry captures the seal verification result for a single skill pack.
type VerifyEntry struct {
	Skill    string `json:"skill" yaml:"skill"`
	Path     string `json:"path" yaml:"path"`
	Valid    bool   `json:"valid" yaml:"valid"`
	Status   string `json:"status" yaml:"status"`
	Version  string `json:"version,omitempty" yaml:"version,omitempty"`
	Issuer   string `json:"issuer,omitempty" yaml:"issuer,omitempty"`
	Date     string `json:"date,omitempty" yaml:"date,omitempty"`
	SealHash string `json:"seal_hash,omitempty" yaml:"seal_hash,omitempty"`
	Error    string `json:"error,omitempty" yaml:"error,omitempty"`
}

// VerifyReport is the structured report emitted by `skill verify`.
type VerifyReport struct {
	OK      bool          `json:"ok" yaml:"ok"`
	Checked int           `json:"checked" yaml:"checked"`
	Failed  int           `json:"failed" yaml:"failed"`
	Skills  []VerifyEntry `json:"skills" yaml:"skills"`
}

// SealEntry captures the seal regeneration result for a single skill pack.
type SealEntry struct {
	Skill    string `json:"skill" yaml:"skill"`
	Path     string `json:"path" yaml:"path"`
	Status   string `json:"status" yaml:"status"`
	Version  string `json:"version" yaml:"version"`
	Issuer   string `json:"issuer" yaml:"issuer"`
	Date     string `json:"date" yaml:"date"`
	SealHash string `json:"seal_hash" yaml:"seal_hash"`
}

// SealReport is the structured report emitted by `skill seal`.
type SealReport struct {
	OK     bool        `json:"ok" yaml:"ok"`
	Sealed int         `json:"sealed" yaml:"sealed"`
	Skills []SealEntry `json:"skills" yaml:"skills"`
}

// NewSkillCmd creates the top-level `skill` command group for verifying, sealing, and evaluating kernel skills.
func NewSkillCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSkillCommandBuilder(), &cobra.Command{})
	cmd.PersistentFlags().String("project-root", "", "Project root containing .zqk/skills/ (defaults to current workspace)")
	cmd.AddCommand(newVerifyCmd())
	cmd.AddCommand(newSealCmd())
	cmd.AddCommand(newEvalCmd())
	return cmd
}

func readCommonSkillFlags(cmd *cobra.Command) (bool, string, error) {
	allFlag, err := cmd.Flags().GetBool("all")
	if err != nil {
		return false, "", err
	}
	formatFlag, err := cmd.Flags().GetString("format")
	if err != nil {
		return false, "", err
	}
	return allFlag, formatFlag, nil
}

func newVerifyCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSkillVerifyCommandBuilder(), &cobra.Command{
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			allFlag, formatFlag, err := readCommonSkillFlags(cmd)
			if err != nil {
				return err
			}

			skillsBase := filepath.Join(resolveProjectRoot(cmd), paths.ProjectDataDir, paths.SkillsSubdir)
			targets, err := resolveSkillTargets(skillsBase, args, allFlag, true)
			if err != nil {
				return err
			}

			report := VerifyReport{
				OK:     true,
				Skills: make([]VerifyEntry, 0, len(targets)),
			}

			for _, name := range targets {
				entry := verifySingleSkill(skillsBase, name)
				report.Checked++
				if !entry.Valid {
					report.OK = false
					report.Failed++
				}
				report.Skills = append(report.Skills, entry)
			}

			if err := writeVerifyReport(cmd, resolveFormat(cmd, formatFlag), report); err != nil {
				return err
			}

			if !report.OK {
				return errfmt.Errorf("skill seal verification failed for %d of %d skill(s)", report.Failed, report.Checked)
			}
			return nil
		},
	})
	return cmd
}

func newSealCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSkillSealCommandBuilder(), &cobra.Command{
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			allFlag, formatFlag, err := readCommonSkillFlags(cmd)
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

			skillsBase := filepath.Join(resolveProjectRoot(cmd), paths.ProjectDataDir, paths.SkillsSubdir)
			targets, err := resolveSkillTargets(skillsBase, args, allFlag, false)
			if err != nil {
				return err
			}

			now := time.Now().Truncate(time.Second)
			report := SealReport{
				OK:     true,
				Skills: make([]SealEntry, 0, len(targets)),
			}

			for _, name := range targets {
				entry, err := sealSingleSkill(skillsBase, name, version, issuer, now)
				if err != nil {
					return err
				}
				report.Sealed++
				report.Skills = append(report.Skills, entry)
			}

			return writeSealReport(cmd, resolveFormat(cmd, formatFlag), report)
		},
	})
	return cmd
}

func newEvalCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSkillEvalCommandBuilder(), &cobra.Command{
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			allFlag, formatFlag, err := readCommonSkillFlags(cmd)
			if err != nil {
				return err
			}
			embeddedFlag, err := cmd.Flags().GetBool("embedded")
			if err != nil {
				return err
			}
			fixturesDir, err := cmd.Flags().GetString("fixtures")
			if err != nil {
				return err
			}
			strictFlag, err := cmd.Flags().GetBool("strict")
			if err != nil {
				return err
			}

			opts := pkgskill.EvalOptions{
				ProjectRoot: resolveProjectRoot(cmd),
				SkillNames:  args,
				All:         allFlag,
				Embedded:    embeddedFlag,
				FixturesDir: fixturesDir,
				Strict:      strictFlag,
			}

			report, err := pkgskill.RunEval(opts)
			if err != nil {
				return err
			}

			if err := writeEvalReport(cmd, resolveFormat(cmd, formatFlag), report); err != nil {
				return err
			}

			if strictFlag && !report.OK {
				return errfmt.Errorf("skill eval failed for %d of %d skill(s)", report.Summary.Failed, report.Summary.Total)
			}
			return nil
		},
	})
	return cmd
}

func resolveSkillTargets(skillsBase string, args []string, allFlag bool, defaultAll bool) ([]string, error) {
	if allFlag && len(args) > 0 {
		return nil, errfmt.Errorf("cannot specify both a skill name and --all")
	}
	if len(args) == 1 && !allFlag {
		return []string{args[0]}, nil
	}
	if !allFlag && !defaultAll {
		return nil, errfmt.Errorf("specify a skill name or pass --all")
	}
	targets, err := discoverSkillNames(skillsBase)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, errfmt.Errorf("no skill packs found under %s", skillsBase)
	}
	return targets, nil
}

func resolveProjectRoot(cmd *cobra.Command) string {
	if cmd != nil {
		if fl := cmd.Flags().Lookup("project-root"); fl != nil {
			if val := strings.TrimSpace(fl.Value.String()); val != "" {
				return val
			}
		}
	}
	root, err := cliapp.ResolveCommandProjectRoot(cmd)
	if err != nil || strings.TrimSpace(root) == "" {
		root = cliapp.ResolveProjectRoot(".")
	}
	if strings.TrimSpace(root) == "" {
		return "."
	}
	return root
}

func resolveFormat(cmd *cobra.Command, localFormat string) string {
	f := strings.ToLower(strings.TrimSpace(localFormat))
	if f == "" {
		f = strings.ToLower(strings.TrimSpace(string(cliapp.GetFormat(cmd))))
	}
	switch f {
	case "json", "yaml", "yml":
		if f == "yml" {
			return "yaml"
		}
		return f
	default:
		return "table"
	}
}

func discoverSkillNames(skillsBase string) ([]string, error) {
	return pkgskill.DiscoverWorkspaceSkillNames(skillsBase)
}

func verifySingleSkill(skillsBase, name string) VerifyEntry {
	skillDir, err := safepath.JoinUnderRoot(skillsBase, name)
	if err != nil {
		return VerifyEntry{
			Skill:  name,
			Valid:  false,
			Status: "failed",
			Error:  fmt.Sprintf("invalid skill path: %v", err),
		}
	}
	skillPath, err := safepath.JoinUnderRoot(skillDir, "SKILL.md")
	if err != nil {
		return VerifyEntry{
			Skill:  name,
			Valid:  false,
			Status: "failed",
			Error:  fmt.Sprintf("invalid skill path: %v", err),
		}
	}

	contentBytes, err := fileutil.ReadFile(skillPath)
	if err != nil {
		return VerifyEntry{
			Skill:  name,
			Path:   skillPath,
			Valid:  false,
			Status: "failed",
			Error:  fmt.Sprintf("read skill file: %v", err),
		}
	}

	content := string(contentBytes)
	res := pkgskill.VerifySkillDir(skillDir)
	entry := VerifyEntry{
		Skill:    name,
		Path:     skillPath,
		Valid:    res.Valid,
		Status:   "ok",
		Version:  res.Version,
		Issuer:   res.Issuer,
		SealHash: pkgskill.ExtractFrontmatterField(content, "seal_hash"),
	}
	if !res.Date.IsZero() {
		entry.Date = res.Date.Format(time.RFC3339)
	}
	if !res.Valid {
		entry.Status = "failed"
		entry.Error = res.Error
	} else {
		projectRoot := filepath.Dir(filepath.Dir(skillsBase))
		if _, ksErr := pkgskill.CheckKernelSourceStatus(projectRoot, content); ksErr != nil {
			entry.Valid = false
			entry.Status = "failed"
			entry.Error = ksErr.Error()
		}
	}
	return entry
}

func sealSingleSkill(skillsBase, name, version, issuer string, now time.Time) (SealEntry, error) {
	skillDir, err := safepath.JoinUnderRoot(skillsBase, name)
	if err != nil {
		return SealEntry{}, errfmt.Newf("invalid skill path for %s", name).Wrap(err)
	}
	skillPath, err := safepath.JoinUnderRoot(skillDir, "SKILL.md")
	if err != nil {
		return SealEntry{}, errfmt.Newf("invalid skill path for %s", name).Wrap(err)
	}

	contentBytes, err := fileutil.ReadFile(skillPath)
	if err != nil {
		return SealEntry{}, errfmt.Newf("read skill file %s", skillPath).Wrap(err)
	}

	content := string(contentBytes)
	effectiveVersion := strings.TrimSpace(version)
	if effectiveVersion == "" {
		effectiveVersion = pkgskill.ExtractFrontmatterField(content, "seal_version")
	}
	if effectiveVersion == "" {
		effectiveVersion = "1.0.0"
	}
	effectiveIssuer := strings.TrimSpace(issuer)
	if effectiveIssuer == "" {
		effectiveIssuer = "system:cli"
	}

	sealedContent, hash, _, err := pkgskill.SealSkillDir(skillDir, effectiveVersion, effectiveIssuer, now)
	if err != nil {
		return SealEntry{}, errfmt.Newf("seal skill pack %s", name).Wrap(err)
	}

	if err := fileutil.WriteSecureFile(skillPath, []byte(sealedContent)); err != nil {
		return SealEntry{}, errfmt.Newf("write sealed skill %s", skillPath).Wrap(err)
	}

	return SealEntry{
		Skill:    name,
		Path:     skillPath,
		Status:   "sealed",
		Version:  effectiveVersion,
		Issuer:   effectiveIssuer,
		Date:     now.Format(time.RFC3339),
		SealHash: hash,
	}, nil
}

func writeVerifyReport(cmd *cobra.Command, format string, report VerifyReport) error {
	out := cmd.OutOrStdout()
	switch format {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	case "yaml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	default:
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "SKILL\tSTATUS\tVERSION\tISSUER\tDETAIL"); err != nil {
			return err
		}
		for _, s := range report.Skills {
			detail := s.SealHash
			if len(detail) > 12 {
				detail = detail[:12]
			}
			if !s.Valid {
				detail = s.Error
			}
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Skill, s.Status, s.Version, s.Issuer, detail); err != nil {
				return err
			}
		}
		return tw.Flush()
	}
}

func writeSealReport(cmd *cobra.Command, format string, report SealReport) error {
	out := cmd.OutOrStdout()
	switch format {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	case "yaml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	default:
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "SKILL\tSTATUS\tVERSION\tISSUER\tSEAL_HASH"); err != nil {
			return err
		}
		for _, s := range report.Skills {
			shortHash := s.SealHash
			if len(shortHash) > 12 {
				shortHash = shortHash[:12]
			}
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Skill, s.Status, s.Version, s.Issuer, shortHash); err != nil {
				return err
			}
		}
		return tw.Flush()
	}
}

func writeEvalReport(cmd *cobra.Command, format string, report *pkgskill.EvalReport) error {
	out := cmd.OutOrStdout()
	switch format {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	case "yaml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	default:
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "SKILL\tSOURCE\tSEAL\tSCHEMA\tRULES\tSTATUS\tISSUES"); err != nil {
			return err
		}
		for _, s := range report.Skills {
			status := "pass"
			if !s.Passed {
				status = "fail"
			}
			issueSummary := "-"
			if len(s.Issues) > 0 {
				codes := make([]string, 0, len(s.Issues))
				for _, iss := range s.Issues {
					codes = append(codes, iss.Code)
				}
				issueSummary = strings.Join(codes, ",")
			}
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				s.Skill,
				s.Source,
				boolPassLabel(s.SealOK),
				boolPassLabel(s.SchemaOK),
				boolPassLabel(s.RulesOK),
				status,
				issueSummary,
			); err != nil {
				return err
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "\nSummary: %d/%d passed (%d failed: seal=%d schema=%d rules=%d)\n",
			report.Summary.Passed,
			report.Summary.Total,
			report.Summary.Failed,
			report.Summary.SealFailed,
			report.Summary.SchemaFailed,
			report.Summary.RulesFailed,
		)
		return err
	}
}

func boolPassLabel(ok bool) string {
	if ok {
		return "ok"
	}
	return "FAIL"
}
