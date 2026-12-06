package git

import (
	"context"
	"path/filepath"
	"testing"
)

func TestClone_BlocksFlagInjectionAndControlChars(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "dest")

	cases := []struct {
		name     string
		cloneURL string
		destDir  string
		opts     CloneOptions
	}{
		{name: "upload-pack flag injection in URL", cloneURL: "--upload-pack=touch /tmp/pwned", destDir: dest},
		{name: "leading dash in destDir", cloneURL: "https://example.com/repo.git", destDir: "--template=/tmp/evil"},
		{name: "leading dash in branch", cloneURL: "https://example.com/repo.git", destDir: dest, opts: CloneOptions{Branch: "--upload-pack=evil"}},
		{name: "blank clone URL", cloneURL: "   ", destDir: dest},
		{name: "blank destDir", cloneURL: "https://example.com/repo.git", destDir: "  "},
		{name: "newline control char in URL", cloneURL: "https://example.com/repo.git\n--evil", destDir: dest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := Clone(context.Background(), tc.cloneURL, tc.destDir, tc.opts); err == nil {
				t.Fatalf("expected Clone to reject %s", tc.name)
			}
		})
	}

	// Nil context must not panic (fails cleanly on invalid URL token).
	if err := Clone(nil, "--upload-pack=evil", dest); err == nil { //nolint:staticcheck // intentional nil-context safety test
		t.Fatal("expected Clone with nil ctx and flag-injection URL to fail closed")
	}
}

func TestFacade_BranchFlagInjectionAndNilGuards(t *testing.T) {
	f := NewFacade(t.TempDir())

	for _, bad := range []string{"", "   ", "-b", "--orphan", "--track=origin/main", "main\n--evil"} {
		if f.BranchExists(bad) {
			t.Fatalf("BranchExists(%q) should return false", bad)
		}
		if _, err := f.CreateBranch(bad); err == nil {
			t.Fatalf("CreateBranch(%q) should fail closed", bad)
		}
		if _, err := f.CheckoutBranch(bad); err == nil {
			t.Fatalf("CheckoutBranch(%q) should fail closed", bad)
		}
		if _, err := f.CommitsAheadOneline(bad); err == nil {
			t.Fatalf("CommitsAheadOneline(%q) should fail closed", bad)
		}
	}

	var nilFacade *Facade
	if nilFacade.BranchExists("main") {
		t.Fatal("expected nilFacade.BranchExists to return false")
	}
	if _, err := nilFacade.CreateBranch("main"); err == nil {
		t.Fatal("expected error from nilFacade.CreateBranch")
	}
	if _, err := nilFacade.CheckoutBranch("main"); err == nil {
		t.Fatal("expected error from nilFacade.CheckoutBranch")
	}
	if _, err := nilFacade.CommitsAheadOneline("main"); err == nil {
		t.Fatal("expected error from nilFacade.CommitsAheadOneline")
	}
}
