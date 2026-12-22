package fileutil

import (
	"os"
	"path/filepath"
	"strconv"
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

func TestGetwdCacheRejectsStalePathAfterDirectoryRemoval(t *testing.T) {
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

	parent := t.TempDir()
	removed := filepath.Join(parent, "removed")
	if err := Mkdir(removed, 0o755); err != nil {
		t.Fatalf("mkdir removed: %v", err)
	}
	if err := os.Chdir(removed); err != nil {
		t.Fatalf("chdir removed: %v", err)
	}
	if _, err := Getwd(); err != nil {
		t.Fatalf("Getwd in removed directory: %v", err)
	}
	removedInfo, err := os.Stat(".")
	if err != nil {
		t.Fatalf("stat removed directory: %v", err)
	}

	if err := os.Chdir(original); err != nil {
		t.Fatalf("leave removed directory: %v", err)
	}
	if err := RemoveAll(removed); err != nil {
		t.Fatalf("remove directory: %v", err)
	}

	// Recreate directories until one reuses the removed directory's identity,
	// when the filesystem reuses inode numbers. Otherwise check a new directory.
	recreated := ""
	for attempt := 0; attempt < 32; attempt++ {
		candidate := filepath.Join(parent, "recreated-"+strconv.Itoa(attempt))
		if err := Mkdir(candidate, 0o755); err != nil {
			t.Fatalf("mkdir recreated: %v", err)
		}
		info, err := os.Stat(candidate)
		if err != nil {
			t.Fatalf("stat recreated: %v", err)
		}
		recreated = candidate
		if os.SameFile(removedInfo, info) {
			break
		}
	}
	if err := os.Chdir(recreated); err != nil {
		t.Fatalf("chdir recreated: %v", err)
	}
	assertGetwdMatchesOS(t, "after removal and recreation")

	// Renaming the current directory keeps its identity and changes its path.
	renamed := filepath.Join(parent, "renamed")
	if err := os.Chdir(original); err != nil {
		t.Fatalf("leave recreated directory: %v", err)
	}
	if _, err := os.Stat(recreated); err != nil {
		t.Fatalf("stat recreated before rename: %v", err)
	}
	ResetGetwdCache()
	if err := os.Chdir(recreated); err != nil {
		t.Fatalf("chdir recreated: %v", err)
	}
	if _, err := Getwd(); err != nil {
		t.Fatalf("Getwd before rename: %v", err)
	}
	if err := os.Chdir(original); err != nil {
		t.Fatalf("leave directory before rename: %v", err)
	}
	if err := Rename(recreated, renamed); err != nil {
		t.Fatalf("rename directory: %v", err)
	}
	if err := os.Chdir(renamed); err != nil {
		t.Fatalf("chdir renamed: %v", err)
	}
	assertGetwdMatchesOS(t, "after rename")
}

func assertGetwdMatchesOS(t *testing.T, when string) {
	t.Helper()
	want, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd %s: %v", when, err)
	}
	got, err := Getwd()
	if err != nil {
		t.Fatalf("Getwd %s: %v", when, err)
	}
	if got != want {
		t.Fatalf("Getwd %s = %q; want %q", when, got, want)
	}
}
