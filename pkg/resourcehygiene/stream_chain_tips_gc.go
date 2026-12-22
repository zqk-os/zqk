package resourcehygiene

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// isUnderStreamChainTipsDir reports whether path lexically resides under
// <zqkDir>/state/stream_chain_tips.
func isUnderStreamChainTipsDir(zqkDir, path string) bool {
	if strings.TrimSpace(zqkDir) == "" || strings.TrimSpace(path) == "" {
		return false
	}
	tipsRoot := filepath.Join(filepath.Clean(zqkDir), paths.StateDir, paths.StreamChainTipsSubdir)
	rel, err := filepath.Rel(tipsRoot, filepath.Clean(path))
	if err != nil {
		return false
	}
	slash := filepath.ToSlash(rel)
	return slash != "" && slash != "." && slash != ".." && !strings.HasPrefix(slash, "../")
}

// isOrphanedStreamChainTip reports whether path is a regular sidecar file at
// <zqkDir>/state/stream_chain_tips/<kind>/<seg>.tip whose backing segment
// <zqkDir>/streams/<kind>/<seg> is confirmed absent (IsNotExist).
//
// It fails closed (returns false) on symlinks, non-regular files, unexpected
// nesting depths, path-traversal segments, non-.tip names, or any stat/IO error
// other than os.ErrNotExist.
func isOrphanedStreamChainTip(zqkDir, path string) bool {
	if strings.TrimSpace(zqkDir) == "" || strings.TrimSpace(path) == "" {
		return false
	}
	cleanZqk := filepath.Clean(zqkDir)
	tipsRoot := filepath.Join(cleanZqk, paths.StateDir, paths.StreamChainTipsSubdir)
	cleanPath := filepath.Clean(path)

	rel, err := filepath.Rel(tipsRoot, cleanPath)
	if err != nil {
		return false
	}
	relSlash := filepath.ToSlash(rel)
	if relSlash == "" || relSlash == "." || relSlash == ".." || strings.HasPrefix(relSlash, "../") {
		return false
	}
	parts := strings.Split(relSlash, "/")
	if len(parts) != 2 {
		return false
	}
	kind, tipName := parts[0], parts[1]
	if !paths.IsSafeStreamPathToken(kind) || !strings.HasSuffix(tipName, paths.StreamChainTipSuffix) {
		return false
	}
	segName := strings.TrimSuffix(tipName, paths.StreamChainTipSuffix)
	if !paths.IsSafeStreamPathToken(segName) {
		return false
	}

	if !isRealDir(tipsRoot) || !isRealDir(filepath.Join(tipsRoot, kind)) {
		return false
	}
	fileInfo, statErr := fileutil.Lstat(cleanPath)
	if statErr != nil || !fileInfo.Mode().IsRegular() {
		return false
	}

	streamsRoot := filepath.Join(cleanZqk, paths.StreamsDir)
	streamKindDir := filepath.Join(streamsRoot, kind)
	segPath := filepath.Join(streamKindDir, segName)
	segRel, segRelErr := filepath.Rel(streamsRoot, segPath)
	if segRelErr != nil {
		return false
	}
	segParts := strings.Split(filepath.ToSlash(segRel), "/")
	if len(segParts) != 2 || segParts[0] != kind || segParts[1] != segName {
		return false
	}
	if !isRealDirOrAbsent(streamsRoot) || !isRealDirOrAbsent(streamKindDir) {
		return false
	}

	_, backingErr := fileutil.Lstat(segPath)
	return fileutil.IsNotExist(backingErr)
}

func isRealDir(dir string) bool {
	info, err := fileutil.Lstat(dir)
	if err != nil {
		return false
	}
	return info.IsDir() && info.Mode()&fs.ModeSymlink == 0
}

func isRealDirOrAbsent(dir string) bool {
	info, err := fileutil.Lstat(dir)
	if err != nil {
		return fileutil.IsNotExist(err)
	}
	return info.IsDir() && info.Mode()&fs.ModeSymlink == 0
}

// unlinkStreamChainTipSidecar best-effort removes the regular .tip sidecar for a
// deleted stream segment, ignoring IsNotExist and logging any other removal error.
func unlinkStreamChainTipSidecar(segmentPath string) {
	tipPath, ok := paths.StreamChainTipPathForSegment(segmentPath)
	if !ok {
		return
	}
	info, statErr := fileutil.Lstat(tipPath)
	if statErr != nil {
		if !fileutil.IsNotExist(statErr) {
			logging.LogSwallowedError(statErr)
		}
		return
	}
	if !info.Mode().IsRegular() {
		return
	}
	removeFileBestEffort(tipPath)
}

func removeFileBestEffort(path string) {
	if err := fileutil.Remove(path); err != nil && !fileutil.IsNotExist(err) {
		logging.LogSwallowedError(err)
	}
}
