package fileutil

import (
	"os"
	"sync"
)

// cwdCache keeps the working directory for the life of the process. Each lookup
// checks the identity of "." so a directory change made outside Chdir, such as
// os.Chdir or testing.T.Chdir, is observed and the cached path is refreshed.
// The cached path is also checked against ".", because a removed directory's
// inode can be reused by a directory at another path, and a renamed directory
// keeps its inode while its path changes.
type cwdCacheState struct {
	mu      sync.Mutex
	path    string
	dirInfo os.FileInfo
	valid   bool
}

var processCwd cwdCacheState

// Getwd returns the working directory. The result is cached until the working
// directory changes or ResetGetwdCache is called.
func Getwd() (string, error) {
	current, statErr := os.Stat(".")

	processCwd.mu.Lock()
	defer processCwd.mu.Unlock()

	if statErr == nil && processCwd.valid && processCwd.dirInfo != nil && os.SameFile(processCwd.dirInfo, current) {
		// The saved identity can match "." after the inode is reused or the
		// directory is renamed. Reuse the path only while that path still
		// names the current directory.
		if cachedInfo, cachedErr := os.Stat(processCwd.path); cachedErr == nil && os.SameFile(cachedInfo, current) {
			return processCwd.path, nil
		}
	}

	wd, err := os.Getwd()
	if err != nil {
		processCwd.valid = false
		return wd, err
	}
	if statErr != nil {
		processCwd.valid = false
		return wd, nil
	}
	processCwd.path = wd
	processCwd.dirInfo = current
	processCwd.valid = true
	return wd, nil
}

// Chdir changes the working directory and drops the cached working directory.
func Chdir(dir string) error {
	err := os.Chdir(dir)
	ResetGetwdCache()
	return err
}

// ResetGetwdCache forgets the cached working directory.
func ResetGetwdCache() {
	processCwd.mu.Lock()
	processCwd.path = ""
	processCwd.dirInfo = nil
	processCwd.valid = false
	processCwd.mu.Unlock()
}
