package reporter

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReporter_NilBlankAndMarkdownSanitization(t *testing.T) {
	var nilRep *Reporter
	nilRep.Start()
	nilRep.Finish()
	nilRep.RecordObjectScanned()
	nilRep.RecordObjectMigrated()
	nilRep.RecordDocumentCreated()
	nilRep.RecordEntityCreated()
	nilRep.RecordEdgeCreated()
	nilRep.RecordError("parse", "id", "goal", "msg", "p")
	nilRep.RecordWarning("w")
	nilRep.RecordUnresolvedReference("r")
	nilRep.RecordOrphanedEntity("e")
	nilRep.RecordDuplicateID("d")
	nilRep.RecordInvalidEdgeType("t")
	nilRep.RecordMissingRequiredField("id", "goal", "title", "p")
	if nilRep.GetReport() != nil {
		t.Fatal("expected nil report from nil Reporter")
	}
	if err := nilRep.GenerateJSON(filepath.Join(t.TempDir(), "r.json")); err == nil {
		t.Fatal("expected error from nil Reporter.GenerateJSON")
	}
	if err := nilRep.GenerateMarkdown(filepath.Join(t.TempDir(), "r.md")); err == nil {
		t.Fatal("expected error from nil Reporter.GenerateMarkdown")
	}

	rep := NewReporter()
	if err := rep.GenerateJSON("   "); err == nil {
		t.Fatal("expected error for blank JSON outputPath")
	}
	if err := rep.GenerateMarkdown("   "); err == nil {
		t.Fatal("expected error for blank Markdown outputPath")
	}

	rep.RecordError("parse", "ID|1", "goal", "line1\nline2|pipe", "a|b.yaml")
	mdPath := filepath.Join(t.TempDir(), "report.md")
	if err := rep.GenerateMarkdown(mdPath); err != nil {
		t.Fatalf("GenerateMarkdown failed: %v", err)
	}
	content, err := fileutil.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	text := string(content)
	if !strings.Contains(text, `ID\|1`) || !strings.Contains(text, `line1 line2\|pipe`) {
		t.Fatalf("expected sanitized markdown table cells, got:\n%s", text)
	}
}
