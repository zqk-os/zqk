package paths

import (
	"path/filepath"
	"sync"

	"github.com/zqk-os/zqk/pkg/stampmemo"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// discoveredFromCwd is keyed by cwd+\0+relativePath (cwd × closed relative names).
// Stamp is the cwd. ResetCwdDiscovery after tests that chdir.
var discoveredFromCwd stampmemo.Table[string]

// ResetCwdDiscovery forgets cwd walks because the key space (working directory) changed.
// Domain-file memos are reset too: tests that chdir then materialize specs must not
// keep a miss from the previous working directory.
func ResetCwdDiscovery() {
	discoveredFromCwd.Reset()
	domainFiles.Reset()
	fileutil.ResetGetwdCache()
	runCwdDiscoveryResets()
}

var (
	cwdDiscoveryResetsMu sync.Mutex
	cwdDiscoveryResets   []func()
)

// RegisterCwdDiscoveryReset adds a callback that ResetCwdDiscovery runs after
// clearing its own discovery caches. Packages that cache paths derived from
// the working directory use it to drop those paths together.
func RegisterCwdDiscoveryReset(reset func()) {
	if reset == nil {
		return
	}
	cwdDiscoveryResetsMu.Lock()
	cwdDiscoveryResets = append(cwdDiscoveryResets, reset)
	cwdDiscoveryResetsMu.Unlock()
}

func runCwdDiscoveryResets() {
	cwdDiscoveryResetsMu.Lock()
	callbacks := append([]func(){}, cwdDiscoveryResets...)
	cwdDiscoveryResetsMu.Unlock()
	for _, reset := range callbacks {
		reset()
	}
}

// FirstExistingFromCwd walks from the working directory toward the filesystem root
// and returns the first existing path for rel. Missing is "".
func FirstExistingFromCwd(rel string) string {
	if rel == "" {
		return ""
	}
	wd, err := fileutil.Getwd()
	if err != nil {
		return ""
	}
	hit, loadErr := discoveredFromCwd.Load(wd+"\x00"+rel, stampmemo.Of(wd), func() (string, error) {
		dir := wd
		for {
			candidate := filepath.Join(dir, rel)
			if stampmemo.Of(candidate) != 0 {
				return candidate, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return "", nil
			}
			dir = parent
		}
	})
	if loadErr != nil {
		fileutil.ObserveSwallowedError(loadErr)
		return ""
	}
	return hit
}

// FirstExistingFromCwdAny returns the first existing candidate, trying each
// relative path in order (cwd toward filesystem root per name).
func FirstExistingFromCwdAny(rels []string) string {
	for _, rel := range rels {
		if hit := FirstExistingFromCwd(rel); hit != "" {
			return hit
		}
	}
	return ""
}
