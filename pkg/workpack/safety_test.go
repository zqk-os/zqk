//go:build !zqk_omit_workpack

package workpack

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAuditSpecFileRejectsMalformedYAML(t *testing.T) {
	badPath := filepath.Join(t.TempDir(), "corrupt.yaml")
	if err := fileutil.WriteFile(badPath, []byte("ontology: [\nunclosed"), 0o600); err != nil {
		t.Fatalf("write corrupt yaml: %v", err)
	}
	if _, err := AuditSpecFile(badPath); err == nil {
		t.Fatal("expected AuditSpecFile to return an error on malformed YAML")
	}
}

func TestRedundancyReportNilReceiverAndDeterministicOrder(t *testing.T) {
	var nilReport *RedundancyReport
	if !nilReport.Clean() {
		t.Fatal("expected nil RedundancyReport to report Clean()==true")
	}
	if got := nilReport.String(); !strings.Contains(got, "clean") {
		t.Fatalf("expected clean summary for nil RedundancyReport, got %q", got)
	}

	spec := map[string]any{
		"ontology": "goal",
		"fields": map[string]any{
			"updated_at": map[string]any{"type": "string"},
			"id":         map[string]any{"type": "string"},
			"created_at": map[string]any{"type": "string"},
			"FooBar":     map[string]any{"type": "string"},
			"foo_bar":    map[string]any{"type": "string"},
			"AlphaBeta":  map[string]any{"type": "string"},
			"alpha_beta": map[string]any{"type": "string"},
		},
	}
	for i := 0; i < 10; i++ {
		r := AuditSpec(spec)
		if strings.Join(r.Redundant, ",") != "created_at,id,updated_at" {
			t.Fatalf("non-deterministic Redundant order: %v", r.Redundant)
		}
		if strings.Join(r.Duplicates, ",") != "alpha_beta,foo_bar" {
			t.Fatalf("non-deterministic Duplicates order: %v", r.Duplicates)
		}
	}
}

func TestWorkpackStateConcurrentAccessNoRace(t *testing.T) {
	var wg sync.WaitGroup
	root := &cobra.Command{Use: "zqk"}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test", "workpack_concurrent_state").StartSimple(func() {
			defer wg.Done()
			Register(root)
			_ = Enabled()
			_ = LinkedRoot()
			_ = VerifyError()
			_, _ = VerifiedSpec("goal")
			_ = VerifiedPaths()
		})
	}
	wg.Wait()
	if !Enabled() || !LinkedRoot() {
		t.Fatal("expected workpack to be enabled and root-linked after concurrent Register calls")
	}
}
