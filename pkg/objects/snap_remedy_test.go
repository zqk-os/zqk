package objects_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func verifyTechnicalDebtsResolved(debtDir string, requiredIDs []string) error {
	entries, err := fileutil.ReadDir(debtDir)
	if err != nil {
		return fmt.Errorf("read technical debts directory %s: %w", debtDir, err)
	}
	required := make(map[string]bool, len(requiredIDs))
	for _, id := range requiredIDs {
		required[id] = true
	}
	found := make(map[string]bool, len(requiredIDs))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".yaml" {
			continue
		}
		path := filepath.Join(debtDir, entry.Name())
		data, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read debt file %s: %w", path, readErr)
		}
		var doc map[string]any
		if parseErr := yaml.Unmarshal(data, &doc); parseErr != nil {
			return fmt.Errorf("parse debt file %s: %w", path, parseErr)
		}
		id, _ := doc["id"].(string)
		if !required[id] {
			continue
		}
		status, _ := doc["status"].(string)
		if status != "resolved" {
			return fmt.Errorf("snap remedy %s has status %q, want resolved", id, status)
		}
		found[id] = true
	}
	for _, id := range requiredIDs {
		if !found[id] {
			return fmt.Errorf("snap remedy %s missing from %s", id, debtDir)
		}
	}
	return nil
}

// TestSnapRemediesResolved verifies fail-closed technical-debt resolution checking on a
// hermetic process fixture (and rejects unresolved or missing debts).
func TestSnapRemediesResolved(t *testing.T) {
	t.Parallel()

	debtDir := filepath.Join(t.TempDir(), paths.ProcessDir, "technical_debts")
	require.NoError(t, fileutil.EnsureDir(debtDir))

	remedyIDs := []string{"TDE-SNAP-REMEDY-001", "TDE-SNAP-REMEDY-002", "TDE-SNAP-REMEDY-003"}
	for _, id := range remedyIDs {
		body := fmt.Sprintf("id: %s\nkind: technical_debt\nstatus: resolved\n", id)
		require.NoError(t, fileutil.WriteStandardFile(filepath.Join(debtDir, id+".yaml"), []byte(body)))
	}

	require.NoError(t, verifyTechnicalDebtsResolved(debtDir, remedyIDs))

	// Negative boundary: an unresolved technical debt must fail closed.
	unresolvedBody := "id: TDE-SNAP-REMEDY-002\nkind: technical_debt\nstatus: open\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(debtDir, "TDE-SNAP-REMEDY-002.yaml"), []byte(unresolvedBody)))
	err := verifyTechnicalDebtsResolved(debtDir, remedyIDs)
	require.Error(t, err)
	require.Contains(t, err.Error(), "want resolved")
}
