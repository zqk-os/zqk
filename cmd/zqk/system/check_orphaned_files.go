// Package system implements system diagnostic, check, and maintenance commands.
package system

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type orphanCandidateFile struct {
	cleanPath      string
	filename       string
	nameWithoutExt string
	isCASHashName  bool
}

type orphanCASIndexProvider interface {
	GetIndex() *filecas.IDIndex
}

type kindOrphanScanState struct {
	kind           string
	kindDir        string
	autoFix        bool
	sparseIndex    bool
	cas            orphanCASIndexProvider
	indexMappings  map[string]string
	indexedHashes  map[string]struct{}
	trackedPaths   map[string]bool
	diskHashCount  int
	candidateFiles []orphanCandidateFile
}

func commandContextOrBackground(cmd *cobra.Command) context.Context {
	if cmd != nil && cmd.Context() != nil {
		return cmd.Context()
	}
	return context.Background()
}

func detectOrphanedFiles(cmd *cobra.Command, projectRoot string, results []CheckResult, autoFix bool) []CheckResult {
	out, err := detectOrphanedFilesWithContext(commandContextOrBackground(cmd), cmd, projectRoot, results, autoFix)
	if err != nil {
		return results
	}
	return out
}

func detectOrphanedFilesWithContext(ctx context.Context, cmd *cobra.Command, projectRoot string, results []CheckResult, autoFix bool) ([]CheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if projectRoot == "" || !isFullWorkspaceCheck(cmd) {
		return results, nil
	}

	trackedPaths := buildTrackedPathsSet(results)
	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	kindsToCheck := collectOrphanCheckKinds(processDir)
	if len(kindsToCheck) == 0 {
		return results, nil
	}

	if cmd != nil {
		if _, writeErr := fmt.Fprintf(cmd.ErrOrStderr(), "Scanning CAS membrane for orphaned files across %d kinds...\n", len(kindsToCheck)); writeErr != nil {
			return nil, writeErr
		}
	}

	lastScanHeartbeat := time.Now()
	var orphanedResults []CheckResult
	for idx, kind := range kindsToCheck {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if cmd != nil && time.Since(lastScanHeartbeat) >= time.Second {
			lastScanHeartbeat = time.Now()
			if _, writeErr := fmt.Fprintf(cmd.ErrOrStderr(), "Scanning CAS directories... (%d/%d kinds)\n", idx+1, len(kindsToCheck)); writeErr != nil {
				return nil, writeErr
			}
		}

		kindResults, err := scanKindDirForOrphans(ctx, processDir, kind, trackedPaths, autoFix)
		if err != nil {
			return nil, err
		}
		orphanedResults = append(orphanedResults, kindResults...)
	}

	return append(results, orphanedResults...), nil
}

func isFullWorkspaceCheck(cmd *cobra.Command) bool {
	if cmd == nil {
		return true
	}
	args := cmd.Flags().Args()
	return len(args) == 0 || (len(args) == 1 && args[0] == "all")
}

func buildTrackedPathsSet(results []CheckResult) map[string]bool {
	tracked := make(map[string]bool, len(results))
	for _, r := range results {
		if r.FilePath != "" {
			tracked[filepath.Clean(r.FilePath)] = true
		}
	}
	return tracked
}

func collectOrphanCheckKinds(processDir string) []string {
	kinds := objects.GetGlobalKindMapper().GetAllKinds()
	kindsToCheck := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		if shouldSkipKindForOrphanScan(kind) {
			continue
		}
		dirName := objects.GetDirectoryFromKind(kind)
		if dirName == "" {
			continue
		}
		kindDir := filepath.Join(processDir, dirName)
		if _, err := fileutil.Stat(kindDir); err != nil {
			continue
		}
		kindsToCheck = append(kindsToCheck, kind)
	}
	return kindsToCheck
}

func shouldSkipKindForOrphanScan(kind string) bool {
	if kind == objects.KindAuditEvent ||
		kind == objects.KindChangeJournalEntry ||
		kind == objects.KindMcpSession ||
		kind == objects.KindSchedulerJob ||
		kind == "command_spec" {
		return true
	}
	return len(kind) > 7 && kind[len(kind)-7:] == "_metric"
}

func scanKindDirForOrphans(ctx context.Context, processDir, kind string, trackedPaths map[string]bool, autoFix bool) ([]CheckResult, error) {
	dirName := objects.GetDirectoryFromKind(kind)
	kindDir := filepath.Join(processDir, dirName)

	state := &kindOrphanScanState{
		kind:         kind,
		kindDir:      kindDir,
		autoFix:      autoFix,
		trackedPaths: trackedPaths,
	}
	loadKindCASIndex(state)

	if err := collectKindYAMLFilesSinglePass(ctx, state); err != nil {
		return nil, err
	}

	indexCount := len(state.indexMappings)
	state.sparseIndex = casIndexSparseVersusDisk(indexCount, state.diskHashCount)

	var orphanedResults []CheckResult
	if state.sparseIndex && state.diskHashCount > 0 {
		orphanedResults = append(orphanedResults, buildSparseIndexResult(kind, kindDir, indexCount, state.diskHashCount))
	}

	for _, cand := range state.candidateFiles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if res, ok := evaluateOrphanCandidate(ctx, state, cand); ok {
			orphanedResults = append(orphanedResults, res)
		}
	}
	return orphanedResults, nil
}

func loadKindCASIndex(state *kindOrphanScanState) {
	cas := openWave9CAS(state.kindDir, state.kind)
	if cas == nil {
		return
	}
	state.cas = cas
	idx := cas.GetIndex()
	if idx == nil {
		return
	}
	state.indexMappings = idx.Mappings
	state.indexedHashes = make(map[string]struct{}, len(idx.Mappings))
	for _, h := range idx.Mappings {
		if h != "" {
			state.indexedHashes[h] = struct{}{}
		}
	}
}

// collectKindYAMLFilesSinglePass walks kindDir once with WalkDir (zero per-file Lstat),
// counting CAS hash files and collecting untracked YAML candidates while respecting ctx.
func collectKindYAMLFilesSinglePass(ctx context.Context, state *kindOrphanScanState) error {
	return filepath.WalkDir(state.kindDir, func(path string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return nil //nolint:nilerr // unreadable entry does not abort sibling inspection
		}
		name := d.Name()
		if d.IsDir() {
			if name == "schemas" || name == "_internal" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}

		isCASHash := hashFilePattern.MatchString(name)
		if isCASHash {
			state.diskHashCount++
		}

		cleanPath := filepath.Clean(path)
		if state.trackedPaths[cleanPath] {
			return nil
		}
		fileExt := filepath.Ext(name)
		nameWithoutExt := strings.TrimSuffix(name, fileExt)
		if isCASHash {
			if _, isRegistered := state.indexedHashes[nameWithoutExt]; isRegistered {
				return nil
			}
		}

		state.candidateFiles = append(state.candidateFiles, orphanCandidateFile{
			cleanPath:      cleanPath,
			filename:       name,
			nameWithoutExt: nameWithoutExt,
			isCASHashName:  isCASHash,
		})
		return nil
	})
}

func buildSparseIndexResult(kind, kindDir string, indexCount, diskHashCount int) CheckResult {
	return CheckResult{
		ObjectID:   kind,
		ObjectKind: kind,
		FilePath:   kindDir,
		Issues: []Issue{
			{
				Tier:     1,
				Category: "integrity",
				Message: fmt.Sprintf(
					"CAS index sparse for kind %s (index_mappings=%d disk_hash_files=%d): refusing destructive orphan cleanup; --auto-fix will reindex untracked hash files only",
					kind, indexCount, diskHashCount,
				),
				AutoFixable: false,
			},
		},
	}
}

func evaluateOrphanCandidate(ctx context.Context, state *kindOrphanScanState, cand orphanCandidateFile) (CheckResult, bool) {
	if cand.isCASHashName {
		if res, handled, emit := evaluateCASIndexDriftCandidate(ctx, state, cand); handled {
			return res, emit
		}
	}

	if state.autoFix {
		return handleAutoFixOrphanCandidate(ctx, state, cand), true
	}

	if state.sparseIndex && cand.isCASHashName {
		return CheckResult{}, false
	}

	msg := "Orphaned file on disk: file exists in " + paths.ProcessDir + " but is not registered in the database index (recovery: --auto-fix reindexes CAS hash files; does not delete them)"
	return CheckResult{
		ObjectID:   cand.nameWithoutExt,
		ObjectKind: state.kind,
		FilePath:   cand.cleanPath,
		Issues: []Issue{
			{
				Tier:        1,
				Category:    "integrity",
				Message:     msg,
				AutoFixable: false,
			},
		},
	}, true
}

func evaluateCASIndexDriftCandidate(ctx context.Context, state *kindOrphanScanState, cand orphanCandidateFile) (CheckResult, bool, bool) {
	oid, idErr := extractObjectIDFromYAMLHead(cand.cleanPath, idHeadBytes)
	if idErr != nil || oid == "" {
		return CheckResult{}, false, false
	}
	indexedHash, ok := state.indexMappings[oid]
	if !ok || indexedHash == cand.nameWithoutExt {
		return CheckResult{}, false, false
	}

	if state.autoFix {
		recoveredID, recoverErr := reindexOrphanCASHashFile(ctx, state.kind, state.kindDir, cand.cleanPath, cand.nameWithoutExt, state.cas)
		if recoverErr == nil && recoveredID != "" {
			if state.indexedHashes != nil {
				state.indexedHashes[cand.nameWithoutExt] = struct{}{}
			}
			if state.indexMappings != nil {
				state.indexMappings[oid] = cand.nameWithoutExt
			}
			return CheckResult{
				ObjectID:   recoveredID,
				ObjectKind: state.kind,
				FilePath:   cand.cleanPath,
				Issues:     nil,
				AutoFixed: []string{fmt.Sprintf(
					"reindexed CAS index drift: %s id=%s (was hash %s…)",
					cand.filename, recoveredID, truncateHashPrefix(indexedHash, 8),
				)},
			}, true, true
		}
	}

	if state.sparseIndex {
		return CheckResult{}, true, false
	}

	return CheckResult{
		ObjectID:   oid,
		ObjectKind: state.kind,
		FilePath:   cand.cleanPath,
		Issues: []Issue{
			{
				Tier:     4,
				Category: "integrity",
				Message: fmt.Sprintf(
					"CAS index out of sync: disk file %s is current content for %s but index still maps to a different hash (recovery: --auto-fix reindexes)",
					cand.filename, oid,
				),
				AutoFixable: true,
			},
		},
	}, true, true
}

func handleAutoFixOrphanCandidate(ctx context.Context, state *kindOrphanScanState, cand orphanCandidateFile) CheckResult {
	if cand.isCASHashName {
		recoveredID, recoverErr := reindexOrphanCASHashFile(ctx, state.kind, state.kindDir, cand.cleanPath, cand.nameWithoutExt, state.cas)
		if recoverErr == nil && recoveredID != "" {
			return CheckResult{
				ObjectID:   recoveredID,
				ObjectKind: state.kind,
				FilePath:   cand.cleanPath,
				Issues:     nil,
				AutoFixed:  []string{fmt.Sprintf("reindexed orphaned CAS file into index: %s (id=%s)", cand.filename, recoveredID)},
			}
		}
		return CheckResult{
			ObjectID:   cand.nameWithoutExt,
			ObjectKind: state.kind,
			FilePath:   cand.cleanPath,
			Issues: []Issue{
				{
					Tier:        1,
					Category:    "integrity",
					Message:     "Orphaned CAS file on disk could not be reindexed (parse/register failed); not deleted to protect sole objects",
					AutoFixable: false,
				},
			},
		}
	}

	if state.sparseIndex {
		return CheckResult{
			ObjectID:   cand.nameWithoutExt,
			ObjectKind: state.kind,
			FilePath:   cand.cleanPath,
			Issues: []Issue{
				{
					Tier:        2,
					Category:    "integrity",
					Message:     "Untracked process file while CAS index is sparse; not deleted",
					AutoFixable: false,
				},
			},
		}
	}

	return CheckResult{
		ObjectID:   cand.nameWithoutExt,
		ObjectKind: state.kind,
		FilePath:   cand.cleanPath,
		Issues: []Issue{
			{
				Tier:        1,
				Category:    "integrity",
				Message:     paths.RewriteCanonicalCLIInvocations("Untracked traditional process file; not deleted (use zqk object delete --unlink-references or kernel.cas_object_reconcile_index)"),
				AutoFixable: false,
			},
		},
	}
}

// casIndexSparseVersusDisk reports when the on-disk CAS population clearly exceeds the index,
// which historically caused mass false-orphan deletes.
func casIndexSparseVersusDisk(indexMappings, diskHashFiles int) bool {
	if diskHashFiles <= 0 {
		return false
	}
	if indexMappings == 0 {
		return true
	}
	if diskHashFiles >= indexMappings*2 && diskHashFiles-indexMappings >= 5 {
		return true
	}
	return false
}

func truncateHashPrefix(hash string, n int) string {
	if n <= 0 || hash == "" {
		return ""
	}
	if len(hash) <= n {
		return hash
	}
	return hash[:n]
}

// reindexOrphanCASHashFile registers a hash-named YAML into the kind CAS index when it parses
// as an object of that kind. Returns the object id on success.
func reindexOrphanCASHashFile(ctx context.Context, kind, kindDir, filePath, hash string, cas orphanCASIndexProvider) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var recoveredID string
	err := kernelcas.RunReconcileIndex(ctx, nil, &kernelcas.Mutation{
		Kind:   kind,
		ID:     hash,
		Intent: kernelcas.IntentReconcileIndex,
		CommitFn: func(commitCtx context.Context) error {
			if err := commitCtx.Err(); err != nil {
				return err
			}
			obj, err := storage.ReadYAMLMapFile(filePath)
			if err != nil {
				return err
			}
			oid := objects.GetString(obj, objects.FieldKeyID)
			okind := objects.GetString(obj, objects.FieldKeyKind)
			if oid == "" || (okind != "" && okind != kind) {
				return errfmt.Errorf("orphan CAS file missing id or kind mismatch")
			}
			localCAS := cas
			if localCAS == nil {
				if opened := openWave9CAS(kindDir, kind); opened != nil {
					localCAS = opened
				}
			}
			if localCAS == nil {
				return errfmt.Errorf("CAS unavailable for kind %s", kind)
			}
			idx := localCAS.GetIndex()
			if idx == nil {
				return errfmt.Errorf("CAS index unavailable for kind %s", kind)
			}
			relDir, relErr := filepath.Rel(kindDir, filepath.Dir(filePath))
			var bucketKey string
			if relErr == nil && relDir != "." && relDir != "" {
				bucketKey = relDir
			}
			var setErr error
			if bucketKey != "" {
				setErr = idx.SetMapping(oid, hash, bucketKey)
			} else {
				setErr = idx.SetMapping(oid, hash)
			}
			if setErr != nil {
				return setErr
			}
			recoveredID = oid
			return nil
		},
	})
	return recoveredID, err
}
