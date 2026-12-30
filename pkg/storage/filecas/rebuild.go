package filecas

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// RebuildIndexResult summarizes a CAS index rebuild from on-disk CAS YAML files.
type RebuildIndexResult struct {
	Kind         string            `json:"kind"`
	KindDir      string            `json:"kind_dir"`
	DryRun       bool              `json:"dry_run"`
	FilesScanned int               `json:"files_scanned"`
	IndexedCount int               `json:"indexed_count"`
	BucketCount  int               `json:"bucket_count"`
	Mappings     map[string]string `json:"mappings,omitempty"`
	BucketKeys   map[string]string `json:"bucket_keys,omitempty"`
	Hashes       map[string]string `json:"hashes,omitempty"`
	CorruptFiles []string          `json:"corrupt_files,omitempty"`
}

// rebuildScanItem tracks the winning CAS file candidate for an object ID during index rebuild.
type rebuildScanItem struct {
	hash      string
	mtime     int64
	bucketKey string
}

// RebuildIndexFromDisk scans kindDir (and direct bucket subdirectories) for CAS
// hash-named YAML files (<64-hex>.yaml), validates their YAML and id field, and
// rebuilds .<kind>.index from disk without touching any object YAML or running init.
//
// When corrupt CAS YAML files are encountered, valid objects are still indexed
// (unless dryRun is true), and an error is returned listing the corrupt files.
func (cas *ContentAddressableStorage) RebuildIndexFromDisk(dryRun bool) (*RebuildIndexResult, error) {
	if cas == nil || cas.index == nil || cas.kindDir == emptyValue {
		return nil, errfmt.Errorf("CAS storage or kind directory is not initialized")
	}

	res := &RebuildIndexResult{
		Kind:       cas.kind,
		KindDir:    cas.kindDir,
		DryRun:     dryRun,
		Mappings:   make(map[string]string),
		BucketKeys: make(map[string]string),
		Hashes:     make(map[string]string),
	}

	exists, err := validateRebuildKindDir(cas.kindDir)
	if err != nil {
		return res, err
	}
	if !exists {
		return res, nil
	}

	best := make(map[string]rebuildScanItem)
	if err := scanRebuildDir(cas.kindDir, "", res, best); err != nil {
		return res, err
	}
	if err := scanRebuildBuckets(cas.kindDir, res, best); err != nil {
		return res, err
	}

	populateRebuildResult(res, best)
	if !dryRun {
		if err := cas.applyRebuiltIndex(res); err != nil {
			return res, err
		}
	}

	if len(res.CorruptFiles) > 0 {
		return res, errfmt.Errorf("corrupt CAS YAML files in %s (%d): %s",
			cas.kindDir, len(res.CorruptFiles), strings.Join(res.CorruptFiles, ", "))
	}
	return res, nil
}

// validateRebuildKindDir verifies that kindDir exists and is a directory.
func validateRebuildKindDir(kindDir string) (bool, error) {
	info, statErr := fileutil.Stat(kindDir)
	if fileutil.IsNotExist(statErr) {
		return false, nil
	}
	if statErr != nil {
		return false, errfmt.Newf("stat CAS kind directory %s", kindDir).Wrap(statErr)
	}
	if !info.IsDir() {
		return false, errfmt.Errorf("CAS kind path is not a directory: %s", kindDir)
	}
	return true, nil
}

// scanRebuildBuckets scans all non-hidden bucket subdirectories under kindDir.
func scanRebuildBuckets(kindDir string, res *RebuildIndexResult, best map[string]rebuildScanItem) error {
	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return errfmt.Newf("read CAS kind directory %s", kindDir).Wrap(err)
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		res.BucketCount++
		if err := scanRebuildDir(filepath.Join(kindDir, e.Name()), e.Name(), res, best); err != nil {
			return err
		}
	}
	return nil
}

// scanRebuildDir scans a single CAS directory for hash-named YAML files and records valid candidates.
func scanRebuildDir(dir, bucketKey string, res *RebuildIndexResult, best map[string]rebuildScanItem) error {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return errfmt.Newf("read CAS directory %s", dir).Wrap(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !CasHashFilenameRe.MatchString(name) {
			continue
		}
		res.FilesScanned++
		processRebuildFile(filepath.Join(dir, name), name, bucketKey, res, best)
	}
	return nil
}

// processRebuildFile validates one CAS YAML file, records its hash, and updates the winning candidate for its ID.
func processRebuildFile(path, name, bucketKey string, res *RebuildIndexResult, best map[string]rebuildScanItem) {
	data, readErr := fileutil.ReadFile(path)
	if readErr != nil {
		res.CorruptFiles = append(res.CorruptFiles, path)
		return
	}
	var doc map[string]any
	if unmarshalErr := yaml.Unmarshal(data, &doc); unmarshalErr != nil || doc == nil {
		res.CorruptFiles = append(res.CorruptFiles, path)
		return
	}
	id, _ := doc["id"].(string)
	id = strings.TrimSpace(id)
	if id == emptyValue {
		res.CorruptFiles = append(res.CorruptFiles, path)
		return
	}

	res.Hashes[name] = CalculateSHA256Hash(data)
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	var mtime int64
	if fi, fiErr := fileutil.Stat(path); fiErr == nil {
		mtime = fi.ModTime().UnixNano()
	}
	prev, ok := best[id]
	if !ok || mtime > prev.mtime || (mtime == prev.mtime && stem > prev.hash) {
		best[id] = rebuildScanItem{hash: stem, mtime: mtime, bucketKey: bucketKey}
	}
}

// populateRebuildResult copies the winning object-to-hash mappings into res.
func populateRebuildResult(res *RebuildIndexResult, best map[string]rebuildScanItem) {
	for id, item := range best {
		res.Mappings[id] = item.hash
		if item.bucketKey != emptyValue {
			res.BucketKeys[id] = item.bucketKey
		}
	}
	res.IndexedCount = len(res.Mappings)
}

// applyRebuiltIndex clears negative-lookup caches and persists the rebuilt mappings to the index.
func (cas *ContentAddressableStorage) applyRebuiltIndex(res *RebuildIndexResult) error {
	cas.negativeMisses.Range(func(k, _ any) bool {
		cas.negativeMisses.Delete(k)
		return true
	})
	if err := cas.index.SetMappings(res.Mappings, res.BucketKeys); err != nil {
		return errfmt.Newf("write rebuilt CAS index for kind %s", cas.kind).Wrap(err)
	}
	cas.indexPopulated.Store(true)
	return nil
}
