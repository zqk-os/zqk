package authcred

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCASListingCache_TraversalCloneAndDeterministicWalk(t *testing.T) {
	root := t.TempDir()
	accountsDir := paths.AccountsDirPath(root)
	if err := fileutil.MkdirAll(accountsDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll accounts failed: %v", err)
	}
	indexPath := paths.AccountIndexPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(indexPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll index dir failed: %v", err)
	}

	// Secret outside accountsDir that a traversal hash attempts to read.
	outsideSecret := filepath.Join(filepath.Dir(accountsDir), "outside_secret.yaml")
	if err := fileutil.WriteFile(outsideSecret, []byte("secret: true\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile secret failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(accountsDir, "hash_a.yaml"), []byte("id: ACC-A\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile hash_a failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(accountsDir, "hash_b.yaml"), []byte("id: ACC-B\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile hash_b failed: %v", err)
	}

	indexJSON := `{"mappings":{"ACC-B":"hash_b","ACC-A":"hash_a","ACC-EVIL":"../outside_secret"}}`
	if err := fileutil.WriteFile(indexPath, []byte(indexJSON), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile index failed: %v", err)
	}

	// Traversal hash must be rejected.
	if raw, ok := AccountYAML(root, "ACC-EVIL"); ok || len(raw) > 0 {
		t.Fatalf("expected traversal hash to be blocked, got ok=%v raw=%q", ok, string(raw))
	}

	// Returned slice must be defensively cloned so mutations do not corrupt the cache.
	raw1, ok := AccountYAML(root, "ACC-A")
	if !ok {
		t.Fatal("expected ACC-A to load")
	}
	raw1[0] = 'X'
	raw2, ok := AccountYAML(root, "ACC-A")
	if !ok || !bytes.Equal(raw2, []byte("id: ACC-A\n")) {
		t.Fatalf("expected defensive clone in AccountYAML, got %q", string(raw2))
	}

	// WalkAccountYAML must visit in deterministic sorted order.
	var seen []string
	WalkAccountYAML(root, func(accountID string, _ []byte) bool {
		seen = append(seen, accountID)
		return true
	})
	if !slices.Equal(seen, []string{"ACC-A", "ACC-B"}) {
		t.Fatalf("expected deterministic sorted walk [ACC-A ACC-B], got %v", seen)
	}
}

func TestKeystoreCache_TrimmedKeyAndDefensiveClone(t *testing.T) {
	root := t.TempDir()
	ksDir := paths.KeystoreDirPath(root)
	if err := fileutil.MkdirAll(ksDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll keystore failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(ksDir, "KEY-1.yaml"), []byte("id: KEY-1\naccount_id: ACC-1\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile key failed: %v", err)
	}

	recs1, err := ListKeystoreRecords("  " + root + "  ")
	if err != nil || len(recs1) != 1 {
		t.Fatalf("ListKeystoreRecords failed: recs=%v err=%v", recs1, err)
	}
	recs1[0].Entry["account_id"] = "MUTATED"

	recs2, err := ListKeystoreRecords(root)
	if err != nil || len(recs2) != 1 {
		t.Fatalf("ListKeystoreRecords(2) failed: recs=%v err=%v", recs2, err)
	}
	if recs2[0].AccountID() != "ACC-1" {
		t.Fatalf("expected defensive clone in ListKeystoreRecords, got %q", recs2[0].AccountID())
	}
	InvalidateKeystore(root)
}
