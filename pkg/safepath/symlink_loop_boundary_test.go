package safepath

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestVerifySymlinkContainment_LoopTerminationBoundaries(t *testing.T) {
	origEval := evalSymlinksFn
	t.Cleanup(func() {
		evalSymlinksFn = origEval
	})

	root := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}

	t.Run("terminates_when_walk_reaches_root", func(t *testing.T) {
		calls := 0
		evalSymlinksFn = func(path string) (string, error) {
			calls++
			if calls == 1 {
				return realRoot, nil
			}
			return "", errors.New("simulated post-root eval failure")
		}

		candidate := filepath.Join(root, "nonexistent-sub", "leaf.txt")
		if err := verifySymlinkContainment(root, candidate); err != nil {
			t.Fatalf("expected nil when ancestor walk reaches root, got %v", err)
		}
	})

	t.Run("terminates_at_filesystem_root_when_parent_equals_curr", func(t *testing.T) {
		calls := 0
		evalSymlinksFn = func(path string) (string, error) {
			calls++
			if calls == 1 {
				return realRoot, nil
			}
			return "", errors.New("simulated unresolvable ancestor")
		}

		// Non-existent path directly under filesystem root avoids symlinked OS prefixes (e.g. /var -> /private/var)
		// and ensures curr never equals root, walking all the way up until parent == curr at "/".
		disjoint := filepath.Join(string(filepath.Separator), "zqk-nonexistent-root-segment", "missing")
		if err := verifySymlinkContainment(root, disjoint); err != nil {
			t.Fatalf("expected nil when walk reaches filesystem root, got %v", err)
		}
	})

	t.Run("rejects_resolved_path_outside_real_root", func(t *testing.T) {
		outside := t.TempDir()
		realOutside, err := filepath.EvalSymlinks(outside)
		if err != nil {
			t.Fatalf("EvalSymlinks(outside): %v", err)
		}
		calls := 0
		evalSymlinksFn = func(path string) (string, error) {
			calls++
			if calls == 1 {
				return realRoot, nil
			}
			return filepath.Join(realOutside, "escaped.txt"), nil
		}

		if _, err := JoinUnderRoot(root, "child.txt"); err == nil {
			t.Fatal("expected JoinUnderRoot to reject resolved path escaping realRoot")
		}
	})
}
