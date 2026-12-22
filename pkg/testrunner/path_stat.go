package testrunner

import (
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func statProjectPath(path, projectRoot string) (fileutil.FileInfo, error) {
	return fileutil.Stat(resolveFilePath(path, projectRoot))
}
