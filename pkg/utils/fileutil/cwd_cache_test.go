package fileutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetwdCacheFollowsDirectoryChanges(t *testing.T) {
	original, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
		ResetGetwdCache()
	})

	first := t.TempDir()
	second := t.TempDir()
	if err := os.Chdir(first); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	got, err := Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	want, _ := filepath.EvalSymlinks(first)
	if resolved, _ := filepath.EvalSymlinks(got); resolved != want {
		t.Fatalf("Getwd = %q; want %q", got, first)
	}

	// A change made directly through os.Chdir must be observed.
	if err := os.Chdir(second); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	got, err = Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	want, _ = filepath.EvalSymlinks(second)
	if resolved, _ := filepath.EvalSymlinks(got); resolved != want {
		t.Fatalf("Getwd after os.Chdir = %q; want %q", got, second)
	}

	if err := Chdir(first); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	got, err = Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	want, _ = filepath.EvalSymlinks(first)
	if resolved, _ := filepath.EvalSymlinks(got); resolved != want {
		t.Fatalf("Getwd after Chdir = %q; want %q", got, first)
	}
}
