package authcred

import (
	"encoding/json"
	"hash/fnv"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// keystoreEntriesDirName is the directory object storage uses for keystore_entry
// objects. `zqk keystore issue` writes issued seat API keys there, while older
// layouts and fixtures use .zqk/process/keystore.
const (
	keystoreEntriesDirName = "keystore_entries"
	keystoreEntryIndexFile = ".keystore_entry.index"
)

const (
	keystoreStatusRevoked  = "revoked"
	keystoreStatusArchived = "archived"
)

// KeystoreRecord is a parsed keystore YAML retained until either keystore dir or entry changes.
type KeystoreRecord struct {
	FileID   string
	FilePath string
	KeyID    string
	Entry    map[string]any
}

func (r KeystoreRecord) KeyType() string {
	s, _ := r.Entry[objects.FieldKeyKeyType].(string)
	return s
}

func (r KeystoreRecord) AccountID() string {
	s, _ := r.Entry[objects.FieldKeyAccountID].(string)
	return s
}

func (r KeystoreRecord) CredentialHash() string {
	s, _ := r.Entry[objects.FieldKeyCredentialHash].(string)
	return s
}

func (r KeystoreRecord) Status() string {
	s, _ := r.Entry[objects.FieldKeyStatus].(string)
	return strings.TrimSpace(s)
}

func (r KeystoreRecord) Revoked() bool {
	if b, _ := r.Entry[objects.FieldKeyRevoked].(bool); b {
		return true
	}
	switch strings.ToLower(r.Status()) {
	case keystoreStatusRevoked, keystoreStatusArchived:
		return true
	default:
		return false
	}
}

// IsActive reports whether the keystore entry is eligible for authentication.
// Revoked entries and entries with any non-empty status other than "active" fail closed.
func (r KeystoreRecord) IsActive() bool {
	if r.Revoked() {
		return false
	}
	status := strings.ToLower(r.Status())
	return status == "" || status == objects.ObjectStatusActive
}

// KeystoreEntriesDirPath returns .zqk/process/keystore_entries, where canonical
// CAS object storage persists keystore_entry objects created by `zqk keystore issue`.
func KeystoreEntriesDirPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, "process", keystoreEntriesDirName)
}

// issuedKeystoreDirPath returns .zqk/process/keystore_entries.
func issuedKeystoreDirPath(projectRoot string) string {
	return KeystoreEntriesDirPath(projectRoot)
}

func readKeystoreDir(dir string) ([]KeystoreRecord, bool, error) {
	var out []KeystoreRecord
	err := stampmemo.WalkYAML(dir, func(fileID, path string, data []byte) {
		if rec, ok := parseKeystoreYAML(fileID, data); ok {
			rec.FilePath = path
			out = append(out, rec)
		}
	})
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return out, true, nil
}

func readKeystoreIndexMappings(dir string) map[string]string {
	data, err := fileutil.ReadFile(filepath.Join(dir, keystoreEntryIndexFile))
	if err != nil {
		return nil
	}
	var idx listingIndexFile
	if json.Unmarshal(data, &idx) != nil || len(idx.Mappings) == 0 {
		return nil
	}
	return idx.Mappings
}

// dedupeIssuedKeystoreRecords collapses multiple blobs for the same KeyID within
// keystore_entries/. When the CAS listing index names a live hash for a KeyID,
// that indexed blob is authoritative over unindexed orphan blobs. Otherwise,
// duplicate entries fail closed if any copy is revoked or inactive.
func dedupeIssuedKeystoreRecords(issued []KeystoreRecord, indexMappings map[string]string) []KeystoreRecord {
	if len(issued) <= 1 {
		return issued
	}
	indexed := make(map[string]KeystoreRecord, len(indexMappings))
	for _, rec := range issued {
		if liveHash, ok := indexMappings[rec.KeyID]; ok && strings.TrimSpace(liveHash) == rec.FileID {
			indexed[rec.KeyID] = rec
		}
	}
	posByID := make(map[string]int, len(issued))
	out := make([]KeystoreRecord, 0, len(issued))
	for _, rec := range issued {
		if liveRec, hasIndexed := indexed[rec.KeyID]; hasIndexed {
			if _, seen := posByID[rec.KeyID]; !seen {
				posByID[rec.KeyID] = len(out)
				out = append(out, liveRec)
			}
			continue
		}
		if idx, seen := posByID[rec.KeyID]; seen {
			if !rec.IsActive() {
				entry := maps.Clone(out[idx].Entry)
				entry[objects.FieldKeyRevoked] = true
				out[idx].Entry = entry
			}
			continue
		}
		posByID[rec.KeyID] = len(out)
		out = append(out, rec)
	}
	return out
}

// mergeKeystoreRecords combines entries stored by object storage with entries in
// the legacy keystore directory. When the same key ID exists in both, the object
// storage entry is authoritative, so a rotated credential's previous hash left in
// the legacy directory cannot authenticate. A revocation or inactive status recorded
// on either copy applies to both, so revocation fails closed.
func mergeKeystoreRecords(issued, legacy []KeystoreRecord) []KeystoreRecord {
	issuedIDs := make(map[string]struct{}, len(issued))
	for _, rec := range issued {
		issuedIDs[rec.KeyID] = struct{}{}
	}
	legacyRevoked := make(map[string]struct{})
	out := make([]KeystoreRecord, 0, len(issued))
	out = append(out, issued...)
	for _, rec := range legacy {
		if _, dup := issuedIDs[rec.KeyID]; dup {
			if !rec.IsActive() {
				legacyRevoked[rec.KeyID] = struct{}{}
			}
			continue
		}
		out = append(out, rec)
	}
	for i := range out {
		if _, revoked := legacyRevoked[out[i].KeyID]; revoked {
			entry := maps.Clone(out[i].Entry)
			entry[objects.FieldKeyRevoked] = true
			out[i].Entry = entry
		}
	}
	return out
}

func (r KeystoreRecord) ExpiresAt() string {
	switch v := r.Entry[objects.FieldKeyExpiresAt].(type) {
	case string:
		return v
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	default:
		return ""
	}
}

// keystoreRecords is keyed by project root. Stamp covers both keystore dirs and their YAML entries.
var keystoreRecords stampmemo.Table[[]KeystoreRecord]

func parseKeystoreYAML(fileID string, data []byte) (KeystoreRecord, bool) {
	var entry map[string]any
	if yaml.Unmarshal(data, &entry) != nil {
		return KeystoreRecord{}, false
	}
	keyID, _ := entry[objects.FieldKeyID].(string)
	if keyID == "" {
		keyID = fileID
	}
	return KeystoreRecord{FileID: fileID, KeyID: keyID, Entry: entry}, true
}

func appendKeystoreDirStamp(buf []byte, dir string) []byte {
	buf = append(buf, dir...)
	buf = append(buf, 0)
	info, err := fileutil.Stat(dir)
	if err != nil {
		return append(buf, 'M', 0)
	}
	buf = append(buf, 'D')
	buf = strconv.AppendInt(buf, info.ModTime().UnixNano(), 10)
	buf = append(buf, 0)

	entries, readErr := fileutil.ReadDir(dir)
	if readErr != nil {
		return append(buf, 'E', 0)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			continue
		}
		isYAML := strings.HasSuffix(name, paths.YAMLExtension) && !strings.HasPrefix(name, ".")
		if !isYAML && name != keystoreEntryIndexFile {
			continue
		}
		buf = append(buf, name...)
		buf = append(buf, ':')
		fi, infoErr := e.Info()
		if infoErr != nil {
			buf = append(buf, '?', 0)
			continue
		}
		buf = strconv.AppendInt(buf, fi.Size(), 10)
		buf = append(buf, ':')
		buf = strconv.AppendInt(buf, fi.ModTime().UnixNano(), 10)
		buf = append(buf, 0)
	}
	return buf
}

// keystoreDirsStamp computes a combined cache-invalidation stamp over both the
// canonical CAS keystore_entries/ directory and the legacy keystore/ directory,
// including per-file sizes, mtimes, and the CAS index file so in-place revocations,
// creations, and deletions in either directory invalidate immediately.
func keystoreDirsStamp(dirs ...string) stampmemo.Stamp {
	buf := make([]byte, 0, 256)
	seen := make(map[string]struct{}, len(dirs))
	for _, d := range dirs {
		clean := filepath.Clean(d)
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		buf = appendKeystoreDirStamp(buf, clean)
	}
	h := fnv.New64a()
	if _, err := h.Write(buf); err != nil {
		return 0
	}
	// Shift down to 63 bits so uint64 -> int64 conversion is strictly non-negative and overflow-free.
	return stampmemo.Stamp(h.Sum64() >> 1)
}

// ListKeystoreRecords returns defensively cloned parsed keystore YAML for projectRoot.
func ListKeystoreRecords(projectRoot string) ([]KeystoreRecord, error) {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot == "" {
		return nil, errfmt.Errorf("project root not available")
	}
	legacyDir := paths.KeystoreDirPath(trimmedRoot)
	issuedDir := issuedKeystoreDirPath(trimmedRoot)
	stamp := keystoreDirsStamp(issuedDir, legacyDir)
	cached, err := keystoreRecords.Load(trimmedRoot, stamp, func() ([]KeystoreRecord, error) {
		issued, issuedExists, err := readKeystoreDir(issuedDir)
		if err != nil {
			return nil, err
		}
		issued = dedupeIssuedKeystoreRecords(issued, readKeystoreIndexMappings(issuedDir))
		if filepath.Clean(legacyDir) == filepath.Clean(issuedDir) {
			if !issuedExists {
				return nil, errfmt.Errorf("keystore directory %s does not exist", issuedDir)
			}
			return issued, nil
		}
		legacy, legacyExists, err := readKeystoreDir(legacyDir)
		if err != nil {
			return nil, err
		}
		if !issuedExists && !legacyExists {
			return nil, errfmt.Errorf("keystore directory %s does not exist", legacyDir)
		}
		return mergeKeystoreRecords(issued, legacy), nil
	})
	if err != nil {
		return nil, err
	}
	cloned := make([]KeystoreRecord, len(cached))
	for i, rec := range cached {
		cloned[i] = KeystoreRecord{
			FileID:   rec.FileID,
			FilePath: rec.FilePath,
			KeyID:    rec.KeyID,
			Entry:    maps.Clone(rec.Entry),
		}
	}
	return cloned, nil
}

// InvalidateKeystore drops the parsed keystore snapshot after a write.
func InvalidateKeystore(projectRoot string) {
	keystoreRecords.Delete(strings.TrimSpace(projectRoot))
}
