package testenvroot

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	packsDirName               = "packs"
	packSpecsSubdir            = "specs"
	packLifecycleDir           = "lifecycles"
	specIndexFileName          = "spec_index.json"
	moduleMarkerFile           = "go.mod"
	bootstrapParallelThreshold = 32
	bootstrapWriteWorkers      = 8
)

type fixtureFile struct {
	relPath string
	data    []byte
}

type bootstrapSnapshot struct {
	files []fixtureFile
}

type snapshotBuilder struct {
	files []fixtureFile
	index map[string]int
}

func newSnapshotBuilder() *snapshotBuilder {
	return &snapshotBuilder{
		index: make(map[string]int),
	}
}

func (b *snapshotBuilder) add(relPath string, data []byte) {
	cleanRel := filepath.Clean(relPath)
	if idx, exists := b.index[cleanRel]; exists {
		b.files[idx].data = data
		return
	}
	b.index[cleanRel] = len(b.files)
	b.files = append(b.files, fixtureFile{
		relPath: cleanRel,
		data:    data,
	})
}

type bootstrapSnapshotCache struct {
	mu        sync.RWMutex
	snapshots map[string]*bootstrapSnapshot
}

var rootSnapshotCache = &bootstrapSnapshotCache{
	snapshots: make(map[string]*bootstrapSnapshot),
}

func (c *bootstrapSnapshotCache) getOrBuild(projectRoot string) (*bootstrapSnapshot, error) {
	c.mu.RLock()
	snap, ok := c.snapshots[projectRoot]
	c.mu.RUnlock()
	if ok {
		return snap, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if snap, ok := c.snapshots[projectRoot]; ok {
		return snap, nil
	}
	snap, err := collectBootstrapSnapshot(projectRoot)
	if err != nil {
		return nil, err
	}
	c.snapshots[projectRoot] = snap
	return snap, nil
}

func cacheableProjectRoot(projectRoot string) (string, bool) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", false
	}
	cleanAbs := filepath.Clean(absRoot)
	canonical := resolveCanonicalPath(cleanAbs)
	if isUnderTempDir(cleanAbs) || isUnderTempDir(canonical) {
		return "", false
	}
	info, err := fileutil.Stat(filepath.Join(canonical, moduleMarkerFile))
	if err != nil || info.IsDir() {
		return "", false
	}
	return canonical, true
}

func resolveCanonicalPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return p
}

func isUnderTempDir(absPath string) bool {
	tempDir := filepath.Clean(fileutil.TempDir())
	if isPathWithin(absPath, tempDir) {
		return true
	}
	resolvedTemp := resolveCanonicalPath(tempDir)
	return resolvedTemp != tempDir && isPathWithin(absPath, resolvedTemp)
}

func isPathWithin(path, dir string) bool {
	if path == dir {
		return true
	}
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}

func ensureDirOnce(dir string, createdDirs map[string]struct{}) error {
	cleanDir := filepath.Clean(dir)
	if _, ok := createdDirs[cleanDir]; ok {
		return nil
	}
	if err := fileutil.EnsureDir(cleanDir); err != nil {
		return err
	}
	createdDirs[cleanDir] = struct{}{}
	return nil
}

func readFixtureFile(sourcePath string) ([]byte, error) {
	data, err := fileutil.ReadFile(sourcePath)
	if err != nil {
		return nil, errfmt.Errorf("failed to read source file %s: %w", sourcePath, err)
	}
	return data, nil
}

// linkOrCopyYAML copies sourcePath to targetPath so tests cannot mutate repository schemas.
func linkOrCopyYAML(sourcePath, targetPath string) error {
	data, err := readFixtureFile(sourcePath)
	if err != nil {
		return err
	}
	if err := fileutil.WriteFile(targetPath, data, paths.FilePerm600); err != nil {
		return errfmt.Errorf("failed to write target file %s: %w", targetPath, err)
	}
	return nil
}

func walkYAMLFiles(sourceDir string, visit func(path, rel string) error) error {
	if _, err := fileutil.Stat(sourceDir); fileutil.IsNotExist(err) {
		return nil
	}
	return filepath.WalkDir(sourceDir, func(path string, d fileutil.DirEntry, err error) error {
		if err != nil {
			if fileutil.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || !fileutil.IsYAMLPath(path) {
			return nil
		}
		rel, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		return visit(path, rel)
	})
}

// copyYAMLFilesFromProject copies *.yaml/*.yml from projectRoot/relDir recursively into testRoot/relDir.
func copyYAMLFilesFromProject(testRoot, projectRoot, relDir string) error {
	sourceDir := filepath.Join(projectRoot, relDir)
	targetDir := filepath.Join(testRoot, relDir)
	return copyYAMLFiles(sourceDir, targetDir)
}

func copyPackSubdirYAML(testRoot, projectRoot, packSubdir, internalTargetBase string) error {
	packsDir := filepath.Join(projectRoot, packsDirName)
	entries, err := fileutil.ReadDir(packsDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		packDir := filepath.Join(packsDir, entry.Name(), packSubdir)
		targetDir := filepath.Join(testRoot, internalTargetBase, entry.Name())
		if err := copyYAMLFiles(packDir, targetDir); err != nil {
			return err
		}
	}
	return nil
}

// CopyObjectSpecsFromProject copies YAML object specs from projectRoot into testRoot
// (under .zqk/specs/objects).
func CopyObjectSpecsFromProject(testRoot, projectRoot string) error {
	if err := copyYAMLFilesFromProject(testRoot, projectRoot, paths.ProcessInternalObjectSpecsDir); err != nil {
		return err
	}
	return copyPackSubdirYAML(testRoot, projectRoot, packSpecsSubdir, paths.ProcessInternalObjectSpecsDir)
}

// CopyLifecyclesFromProject copies YAML lifecycle files from projectRoot into testRoot.
// FileObjectStorage binds a LifecycleLoader to <testRoot>/.zqk/specs/lifecycles;
// empty TEST_ROOT dirs make Create fail with "failed to read lifecycle file".
func CopyLifecyclesFromProject(testRoot, projectRoot string) error {
	if err := copyYAMLFilesFromProject(testRoot, projectRoot, paths.ProcessInternalLifecyclesDir); err != nil {
		return err
	}
	return copyPackSubdirYAML(testRoot, projectRoot, packLifecycleDir, paths.ProcessInternalLifecyclesDir)
}

// CopyTraitsFromProject copies YAML trait files from projectRoot into testRoot
// (under .zqk/specs/traits).
func CopyTraitsFromProject(testRoot, projectRoot string) error {
	return copyYAMLFilesFromProject(testRoot, projectRoot, paths.ProcessInternalTraitsDir)
}

// CopyConfigsFromProject copies YAML config files from projectRoot into testRoot
// (under .zqk/specs/configs).
func CopyConfigsFromProject(testRoot, projectRoot string) error {
	return copyYAMLFilesFromProject(testRoot, projectRoot, paths.ProcessInternalConfigsDir)
}

// CopySpecIndexFromProject copies spec_index.json from projectRoot into testRoot if present.
func CopySpecIndexFromProject(testRoot, projectRoot string) error {
	sourcePath := filepath.Join(projectRoot, paths.ProcessInternalDir, specIndexFileName)
	targetDir := filepath.Join(testRoot, paths.ProcessInternalDir)
	if _, err := fileutil.Stat(sourcePath); fileutil.IsNotExist(err) {
		return nil
	}
	if err := fileutil.EnsureDir(targetDir); err != nil {
		return errfmt.Newf("failed to create target directory").Wrap(err)
	}
	targetPath := filepath.Join(targetDir, specIndexFileName)
	return linkOrCopyYAML(sourcePath, targetPath)
}

func copyYAMLFiles(sourceDir, targetDir string) error {
	createdDirs := make(map[string]struct{})
	return walkYAMLFiles(sourceDir, func(path, rel string) error {
		targetPath := filepath.Join(targetDir, rel)
		if err := ensureDirOnce(filepath.Dir(targetPath), createdDirs); err != nil {
			return err
		}
		return linkOrCopyYAML(path, targetPath)
	})
}

func packProjectionTarget(rel string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 3 {
		return "", false
	}
	subRel := filepath.Join(parts[2:]...)
	switch parts[1] {
	case packSpecsSubdir:
		return filepath.Join(paths.ProcessInternalObjectSpecsDir, subRel), true
	case packLifecycleDir:
		return filepath.Join(paths.ProcessInternalLifecyclesDir, subRel), true
	default:
		return "", false
	}
}

func collectBootstrapSnapshot(projectRoot string) (*bootstrapSnapshot, error) {
	builder := newSnapshotBuilder()

	internalSrc := filepath.Join(projectRoot, paths.ProcessInternalDir)
	if err := walkYAMLFiles(internalSrc, func(path, rel string) error {
		data, err := readFixtureFile(path)
		if err != nil {
			return err
		}
		builder.add(filepath.Join(paths.ProcessInternalDir, rel), data)
		return nil
	}); err != nil {
		return nil, err
	}

	packsSrc := filepath.Join(projectRoot, packsDirName)
	if err := walkYAMLFiles(packsSrc, func(path, rel string) error {
		data, err := readFixtureFile(path)
		if err != nil {
			return err
		}
		builder.add(filepath.Join(packsDirName, rel), data)
		if projectedRel, ok := packProjectionTarget(rel); ok {
			builder.add(projectedRel, data)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	specIndexSrc := filepath.Join(projectRoot, paths.ProcessInternalDir, specIndexFileName)
	if _, err := fileutil.Stat(specIndexSrc); err == nil {
		data, readErr := readFixtureFile(specIndexSrc)
		if readErr != nil {
			return nil, readErr
		}
		builder.add(filepath.Join(paths.ProcessInternalDir, specIndexFileName), data)
	}

	return &bootstrapSnapshot{files: builder.files}, nil
}

func createSnapshotDirs(testRoot string, snap *bootstrapSnapshot) error {
	createdDirs := make(map[string]struct{}, len(snap.files))
	for _, entry := range snap.files {
		dir := filepath.Dir(filepath.Join(testRoot, entry.relPath))
		if err := ensureDirOnce(dir, createdDirs); err != nil {
			return err
		}
	}
	return nil
}

func writeSnapshotEntry(testRoot string, entry fixtureFile) error {
	targetPath := filepath.Join(testRoot, entry.relPath)
	if err := fileutil.WriteFile(targetPath, entry.data, paths.FilePerm600); err != nil {
		return errfmt.Errorf("failed to write target file %s: %w", targetPath, err)
	}
	return nil
}

func applyBootstrapSnapshot(testRoot string, snap *bootstrapSnapshot) error {
	if err := createSnapshotDirs(testRoot, snap); err != nil {
		return err
	}
	if len(snap.files) < bootstrapParallelThreshold {
		for _, entry := range snap.files {
			if err := writeSnapshotEntry(testRoot, entry); err != nil {
				return err
			}
		}
		return nil
	}
	return applyBootstrapSnapshotParallel(testRoot, snap)
}

func applyBootstrapSnapshotParallel(testRoot string, snap *bootstrapSnapshot) error {
	var (
		nextIdx  atomic.Int64
		errOnce  sync.Once
		firstErr error
		wg       sync.WaitGroup
	)
	total := int64(len(snap.files))
	for i := 0; i < bootstrapWriteWorkers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("testenvroot_snapshot_writer", "parallel fixture file writer").StartSimple(func() {
			defer wg.Done()
			for {
				idx := nextIdx.Add(1) - 1
				if idx >= total {
					return
				}
				if err := writeSnapshotEntry(testRoot, snap.files[idx]); err != nil {
					errOnce.Do(func() {
						firstErr = err
					})
					return
				}
			}
		})
	}
	wg.Wait()
	return firstErr
}

// BootstrapRoot creates the minimal directory layout under testRoot and, when projectRoot
// is non-empty, copies object spec, lifecycle, trait, and config YAML from projectRoot
// (same contract as pkg/testing.BootstrapTestRoot, plus lifecycles/traits/configs required
// for hermetic storage Create and ID validation without repo-tree fallback).
func BootstrapRoot(testRoot, projectRoot string) error {
	if _, err := Setup(testRoot); err != nil {
		return err
	}
	if projectRoot == "" {
		return nil
	}
	var (
		snap *bootstrapSnapshot
		err  error
	)
	if cacheKey, ok := cacheableProjectRoot(projectRoot); ok {
		snap, err = rootSnapshotCache.getOrBuild(cacheKey)
	} else {
		snap, err = collectBootstrapSnapshot(projectRoot)
	}
	if err != nil {
		return err
	}
	return applyBootstrapSnapshot(testRoot, snap)
}
