package logging

import (
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func init() {
	fileutil.RegisterSwallowedErrorObserver(LogSwallowedError)
}
