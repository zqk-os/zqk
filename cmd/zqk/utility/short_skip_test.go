package utility

import (
	"flag"
	"os"
	"testing"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

// TestMain installs per-project CAS index queues so each test's Create + Flush
// see the same index updates (avoids "ID not found in CAS directory" in ref validation).
// Under -short only the fast helper tests run; tests that build storage-backed
// projects or scenario builders call skipSlowUnderShort.
func TestMain(m *testing.M) {
	flag.Parse()
	caspkg.SetListingIndexWriteQueueFactoryToPerProjectRoot()
	code := m.Run()
	caspkg.SetListingIndexWriteQueueFactory(nil)
	os.Exit(code)
}

// skipSlowUnderShort keeps storage-backed and scenario-builder tests out of the
// -short unit profile; they run in the full (non-short) suite.
func skipSlowUnderShort(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("storage-backed utility test; runs without -short")
	}
}
