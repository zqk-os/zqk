package testdiscovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Engine manages test discovery across multiple languages.
type Engine struct {
	discoverers []Discoverer
}

// NewEngine creates a test discovery engine with default language discoverers.
func NewEngine() *Engine {
	return &Engine{
		discoverers: []Discoverer{
			NewGoDiscoverer(),
			NewPythonDiscoverer(),
			NewTypeScriptDiscoverer(),
			NewCargoDiscoverer(),
		},
	}
}

// RegisterDiscoverer adds a custom language discoverer.
func (e *Engine) RegisterDiscoverer(d Discoverer) {
	e.discoverers = append(e.discoverers, d)
}

// Discover scans the project according to the provided options.
func (e *Engine) Discover(ctx context.Context, opts DiscoveryOptions) ([]DiscoveredTarget, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRoot, canonicalRoot, err := resolveDiscoveryRoot(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}

	workers := resolveDiscoveryWorkers(opts.Workers)
	cache := openDiscoveryCache(cleanRoot, opts)

	// 1. Gather all candidate files
	candidates, err := e.collectCandidateFiles(cleanRoot, canonicalRoot, opts)
	if err != nil {
		return nil, err
	}

	// 2. Process files through worker pool
	allTargets, err := e.runDiscoveryWorkers(ctx, cleanRoot, candidates, opts, cache, workers)
	if err != nil {
		return nil, err
	}

	if cache != nil {
		if saveErr := cache.Save(); saveErr != nil {
			logging.LogSwallowedError(saveErr)
		}
	}

	return allTargets, nil
}

func resolveDiscoveryRoot(projectRoot string) (string, string, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		var err error
		root, err = fileutil.Getwd()
		if err != nil {
			return "", "", errfmt.Newf("failed to determine project root").Wrap(err)
		}
	}
	cleanRoot := filepath.Clean(root)

	// Resolve symlinks on projectRoot to have canonical comparison
	canonicalRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		canonicalRoot = cleanRoot
	}
	return cleanRoot, canonicalRoot, nil
}

func resolveDiscoveryWorkers(requested int) int {
	if requested > 0 {
		return requested
	}
	workers := runtime.NumCPU()
	if workers < 2 {
		return 2
	}
	return workers
}

func openDiscoveryCache(cleanRoot string, opts DiscoveryOptions) *DiscoveryCache {
	if !opts.Incremental {
		return nil
	}
	cachePath := opts.CachePath
	if cachePath == "" {
		cachePath = filepath.Join(cleanRoot, paths.ProjectDataDir, paths.CacheDir, "test_discovery.json")
	}
	return LoadCache(cachePath)
}

func (e *Engine) runDiscoveryWorkers(
	ctx context.Context,
	cleanRoot string,
	candidates []fileCandidate,
	opts DiscoveryOptions,
	cache *DiscoveryCache,
	workers int,
) ([]DiscoveredTarget, error) {
	taskCh := make(chan fileCandidate, len(candidates))
	for _, c := range candidates {
		taskCh <- c
	}
	close(taskCh)

	var (
		mu         sync.Mutex
		allTargets []DiscoveredTarget
		wg         sync.WaitGroup
		errOnce    sync.Once
		firstErr   error
	)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("testdiscovery.worker", "discover test targets in files").StartSimple(func() {
			defer wg.Done()
			for t := range taskCh {
				select {
				case <-ctx.Done():
					errOnce.Do(func() { firstErr = ctx.Err() })
					return
				default:
				}

				fileTargets, ok := e.discoverFileTargets(ctx, cleanRoot, t, opts, cache)
				if !ok {
					continue
				}
				mu.Lock()
				allTargets = append(allTargets, fileTargets...)
				mu.Unlock()
			}
		})
	}

	waitDone := make(chan struct{})
	goroutinelabels.NewGoroutine("testdiscovery.wait", "wait for discovery workers").StartSimple(func() {
		wg.Wait()
		close(waitDone)
	})
	select {
	case <-waitDone:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return allTargets, nil
}

func (e *Engine) discoverFileTargets(
	ctx context.Context,
	cleanRoot string,
	t fileCandidate,
	opts DiscoveryOptions,
	cache *DiscoveryCache,
) ([]DiscoveredTarget, bool) {
	if cache != nil {
		if targets, ok := cache.Get(t.relPath, t.info.ModTime(), nil); ok {
			return targets, true
		}
	}

	content, err := fileutil.ReadFile(t.absPath)
	if err != nil {
		return nil, false
	}

	var fileTargets []DiscoveredTarget
	for _, d := range e.discoverers {
		if len(opts.Languages) > 0 && !containsString(opts.Languages, d.Language()) {
			continue
		}
		if d.CanHandle(t.relPath) {
			found, err := d.Discover(ctx, cleanRoot, t.relPath, content)
			if err != nil {
				continue
			}
			fileTargets = append(fileTargets, found...)
		}
	}

	if cache != nil {
		cache.Set(t.relPath, t.info.ModTime(), content, fileTargets)
	}
	return fileTargets, true
}

type fileCandidate struct {
	relPath string
	absPath string
	info    os.FileInfo
}

func (e *Engine) collectCandidateFiles(cleanRoot, canonicalRoot string, opts DiscoveryOptions) ([]fileCandidate, error) {
	var candidates []fileCandidate

	// Standard ignore directories
	ignoreDirs := map[string]bool{
		".git":               true,
		"node_modules":       true,
		"vendor":             true,
		paths.ProjectDataDir: true,
		"dist":               true,
		"build":              true,
		"target":             true,
	}
	for _, p := range opts.ExcludePaths {
		ignoreDirs[p] = true
	}

	scanPaths := opts.Paths
	if len(scanPaths) == 0 {
		scanPaths = []string{"."}
	}

	for _, sub := range scanPaths {
		targetDir := filepath.Join(cleanRoot, sub)
		err := filepath.Walk(targetDir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				logging.LogSwallowedError(err)
				return nil
			}

			// Security check: Verify path stays strictly within projectRoot (reject symlink escapes
			// including sibling-prefix directories like /tmp/proj-evil when root is /tmp/proj).
			canonicalPath, err := filepath.EvalSymlinks(path)
			if err != nil || !isPathWithinRoot(canonicalPath, canonicalRoot) {
				// Outside project root boundary or broken symlink! Skip or reject
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			name := info.Name()
			if info.IsDir() {
				if ignoreDirs[name] || strings.HasPrefix(name, ".") && name != "." {
					return filepath.SkipDir
				}
				return nil
			}

			relPath, err := filepath.Rel(cleanRoot, path)
			if err != nil {
				logging.LogSwallowedError(err)
				return nil
			}

			// Check if any discoverer handles this file
			handles := false
			for _, d := range e.discoverers {
				if len(opts.Languages) > 0 && !containsString(opts.Languages, d.Language()) {
					continue
				}
				if d.CanHandle(relPath) {
					handles = true
					break
				}
			}

			if handles {
				candidates = append(candidates, fileCandidate{
					relPath: relPath,
					absPath: path,
					info:    info,
				})
			}
			return nil
		})
		if err != nil {
			return nil, errfmt.Newf("error walking path %s", sub).Wrap(err)
		}
	}

	return candidates, nil
}

// GenerateTestCaseObject transforms a DiscoveredTarget into a compliant test_case kernel object.
func (e *Engine) GenerateTestCaseObject(target DiscoveredTarget, projectRoot string) (map[string]any, error) {
	rawID := fmt.Sprintf("%s:%s:%s", target.Language, target.Path, target.Function)
	h := sha256.Sum256([]byte(rawID))
	tcID := fmt.Sprintf("TST-%s-%s", strings.ToUpper(target.Language), hex.EncodeToString(h[:4]))

	category := classifyTestCategory(target.Tags)

	now := time.Now().UTC().Format(time.RFC3339)

	tcObj := map[string]any{
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeyID:              tcID,
		objects.FieldKeyTitle:           fmt.Sprintf("[%s] %s (%s)", strings.ToUpper(target.Language), target.Function, target.Path),
		objects.FieldKeyDescription:     fmt.Sprintf("Discovered automated test in %s at %s:%d", target.Language, target.Path, target.Line),
		objects.FieldKeyStatus:          objects.ObjectStatusOriginated,
		objects.FieldKeyCategory:        category,
		objects.FieldKeyPathOrID:        target.Path,
		objects.FieldKeyCriteriaRefs:    target.CriteriaRefs,
		objects.FieldKeyRequirementRefs: target.RequirementRefs,
		objects.FieldKeyCreatedAt:       now,
		objects.FieldKeyUpdatedAt:       now,
	}

	if target.ExecutionCommand != "" {
		tcObj[objects.FieldKeyVerificationSuites] = []string{target.ExecutionCommand}
	}

	return tcObj, nil
}

func classifyTestCategory(tags []string) string {
	for _, tag := range tags {
		lower := strings.ToLower(tag)
		switch {
		case strings.Contains(lower, "integration"):
			return "integration"
		case strings.Contains(lower, "e2e"):
			return "e2e"
		case strings.Contains(lower, "benchmark") || strings.Contains(lower, "perf"):
			return "performance"
		}
	}
	return "unit"
}

func isPathWithinRoot(targetPath, rootPath string) bool {
	rel, err := filepath.Rel(rootPath, targetPath)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func containsString(slice []string, val string) bool {
	for _, s := range slice {
		if strings.EqualFold(s, val) {
			return true
		}
	}
	return false
}
