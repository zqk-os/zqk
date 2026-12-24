package objects

import (
	"path/filepath"
	"sync"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
)

var prewarmWG sync.WaitGroup

// DrainPrewarmForTesting blocks until any in-flight prewarm background goroutines complete.
func DrainPrewarmForTesting() {
	prewarmWG.Wait()
}

// InitializeKindMapperForProjectRoot configures the global kind mapper directories
// for projectRoot and initializes it synchronously so storage operations work immediately
// without spawning background spec/field prewarm goroutines.
func InitializeKindMapperForProjectRoot(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	if mapper := GetGlobalKindMapper(); mapper != nil {
		mapper.SetDirectories(processDir, specsDir)
		if err := mapper.Initialize(); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

// PrewarmGlobalsForProjectRoot warms the global kind mapper, spec loader, and field registry
// for the given project root. Preferred pattern: load once (here), cache (singleton registry),
// hot path uses GetFieldsForKindIfLoaded so it never blocks on LoadFields (CLI_PERFORMANCE §2).
//
// Heavy work (spec loader loop, field registry LoadFields) runs in background so PreRunE
// does not block 30–90s. Resolver and mapper init stay sync so storage is usable immediately.
// Call this when storage is created in long-lived modes (daemon/MCP) or in tests.
// See OBJECT_OPERATIONS_PERFORMANCE.md and CACHE_MANAGEMENT_STRATEGY.
func PrewarmGlobalsForProjectRoot(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	InitializeKindMapperForProjectRoot(projectRoot)
	// Run heavy prewarm (83 specs + field registry) in background so we don't block the CLI.
	// Hot path uses GetFieldsForKindIfLoaded; when this completes, cache is warm for later use.
	prewarmWG.Add(1)
	goroutinelabels.NewGoroutine("objects", "prewarm").StartSimple(func() {
		defer prewarmWG.Done()
		loader := GetGlobalSpecLoader()
		if mapper := GetGlobalKindMapper(); mapper != nil {
			for _, kind := range mapper.GetAllKinds() {
				if _, err := loader.LoadSpecWithInheritance(kind + ".yaml"); err != nil {
					logging.LogSwallowedError(err)
				}
			}
		}
		if fr := GetGlobalFieldRegistry(); fr != nil {
			if err := fr.LoadFields(); err != nil {
				logging.LogSwallowedError(err)
			}
		}
	})
}
