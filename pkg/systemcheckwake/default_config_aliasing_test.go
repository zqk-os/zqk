package systemcheckwake

import "testing"

func TestDefaultConfig_NoPointerAliasing(t *testing.T) {
	t.Parallel()
	cfg := DefaultConfig()

	*cfg.MinWarnings = 42

	if *cfg.MinDraftPlane != 1 {
		t.Errorf("MinDraftPlane mutated via MinWarnings alias: got %d, want 1", *cfg.MinDraftPlane)
	}
	if *cfg.MinErrorStatus != 1 {
		t.Errorf("MinErrorStatus mutated via MinWarnings alias: got %d, want 1", *cfg.MinErrorStatus)
	}
	if *cfg.MinBlocking != 1 {
		t.Errorf("MinBlocking mutated via MinWarnings alias: got %d, want 1", *cfg.MinBlocking)
	}
	if *cfg.MinInformational != 1 {
		t.Errorf("MinInformational mutated via MinWarnings alias: got %d, want 1", *cfg.MinInformational)
	}
}
