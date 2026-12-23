package objectidcache

import (
	"sync"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const emptyValue = ""

// ProjectRootResolver maps empty/"." sentinels to a concrete project root.
type ProjectRootResolver func(projectRoot string) string

var (
	resolveProjectRootMu sync.RWMutex
	projectRootResolver  ProjectRootResolver = defaultResolveProjectRoot
)

func defaultResolveProjectRoot(projectRoot string) string {
	if projectRoot == emptyValue || projectRoot == "." {
		if wd, err := fileutil.Getwd(); err == nil {
			return wd
		}
	}
	return projectRoot
}

func getProjectRootResolver() ProjectRootResolver {
	resolveProjectRootMu.RLock()
	fn := projectRootResolver
	resolveProjectRootMu.RUnlock()
	if fn == nil {
		return defaultResolveProjectRoot
	}
	return fn
}

func resolveProjectRoot(projectRoot string) string {
	return getProjectRootResolver()(projectRoot)
}

// SetProjectRootResolver installs the CLI-aware resolver (walks to brand settings).
// Call from cmd/zqk/system init so cache ops share ProjectRootOrResolveDot.
func SetProjectRootResolver(fn ProjectRootResolver) {
	if fn != nil {
		resolveProjectRootMu.Lock()
		projectRootResolver = fn
		resolveProjectRootMu.Unlock()
	}
}
