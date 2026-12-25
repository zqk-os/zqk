package ideadapter

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// Dedicated adapter failure trail. Profile Fluent logs often never land on disk when
// IDE owns stdio; this file is always inspectable next to mcp-trace.log.
const ideAdapterDiagFile = "ide-adapter.log"

var (
	diagMu   sync.Mutex
	diagPath string
)

// SetDiagLogRoot sets the project root used for .zqk/mcp/logs/ide-adapter.log.
func SetDiagLogRoot(projectRoot string) {
	diagMu.Lock()
	defer diagMu.Unlock()
	if projectRoot == "" {
		diagPath = ""
		return
	}
	diagPath = filepath.Join(paths.MCPDirPath(projectRoot), paths.MCPLogsDir, ideAdapterDiagFile)
}

func diagf(format string, args ...any) {
	diagMu.Lock()
	path := diagPath
	diagMu.Unlock()
	if path == "" {
		return
	}
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm750); err != nil {
		return
	}
	f, err := fileutil.OpenFile(path, fileutil.O_APPEND|fileutil.O_CREATE|fileutil.O_WRONLY, paths.FilePerm600)
	if err != nil {
		return
	}
	defer f.Close()
	line := fmt.Sprintf("[%s] %s\n", zqktime.NowLayoutUTC(zqktime.LayoutDateTimeMillis), fmt.Sprintf(format, args...))
	if _, err := f.WriteString(line); err != nil {
		logging.LogSwallowedError(err)
	}
}
