package system

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

const journalChainBrokenObjID = "JOURNAL-CHAIN-BROKEN"

// journalChainStreamKinds matches `zqk state journal --verify`.
var journalChainStreamKinds = []string{
	"change_journal_entry",
	"audit_event",
	"agent_instruction",
	"process_lifecycle",
}

// checkJournalChainIntegrity reports a finding when stored journal hash chains fail verification.
// Verify is read-only; this check never rewrites stream files.
func checkJournalChainIntegrity(projectRoot string) []CheckResult {
	if projectRoot == emptyValue {
		return nil
	}
	res, err := storage.VerifyStreamChains(projectRoot, journalChainStreamKinds...)
	if err != nil {
		return []CheckResult{journalChainCheckResult(projectRoot, fmt.Sprintf("journal chain verification failed: %v", err))}
	}
	if res == nil || res.Valid {
		return nil
	}
	msg := fmt.Sprintf("journal chain verification failed (%d violation(s) across %d file(s)). Inspect with: %s (or acknowledge pre-upgrade breaks with: %s)",
		len(res.Violations), res.FilesChecked, paths.CLIUsage("state", "journal", "--verify"), paths.CLIUsage("state", "journal", "--acknowledge-break", "--reason", "<reason>"))
	return []CheckResult{journalChainCheckResult(projectRoot, msg)}
}

func journalChainCheckResult(projectRoot, message string) CheckResult {
	return CheckResult{
		ObjectID:   journalChainBrokenObjID,
		ObjectKind: "system",
		FilePath:   projectRoot,
		Issues: []Issue{
			{
				Tier:        1,
				Category:    categoryIntegrity,
				Message:     message,
				AutoFixable: false,
				FixCommand:  paths.CLIUsage("state", "journal", "--verify"),
			},
		},
	}
}

// appendJournalChainIntegrityResults appends journal hash-chain findings for workspace checks.
func appendJournalChainIntegrityResults(cmd *cobra.Command, projectRoot string, results []CheckResult) []CheckResult {
	if projectRoot == emptyValue {
		return results
	}
	if cmd != nil {
		args := cmd.Flags().Args()
		isWorkspaceCheck := len(args) == 0 || (len(args) == 1 && args[0] == "all")
		if !isWorkspaceCheck {
			return results
		}
	}
	if chainResults := checkJournalChainIntegrity(projectRoot); len(chainResults) > 0 {
		results = append(results, chainResults...)
	}
	return results
}
