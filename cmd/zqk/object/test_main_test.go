package object

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	code := m.Run()
	CleanupSharedCLIBinary()
	os.Exit(code)
}
