package system

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// objectDraftPlaneWarnTotal is an informational backlog signal (does not block "check green").
const objectDraftPlaneWarnTotal = 50

// writeObjectDraftPlaneSummary reports objects that have not yet met the obligations to cross
// the CAS membrane, so they sit outside the Layer 0-3 rollup entirely (those layers describe
// in-membrane objects). Draft plane is a storage placement, not a lifecycle status value: the
// objects here hold kind-specific preliminary statuses such as draft, exploring, or identified.
// These IDs are omitted from normal object list/count; get-by-id still dual-reads.
func writeObjectDraftPlaneSummary(buf *strings.Builder, projectRoot string) {
	inv := storage.InventoryObjectDraftPlane(projectRoot)
	draftRoot := paths.ProjectDataDir + "/" + paths.ObjectDraftsDir
	headers := []string{"Kind", "Objects", "Sample Object IDs"}
	rows := make([][]string, 0, len(inv.ByKind))

	kinds := make([]string, 0, len(inv.ByKind))
	for kind := range inv.ByKind {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		// One id per line so the 45-char sample column cannot wrap mid-suffix
		// (copy/paste of a wrapped cell dropped the 'a' from 27599a81 / 3cf3884a).
		samples := strings.Join(inv.SampleIDsByKind[kind], "\n")
		remaining := inv.ByKind[kind] - len(inv.SampleIDsByKind[kind])
		if remaining > 0 {
			samples += fmt.Sprintf(" (+%d more)", remaining)
		}
		rows = append(rows, []string{formatColumnHeader(kind), fmt.Sprintf("%d", inv.ByKind[kind]), samples})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{"None awaiting crossing.", "0", "-"})
	}

	bold := color.New(color.Bold).SprintFunc()
	cyan := color.New(color.FgCyan).SprintFunc()
	fmt.Fprintf(buf, "\n%s\n\n",
		bold(cyan("=== System Check: Pre-Membrane (Object Draft Plane) ===")))
	buf.WriteString(renderTableWithTitle(
		"Draft Plane: Preliminary Objects That Have Not Crossed the CAS Membrane",
		headers,
		rows,
	))
	buf.WriteString("\n")
	fmt.Fprintf(buf, "Stored under %s/ — outside CAS, so Layers 0-3 below do not cover these objects.\n", draftRoot)
	buf.WriteString("Get-by-ID works; normal list/count omit them. Promote once the crossing obligations are met (materializes into CAS), or delete when abandoned.\n")
	if inv.Total >= objectDraftPlaneWarnTotal {
		fmt.Fprintf(buf, strutil.GlyphWarning+"  %d object(s) awaiting crossing: backlog is growing.\n", inv.Total)
	}
	if len(inv.DualPlaneIDs) > 0 {
		fmt.Fprintf(buf, strutil.GlyphFailureEmoji+" Dual-plane split-brain: %d id(s) exist on BOTH draft plane and CAS (Get reads draft; check validates CAS).\n", len(inv.DualPlaneIDs))
		fmt.Fprintf(buf, "   Fix: promote (materialize) or delete the draft shadow — never rm drafts blindly if CAS lacks the id.\n")
		maxShow := 8
		if len(inv.DualPlaneIDs) < maxShow {
			maxShow = len(inv.DualPlaneIDs)
		}
		for _, id := range inv.DualPlaneIDs[:maxShow] {
			fmt.Fprintf(buf, "      - %s\n", id)
		}
		if len(inv.DualPlaneIDs) > maxShow {
			fmt.Fprintf(buf, "      (+%d more)\n", len(inv.DualPlaneIDs)-maxShow)
		}
	}
	buf.WriteString("\n")
}

// appendDraftPlaneDanglingRefCheckResults scans pre-membrane draft objects under
// .zqk/object_drafts/ for references to non-existent objects so `zqk system check`
// reports dangling links written by any path (#2809).
func appendDraftPlaneDanglingRefCheckResults(cmd *cobra.Command, projectRoot string, results []CheckResult) []CheckResult {
	if projectRoot == "" || checkFastModeEnabled(cmd) {
		return results
	}
	draftsRoot := filepath.Join(projectRoot, paths.ProjectDataDir, paths.ObjectDraftsDir)
	kindDirs, err := fileutil.ReadDir(draftsRoot)
	if err != nil || len(kindDirs) == 0 {
		return results
	}

	stdctx := pkgctx.NewSystemContext()
	storageFactory, err := openWave9StorageFactory(stdctx, projectRoot)
	if err != nil || storageFactory == nil {
		return results
	}
	defer func() {
		wave9ShutdownBestEffort(stdctx, storageFactory, nil, "check_object_draft_plane")
	}()
	storageProvider := storageFactory.GetStorage()
	if storageProvider == nil {
		return results
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	yamlParser := parser.NewYAMLParser()

	for _, kindEntry := range kindDirs {
		if !kindEntry.IsDir() {
			continue
		}
		results = appendDraftPlaneKindDanglingRefs(
			stdctx, secCtx, storageProvider, yamlParser,
			projectRoot, draftsRoot, kindEntry.Name(), results,
		)
	}
	return results
}

func appendDraftPlaneKindDanglingRefs(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageProvider storage.ObjectStorageProvider,
	yamlParser *parser.YAMLParser,
	projectRoot, draftsRoot, kind string,
	results []CheckResult,
) []CheckResult {
	kindDir := filepath.Join(draftsRoot, kind)
	files, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return results
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".yaml") {
			continue
		}
		fullPath := filepath.Join(kindDir, f.Name())
		parsed, parseErr := yamlParser.ParseFile(fullPath)
		if parseErr != nil || parsed == nil || len(parsed.Properties) == 0 {
			continue
		}
		objID := objects.GetString(parsed.Properties, objects.FieldKeyID)
		if objID == "" {
			objID = strings.TrimSuffix(f.Name(), ".yaml")
		}
		objKind := objects.GetString(parsed.Properties, objects.FieldKeyKind)
		if objKind == "" {
			objKind = kind
		}

		issues := collectDraftObjectGhostRefIssues(ctx, secCtx, storageProvider, yamlParser, objKind, parsed.Properties)
		if len(issues) == 0 {
			continue
		}
		relPath, relErr := filepath.Rel(projectRoot, fullPath)
		if relErr != nil {
			relPath = fullPath
		}
		results = append(results, CheckResult{
			ObjectID:   objID,
			ObjectKind: objKind,
			FilePath:   relPath,
			Issues:     issues,
		})
	}
	return results
}

func collectDraftObjectGhostRefIssues(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageProvider storage.ObjectStorageProvider,
	yamlParser *parser.YAMLParser,
	objKind string,
	properties map[string]any,
) []Issue {
	refFields := yamlParser.ExtractReferenceFields(properties)
	var issues []Issue
	for fieldName, refVal := range refFields {
		if shouldSkipReferenceField(objKind, fieldName) {
			continue
		}
		for _, refID := range extractReferenceIDs(refVal) {
			if isReferencePlaceholder(refID) {
				continue
			}
			refKind, actualRefID := parseReferenceID(refID)
			if refKind == "" {
				issues = append(issues, Issue{
					Tier:        1,
					Category:    "GhostRef",
					Message:     fmt.Sprintf("GhostRef: Referenced object %s in field %s does not exist (could not infer kind from ID)", refID, fieldName),
					AutoFixable: false,
				})
				continue
			}
			if refKind == objects.KindAccount && wellKnownAccountRefs[actualRefID] {
				continue
			}
			exists, existsErr := storageProvider.Exists(ctx, secCtx, actualRefID)
			if existsErr != nil || !exists {
				issues = append(issues, Issue{
					Tier:        1,
					Category:    "GhostRef",
					Message:     fmt.Sprintf("GhostRef: Referenced object %s (kind: %s) in field %s does not exist", refID, refKind, fieldName),
					AutoFixable: false,
				})
			}
		}
	}
	return issues
}
