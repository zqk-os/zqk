package acronyms

import (
	"context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// TestStaticFloor_VOCSchemasPopulatedWithoutCLICommandPrefix proves CRIT-1797562040789372000-2c40b937:
// all four VOC schemas receive terms, and CLI glossary titles never carry a redundant "CLI Command:" prefix.
func TestStaticFloor_VOCSchemasPopulatedWithoutCLICommandPrefix(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	sp := newMockStorageProvider()

	// Seed non-acronym schemes so SyncToKernel + strip path can assert all four parents are populated.
	for _, schemeID := range []string{"VOC-KERNEL-ARCHITECTURE", "VOC-KERNEL-CLI", "VOC-KERNEL-PROCESS"} {
		if err := sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:     schemeID,
			objects.FieldKeyKind:   objects.KindVocabularyScheme,
			objects.FieldKeyTitle:  schemeID,
			objects.FieldKeyStatus: "active",
		}); err != nil {
			t.Fatalf("seed scheme %s: %v", schemeID, err)
		}
	}
	seedTerms := []map[string]any{
		{
			objects.FieldKeyID:        "GLS-ARCH-widget",
			objects.FieldKeyKind:      objects.KindGlossaryTerm,
			objects.FieldKeyTitle:     "Object kind: widget",
			objects.FieldKeySchemeRef: "VOC-KERNEL-ARCHITECTURE",
			objects.FieldKeyCategory:  "architecture",
			objects.FieldKeyStatus:    "active",
		},
		{
			objects.FieldKeyID:        "GLS-CLI-agent",
			objects.FieldKeyKind:      objects.KindGlossaryTerm,
			objects.FieldKeyTitle:     "CLI Command: agent",
			objects.FieldKeySchemeRef: "VOC-KERNEL-CLI",
			objects.FieldKeyCategory:  "cli",
			objects.FieldKeyStatus:    "active",
		},
		{
			objects.FieldKeyID:        "GLS-PROC-lifecycle",
			objects.FieldKeyKind:      objects.KindGlossaryTerm,
			objects.FieldKeyTitle:     "Lifecycle: backlog_item",
			objects.FieldKeySchemeRef: "VOC-KERNEL-PROCESS",
			objects.FieldKeyCategory:  "process",
			objects.FieldKeyStatus:    "active",
		},
	}
	for _, term := range seedTerms {
		if err := sp.Create(ctx, secCtx, term); err != nil {
			t.Fatalf("seed term %v: %v", term[objects.FieldKeyID], err)
		}
	}

	synced, err := SyncToKernel(ctx, secCtx, sp)
	if err != nil {
		t.Fatalf("SyncToKernel: %v", err)
	}
	if synced < len(CanonicalSeedTerms()) {
		t.Fatalf("SyncToKernel synced %d, want >= %d", synced, len(CanonicalSeedTerms()))
	}

	rewritten, err := StripCLICommandTitlePrefixesInStore(ctx, secCtx, sp)
	if err != nil {
		t.Fatalf("StripCLICommandTitlePrefixesInStore: %v", err)
	}
	if rewritten != 1 {
		t.Fatalf("rewritten = %d, want 1", rewritten)
	}

	counts := map[string]int{}
	res, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindGlossaryTerm})
	if err != nil {
		t.Fatalf("list glossary_term: %v", err)
	}
	for _, obj := range res.Objects {
		scheme, _ := obj[objects.FieldKeySchemeRef].(string)
		title, _ := obj[objects.FieldKeyTitle].(string)
		counts[scheme]++
		if scheme == "VOC-KERNEL-CLI" || obj[objects.FieldKeyCategory] == "cli" {
			if strings.HasPrefix(title, CLICommandTitlePrefix) {
				t.Fatalf("CLI term %q still has redundant prefix", title)
			}
		}
	}
	for _, schemeID := range CanonicalVocabularySchemeIDs {
		if counts[schemeID] == 0 {
			t.Fatalf("scheme %s has zero terms after populate+strip", schemeID)
		}
	}

	cliObj, err := sp.Read(ctx, secCtx, "GLS-CLI-agent")
	if err != nil {
		t.Fatalf("read rewritten CLI term: %v", err)
	}
	if got, _ := cliObj[objects.FieldKeyTitle].(string); got != "agent" {
		t.Fatalf("rewritten CLI title = %q, want %q", got, "agent")
	}
}

func TestCLIGlossaryTitle_OmitsRedundantPrefix(t *testing.T) {
	if got := CLIGlossaryTitle("agent claim"); got != "agent claim" {
		t.Fatalf("CLIGlossaryTitle = %q, want command name only", got)
	}
	if got := CLIGlossaryTitle("CLI Command: agent"); got != "agent" {
		t.Fatalf("CLIGlossaryTitle should strip legacy prefix, got %q", got)
	}
	if got := StripCLICommandTitlePrefix("CLI Command: workflow vds"); got != "workflow vds" {
		t.Fatalf("StripCLICommandTitlePrefix = %q", got)
	}
	if got := StripCLICommandTitlePrefix("Object kind: widget"); got != "Object kind: widget" {
		t.Fatalf("non-CLI title mutated: %q", got)
	}
}
