package traversal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	queryIndexGlobalFingerprintKey       = ""
	runtimeDeltaCurrentDir               = "runtime_delta_current"
	queryIndexDirectoryFingerprintPrefix = "dir:"
	streamDeletedPrefix                  = "stream_deleted_"
	streamDeletedSuffix                  = ".jsonl"
	streamRegistryPrefix                 = "stream_registry_"
)

// queryStorageState holds a fingerprint for each kind's stored files and one
// fingerprint for files that cannot be assigned to a kind.
type queryStorageState struct {
	Global string
	Kinds  map[string]string
}

func writeFingerprintf(h hash.Hash, format string, args ...any) {
	if _, err := fmt.Fprintf(h, format, args...); err != nil {
		fileutil.ObserveSwallowedError(err)
	}
}

func (s queryStorageState) combined() string {
	h := sha256.New()
	writeFingerprintf(h, "global:%s\n", s.Global)
	keys := make([]string, 0, len(s.Kinds))
	for kind := range s.Kinds {
		keys = append(keys, kind)
	}
	sort.Strings(keys)
	for _, kind := range keys {
		writeFingerprintf(h, "%s:%s\n", kind, s.Kinds[kind])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// changedKinds returns the kinds whose files differ between two states. ok is
// false when files outside any kind changed, which requires a full rebuild.
func (s queryStorageState) changedKinds(previous queryStorageState) (changed []string, ok bool) {
	if s.Global != previous.Global {
		return nil, false
	}
	seen := make(map[string]struct{})
	for kind := range s.Kinds {
		seen[kind] = struct{}{}
	}
	for kind := range previous.Kinds {
		seen[kind] = struct{}{}
	}
	for kind := range seen {
		if s.Kinds[kind] != previous.Kinds[kind] {
			changed = append(changed, kind)
		}
	}
	sort.Strings(changed)
	return changed, true
}

type kindDirectoryIndex struct {
	byDir map[string]string
}

func newKindDirectoryIndex(kinds []string) kindDirectoryIndex {
	idx := kindDirectoryIndex{byDir: make(map[string]string)}
	for _, kind := range kinds {
		idx.byDir[kind] = kind
		if dir := objects.GetDirectoryFromKind(kind); dir != "" {
			idx.byDir[dir] = kind
		}
	}
	return idx
}

func (k kindDirectoryIndex) kindForName(name string) string {
	if kind, ok := k.byDir[name]; ok {
		return kind
	}
	trimmed := strings.TrimPrefix(name, ".")
	for _, suffix := range []string{".index", ".hashes"} {
		if strings.HasSuffix(trimmed, suffix) {
			base := strings.TrimSuffix(trimmed, suffix)
			if kind, ok := k.byDir[base]; ok {
				return kind
			}
		}
	}
	return ""
}

// queryStorageFingerprint computes per-kind fingerprints of the files that hold
// kernel objects.
func queryStorageFingerprint(projectRoot string, kinds []string) (queryStorageState, error) {
	state := queryStorageState{Kinds: make(map[string]string)}
	if projectRoot == "" {
		return state, fmt.Errorf("query index fingerprint requires a project root")
	}
	dirs := newKindDirectoryIndex(kinds)
	hashes := map[string]hash.Hash{queryIndexGlobalFingerprintKey: sha256.New()}
	writer := func(kind string) hash.Hash {
		h, ok := hashes[kind]
		if !ok {
			h = sha256.New()
			hashes[kind] = h
		}
		return h
	}

	type rootSpec struct {
		path      string
		kindLevel bool
	}
	roots := []rootSpec{
		{path: filepath.Join(projectRoot, paths.ProcessDir), kindLevel: true},
		{path: filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir), kindLevel: true},
		{path: storage.ObjectDraftPlaneRoot(projectRoot), kindLevel: true},
		{path: filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, runtimeDeltaCurrentDir), kindLevel: true},
		{path: filepath.Join(projectRoot, paths.ProjectDataDir, "specs")},
	}
	for _, root := range roots {
		if err := fingerprintAssigned(writer, dirs, projectRoot, root.path, queryIndexGlobalFingerprintKey, root.kindLevel, true); err != nil {
			return state, err
		}
	}
	// The object write-ahead log is touched by storage startup even when it is
	// empty. Only its content can change which objects are visible.
	walPath := filepath.Join(projectRoot, paths.ProjectDataDir, "wal", "object.wal")
	walData, walErr := fileutil.ReadFile(walPath)
	if walErr != nil && !fileutil.IsNotExist(walErr) {
		return state, walErr
	}
	walSum := sha256.Sum256(walData)
	writeFingerprintf(writer(queryIndexGlobalFingerprintKey), "wal:%s\n", hex.EncodeToString(walSum[:]))
	visibilityPath := filepath.Join(projectRoot, paths.ProjectDataDir, "cas_pending_visibility.json")
	if err := fingerprintAssigned(writer, dirs, projectRoot, visibilityPath, queryIndexGlobalFingerprintKey, false, false); err != nil {
		return state, err
	}
	if err := fingerprintStreamState(writer, dirs, projectRoot); err != nil {
		return state, err
	}
	for kind, h := range hashes {
		sum := hex.EncodeToString(h.Sum(nil))
		if kind == queryIndexGlobalFingerprintKey {
			state.Global = sum
			continue
		}
		state.Kinds[kind] = sum
	}
	return state, nil
}

// fingerprintStreamState records stream deletion logs and stream registries,
// which decide which stream objects are listed.
func fingerprintStreamState(writer func(string) hash.Hash, dirs kindDirectoryIndex, projectRoot string) error {
	stateDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir)
	entries, err := fileutil.ReadDir(stateDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		kind := ""
		switch {
		case strings.HasPrefix(name, streamDeletedPrefix) && strings.HasSuffix(name, streamDeletedSuffix):
			kind = strings.TrimSuffix(strings.TrimPrefix(name, streamDeletedPrefix), streamDeletedSuffix)
		case strings.HasPrefix(name, streamRegistryPrefix):
			base := strings.TrimPrefix(name, streamRegistryPrefix)
			if cut := strings.LastIndex(base, "_"); cut > 0 {
				base = base[:cut]
			}
			kind = base
		default:
			continue
		}
		if mapped := dirs.kindForName(kind); mapped != "" {
			kind = mapped
		}
		if err := fingerprintAssigned(writer, dirs, projectRoot, filepath.Join(stateDir, name), kind, false, false); err != nil {
			return err
		}
	}
	return nil
}

func fingerprintAssigned(writer func(string) hash.Hash, dirs kindDirectoryIndex, projectRoot, path, kind string, assignChildren, top bool) error {
	info, err := fileutil.Lstat(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			writeFingerprintf(writer(kind), "missing:%s\n", path)
			return nil
		}
		return err
	}
	rel, relErr := filepath.Rel(projectRoot, path)
	if relErr != nil {
		rel = path
	}
	if !info.IsDir() {
		writeFingerprintf(writer(kind), "file:%s|%d|%d\n", rel, info.Size(), info.ModTime().UnixNano())
		return nil
	}
	entries, err := fileutil.ReadDir(path)
	if err != nil {
		return err
	}
	writeFingerprintf(writer(kind), "dir:%s\n", rel)
	names := make([]string, 0, len(entries))
	byName := make(map[string]fileutil.DirEntry, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
		byName[entry.Name()] = entry
	}
	sort.Strings(names)
	for _, name := range names {
		child := filepath.Join(path, name)
		childKind, childAssign := classifyChildFingerprint(dirs, name, byName[name].IsDir(), assignChildren, top, kind)
		if err := fingerprintAssigned(writer, dirs, projectRoot, child, childKind, childAssign, false); err != nil {
			return err
		}
	}
	return nil
}

func classifyChildFingerprint(dirs kindDirectoryIndex, name string, isDir, assignChildren, top bool, parentKind string) (string, bool) {
	if !assignChildren {
		return parentKind, false
	}
	if assigned := dirs.kindForName(name); assigned != "" {
		return assigned, false
	}
	if top && isDir && name == "process" {
		return parentKind, true
	}
	if isDir {
		// A directory that belongs to a kind outside the requested set is
		// tracked under its own name, so its changes do not invalidate
		// indexes that do not contain that kind.
		return queryIndexDirectoryFingerprintPrefix + name, false
	}
	return parentKind, false
}

// QueryStorageFingerprint summarizes the metadata of the files that hold kernel
// objects, so a saved query index can detect changes.
func QueryStorageFingerprint(projectRoot string) (string, error) {
	state, err := queryStorageFingerprint(projectRoot, nil)
	if err != nil {
		return "", err
	}
	return state.combined(), nil
}
