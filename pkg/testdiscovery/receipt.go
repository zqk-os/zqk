package testdiscovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const passReceiptCacheFileName = "test_impact_receipts.json"

// PassReceipt records a content-addressed successful verification for a package.
type PassReceipt struct {
	Package     string    `json:"package"`
	ContentHash string    `json:"content_hash"`
	PassedAt    time.Time `json:"passed_at"`
}

type passReceiptFile struct {
	Receipts map[string]PassReceipt `json:"receipts"`
}

// PassReceiptCache is a fail-safe content-addressed store of passing package receipts.
// Corrupt or missing cache files never cause a skip (fail open to re-run).
type PassReceiptCache struct {
	mu       sync.RWMutex
	path     string
	receipts map[string]PassReceipt
	dirty    bool
}

// DefaultPassReceiptCachePath returns the project-local receipt cache path.
func DefaultPassReceiptCachePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, passReceiptCacheFileName)
}

// LoadPassReceiptCache loads receipts from path. Empty path uses an in-memory cache.
// Unreadable or corrupt files yield an empty cache (fail open).
func LoadPassReceiptCache(path string) *PassReceiptCache {
	c := &PassReceiptCache{
		path:     path,
		receipts: make(map[string]PassReceipt),
	}
	if path == "" {
		return c
	}
	data, err := fileutil.ReadFile(filepath.Clean(path)) // #nosec G304
	if err != nil {
		return c
	}
	var file passReceiptFile
	if err := json.Unmarshal(data, &file); err != nil || file.Receipts == nil {
		return c
	}
	c.receipts = file.Receipts
	return c
}

// HasPassingReceipt reports whether packageID has a recorded pass for contentHash.
func (c *PassReceiptCache) HasPassingReceipt(packageID, contentHash string) bool {
	if c == nil {
		return false
	}
	packageID = filepath.ToSlash(strings.TrimSpace(packageID))
	contentHash = strings.TrimSpace(contentHash)
	if packageID == "" || contentHash == "" {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	rec, ok := c.receipts[packageID]
	if !ok {
		return false
	}
	return rec.ContentHash == contentHash
}

// RecordPass stores a passing receipt for packageID at the given content hash.
func (c *PassReceiptCache) RecordPass(packageID, contentHash string, passedAt time.Time) error {
	if c == nil {
		return errfmt.Errorf("pass receipt cache is nil")
	}
	packageID = filepath.ToSlash(strings.TrimSpace(packageID))
	contentHash = strings.TrimSpace(contentHash)
	if packageID == "" {
		return errfmt.Errorf("package id is required")
	}
	if contentHash == "" {
		return errfmt.Errorf("content hash is required")
	}
	if passedAt.IsZero() {
		passedAt = time.Now().UTC()
	} else {
		passedAt = passedAt.UTC()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.receipts[packageID] = PassReceipt{
		Package:     packageID,
		ContentHash: contentHash,
		PassedAt:    passedAt,
	}
	c.dirty = true
	return nil
}

// Save persists the receipt map atomically. No-op for in-memory (empty path) caches.
func (c *PassReceiptCache) Save() error {
	if c == nil {
		return errfmt.Errorf("pass receipt cache is nil")
	}
	return concurrency.WithLocked(&c.mu, func() error {
		if !c.dirty || c.path == "" {
			return nil
		}
		if err := fileutil.MkdirAll(filepath.Dir(c.path), paths.DirPerm750); err != nil {
			return errfmt.Newf("failed creating receipt cache directory").Wrap(err)
		}
		payload := passReceiptFile{Receipts: c.receipts}
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return errfmt.Newf("failed marshaling receipt cache").Wrap(err)
		}
		if err := fileutil.WriteFileAtomic(c.path, data, paths.FilePerm600); err != nil {
			return errfmt.Newf("failed writing receipt cache").Wrap(err)
		}
		c.dirty = false
		return nil
	})
}

// HashPackageContents returns a stable SHA-256 over sorted relative file paths and
// file contents under the package directory. Missing directories hash as empty.
func HashPackageContents(projectRoot, packageID string) (string, error) {
	root := filepath.Clean(strings.TrimSpace(projectRoot))
	packageID = filepath.ToSlash(strings.TrimSpace(packageID))
	if root == "" {
		return "", errfmt.Errorf("project root is required")
	}
	if packageID == "" || packageID == "." {
		return "", errfmt.Errorf("package id is required")
	}

	pkgAbs := filepath.Join(root, filepath.FromSlash(packageID))
	h := sha256.New()
	if err := writeHashParts(h, []byte(packageID), []byte{0}); err != nil {
		return "", errfmt.Newf("failed hashing package id %s", packageID).Wrap(err)
	}

	info, err := fileutil.Stat(pkgAbs)
	if err != nil || info == nil || !info.IsDir() {
		logging.LogSwallowedError(err)
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	var relFiles []string
	walkErr := filepath.Walk(pkgAbs, func(path string, fi fileutil.FileInfo, walkErr error) error {
		if walkErr != nil {
			logging.LogSwallowedError(walkErr)
			return nil
		}
		if fi == nil {
			return nil
		}
		if fi.IsDir() {
			name := fi.Name()
			if name == ".git" || name == "node_modules" || name == "vendor" || name == paths.ProjectDataDir {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			logging.LogSwallowedError(relErr)
			return nil
		}
		relFiles = append(relFiles, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		return "", errfmt.Newf("failed walking package %s", packageID).Wrap(walkErr)
	}
	slices.Sort(relFiles)
	for _, rel := range relFiles {
		content, readErr := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if readErr != nil {
			continue
		}
		if err := writeHashParts(h, []byte(rel), []byte{0}, content, []byte{0}); err != nil {
			return "", errfmt.Newf("failed hashing package file %s", rel).Wrap(err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeHashParts(h hash.Hash, parts ...[]byte) error {
	for _, part := range parts {
		if _, err := h.Write(part); err != nil {
			return err
		}
	}
	return nil
}

// RunSelection is the set of packages to execute versus skip via receipt hits.
type RunSelection struct {
	ToRun         []string
	SkippedCached []string
	PackageHashes map[string]string
}

// SelectPackagesToRun filters impacted packages through the receipt cache.
// When force is true, all packages are selected for execution.
func SelectPackagesToRun(projectRoot string, packages []string, cache *PassReceiptCache, force bool) (*RunSelection, error) {
	sel := &RunSelection{
		PackageHashes: make(map[string]string),
	}
	seen := make(map[string]struct{})
	for _, pkg := range packages {
		pkg = filepath.ToSlash(strings.TrimSpace(pkg))
		if pkg == "" || pkg == "." {
			continue
		}
		if _, ok := seen[pkg]; ok {
			continue
		}
		seen[pkg] = struct{}{}

		if pkg == DefaultFailOpenPackage {
			// Fail-open suite pattern is never receipt-skipped.
			sel.ToRun = append(sel.ToRun, pkg)
			continue
		}

		hash, err := HashPackageContents(projectRoot, pkg)
		if err != nil {
			return nil, err
		}
		sel.PackageHashes[pkg] = hash

		if !force && cache != nil && cache.HasPassingReceipt(pkg, hash) {
			sel.SkippedCached = append(sel.SkippedCached, pkg)
			continue
		}
		sel.ToRun = append(sel.ToRun, pkg)
	}
	slices.Sort(sel.ToRun)
	slices.Sort(sel.SkippedCached)
	return sel, nil
}
