package scheduler

import (
	"os"
	"testing"

	"github.com/zqk-os/zqk/cmd/zqk/object"
)

func TestMain(m *testing.M) {
	code := m.Run()
	object.CleanupSharedCLIBinary()
	os.Exit(code)
}
