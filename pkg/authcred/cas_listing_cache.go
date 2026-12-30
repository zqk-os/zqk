package authcred

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

type listingFile struct {
	hash      string
	yamlStamp stampmemo.Stamp
	raw       []byte
}

type listingValue struct {
	mu       sync.Mutex
	mappings map[string]string
	files    map[string]listingFile
}

// listingIndexes is keyed by listing-index path. Stamp is that file.
var listingIndexes stampmemo.Table[*listingValue]

type listingIndexFile struct {
	Mappings map[string]string `json:"mappings"`
}

var errListingIndex = errors.New("listing index missing or invalid")

func loadListingIndex(indexPath string) (*listingValue, error) {
	data, err := fileutil.ReadFile(indexPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return scanListingIndexDir(filepath.Dir(indexPath))
		}
		return nil, err
	}
	var idx listingIndexFile
	if json.Unmarshal(data, &idx) != nil || idx.Mappings == nil {
		return nil, errListingIndex
	}
	return &listingValue{
		mappings: idx.Mappings,
		files:    make(map[string]listingFile, len(idx.Mappings)),
	}, nil
}

func scanListingIndexDir(kindDir string) (*listingValue, error) {
	entries, err := fileutil.ReadDir(kindDir)
	if err != nil {
		return nil, err
	}
	mappings := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, paths.YAMLExtension) || strings.HasPrefix(name, ".") {
			continue
		}
		stem := strings.TrimSuffix(name, paths.YAMLExtension)
		if len(stem) != 64 {
			continue
		}
		raw, readErr := fileutil.ReadFile(filepath.Join(kindDir, name))
		if readErr != nil {
			continue
		}
		var doc struct {
			ID string `yaml:"id"`
		}
		if yaml.Unmarshal(raw, &doc) != nil {
			continue
		}
		id := strings.TrimSpace(doc.ID)
		if id != "" {
			mappings[id] = stem
		}
	}
	if len(mappings) == 0 {
		return nil, errListingIndex
	}
	return &listingValue{
		mappings: mappings,
		files:    make(map[string]listingFile, len(mappings)),
	}, nil
}

func listingFor(projectRoot, indexPath string) *listingValue {
	stamp := stampmemo.Of(indexPath)
	if stamp == 0 {
		stamp = stampmemo.Of(filepath.Dir(indexPath))
	}
	v, err := listingIndexes.Load(projectRoot+"\x00"+indexPath, stamp, func() (*listingValue, error) {
		return loadListingIndex(indexPath)
	})
	if err != nil {
		return nil
	}
	return v
}

func casMappings(projectRoot, indexPath string) map[string]string {
	if projectRoot == "" || indexPath == "" {
		return nil
	}
	s := listingFor(projectRoot, indexPath)
	if s == nil {
		return nil
	}
	return concurrency.WithLocked(&s.mu, func() map[string]string {
		return maps.Clone(s.mappings)
	})
}

func lookupStateMapping(projectRoot, objectID, indexPath string) (*listingValue, string, bool) {
	objectID = strings.TrimSpace(objectID)
	if projectRoot == "" || objectID == "" || indexPath == "" {
		return nil, "", false
	}
	s := listingFor(projectRoot, indexPath)
	if s == nil {
		return nil, "", false
	}
	s.mu.Lock()
	hash, ok := s.mappings[objectID]
	if !ok || strings.TrimSpace(hash) == "" {
		s.mu.Unlock()
		return nil, "", false
	}
	return s, hash, true
}

func casHash(projectRoot, objectID, indexPath string) (string, bool) {
	s, hash, ok := lookupStateMapping(projectRoot, objectID, indexPath)
	if !ok {
		return "", false
	}
	s.mu.Unlock()
	return hash, true
}

func casYAML(projectRoot, objectID, indexPath, kindDir string) ([]byte, bool) {
	if kindDir == "" {
		return nil, false
	}
	s, hash, ok := lookupStateMapping(projectRoot, objectID, indexPath)
	if !ok {
		return nil, false
	}
	defer s.mu.Unlock()

	yamlPath, err := safepath.JoinUnderRoot(kindDir, hash+paths.YAMLExtension)
	if err != nil {
		delete(s.files, objectID)
		return nil, false
	}
	yamlStamp := stampmemo.Of(yamlPath)
	if yamlStamp == 0 {
		delete(s.files, objectID)
		return nil, false
	}
	if hit, ok := s.files[objectID]; ok && hit.hash == hash && hit.yamlStamp == yamlStamp {
		return bytes.Clone(hit.raw), true
	}
	raw, err := fileutil.ReadFile(yamlPath)
	if err != nil {
		delete(s.files, objectID)
		return nil, false
	}
	s.files[objectID] = listingFile{hash: hash, yamlStamp: yamlStamp, raw: raw}
	return bytes.Clone(raw), true
}

// AccountYAML returns cached CAS bytes for an ACC-* id.
func AccountYAML(projectRoot, accountID string) ([]byte, bool) {
	accountID = strings.TrimSpace(accountID)
	if projectRoot == "" || accountID == "" {
		return nil, false
	}
	return casYAML(projectRoot, accountID, paths.AccountIndexPath(projectRoot), paths.AccountsDirPath(projectRoot))
}

// WalkAccountYAML calls fn for each ACC-* mapping in deterministic sorted order until fn returns false.
func WalkAccountYAML(projectRoot string, fn func(accountID string, raw []byte) bool) {
	if projectRoot == "" || fn == nil {
		return
	}
	indexPath := paths.AccountIndexPath(projectRoot)
	dir := paths.AccountsDirPath(projectRoot)
	mappings := casMappings(projectRoot, indexPath)
	ids := make([]string, 0, len(mappings))
	for id := range mappings {
		if strings.HasPrefix(id, "ACC-") {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		raw, ok := casYAML(projectRoot, id, indexPath, dir)
		if !ok {
			continue
		}
		if !fn(id, raw) {
			return
		}
	}
}
