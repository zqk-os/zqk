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

	info, statErr := fileutil.Stat(cas.kindDir)
	if fileutil.IsNotExist(statErr) {
		return res, nil
	}
	if statErr != nil {
		return res, errfmt.Newf("stat CAS kind directory %s", cas.kindDir).Wrap(statErr)
	}
	if !info.IsDir() {
		return res, errfmt.Errorf("CAS kind path is not a directory: %s", cas.kindDir)
	}

	type scanItem struct {
		hash      string
		mtime     int64
		bucketKey string
	}
	best := make(map[string]scanItem)

	scanDir := func(dir, bucketKey string) error {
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
			path := filepath.Join(dir, name)
			data, readErr := fileutil.ReadFile(path)
			if readErr != nil {
				res.CorruptFiles = append(res.CorruptFiles, path)
				continue
			}
			var doc map[string]any
			if unmarshalErr := yaml.Unmarshal(data, &doc); unmarshalErr != nil || doc == nil {
				res.CorruptFiles = append(res.CorruptFiles, path)
				continue
			}
			id, _ := doc["id"].(string)
			id = strings.TrimSpace(id)
			if id == emptyValue {
				res.CorruptFiles = append(res.CorruptFiles, path)
				continue
			}

			actualHash := CalculateSHA256Hash(data)
			res.Hashes[name] = actualHash

			stem := strings.TrimSuffix(name, filepath.Ext(name))
			var mtime int64
			if fi, fiErr := fileutil.Stat(path); fiErr == nil {
				mtime = fi.ModTime().UnixNano()
			}
			prev, ok := best[id]
			if !ok || mtime > prev.mtime || (mtime == prev.mtime && stem > prev.hash) {
				best[id] = scanItem{hash: stem, mtime: mtime, bucketKey: bucketKey}
			}
		}
		return nil
	}

	if err := scanDir(cas.kindDir, ""); err != nil {
		return res, err
	}

	entries, err := fileutil.ReadDir(cas.kindDir)
	if err != nil {
		return res, errfmt.Newf("read CAS kind directory %s", cas.kindDir).Wrap(err)
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		res.BucketCount++
		if err := scanDir(filepath.Join(cas.kindDir, e.Name()), e.Name()); err != nil {
			return res, err
		}
	}

	for id, item := range best {
		res.Mappings[id] = item.hash
		if item.bucketKey != emptyValue {
			res.BucketKeys[id] = item.bucketKey
		}
	}
	res.IndexedCount = len(res.Mappings)

	if !dryRun {
		cas.negativeMisses.Range(func(k, _ any) bool {
			cas.negativeMisses.Delete(k)
			return true
		})
		if err := cas.index.SetMappings(res.Mappings, res.BucketKeys); err != nil {
			return res, errfmt.Newf("write rebuilt CAS index for kind %s", cas.kind).Wrap(err)
		}
		cas.indexPopulated.Store(true)
	}

	if len(res.CorruptFiles) > 0 {
		return res, errfmt.Errorf("corrupt CAS YAML files in %s (%d): %s",
			cas.kindDir, len(res.CorruptFiles), strings.Join(res.CorruptFiles, ", "))
	}
	return res, nil
}
