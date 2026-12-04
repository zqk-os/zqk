package storage

import (
	"testing"
)

type stubCleanupRegistrar struct {
	fns []func()
}

func (s *stubCleanupRegistrar) Cleanup(fn func()) {
	s.fns = append(s.fns, fn)
}

func (s *stubCleanupRegistrar) run() {
	for i := len(s.fns) - 1; i >= 0; i-- {
		s.fns[i]()
	}
}

func TestNewFileObjectStorageForTesting_RegistersAutoCloseCleanup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	reg := &stubCleanupRegistrar{}

	st, err := NewFileObjectStorageForTesting(reg, root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTesting: %v", err)
	}
	if len(reg.fns) != 1 {
		t.Fatalf("expected 1 cleanup hook registered, got %d", len(reg.fns))
	}
	if st.closed.Load() {
		t.Fatal("storage should not be closed before cleanup runs")
	}

	reg.run()

	if !st.closed.Load() {
		t.Fatal("expected storage to be closed after registered cleanup ran")
	}
}
