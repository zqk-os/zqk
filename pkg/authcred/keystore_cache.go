package authcred

import (
	"maps"
	"path/filepath"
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
const keystoreEntriesDirName = "keystore_entries"

const (
	keystoreStatusRevoked  = "revoked"
	keystoreStatusArchived = "archived"
)

// KeystoreRecord is a parsed keystore YAML retained until the keystore dir mtime changes.
type KeystoreRecord struct {
	FileID string
	KeyID  string
	Entry  map[string]any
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

func (r KeystoreRecord) Revoked() bool {
	if b, _ := r.Entry[objects.FieldKeyRevoked].(bool); b {
		return true
	}
	status, _ := r.Entry[objects.FieldKeyStatus].(string)
	switch strings.ToLower(strings.TrimSpace(status)) {
	case keystoreStatusRevoked, keystoreStatusArchived:
		return true
	default:
		return false
	}
}

// issuedKeystoreDirPath returns .zqk/process/keystore_entries, where object
// storage persists keystore_entry objects created by `zqk keystore issue`.
func issuedKeystoreDirPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, "process", keystoreEntriesDirName)
}

func readKeystoreDir(dir string) ([]KeystoreRecord, bool, error) {
	var out []KeystoreRecord
	err := forEachYAMLFile(dir, func(fileID string, data []byte) {
		if rec, ok := parseKeystoreYAML(fileID, data); ok {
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

// mergeKeystoreRecords combines entries stored by object storage with entries in
// the legacy keystore directory. When the same key ID exists in both, the object
// storage entry is authoritative, so a rotated credential's previous hash left in
// the legacy directory cannot authenticate. A revocation recorded on either copy
// applies to both, so revocation fails closed.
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
			if rec.Revoked() {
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

// keystoreRecords is keyed by project root. Stamp is the keystore YAML dir.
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

// ListKeystoreRecords returns defensively cloned parsed keystore YAML for projectRoot.
func ListKeystoreRecords(projectRoot string) ([]KeystoreRecord, error) {
	trimmedRoot := strings.TrimSpace(projectRoot)
	if trimmedRoot == "" {
		return nil, errfmt.Errorf("project root not available")
	}
	legacyDir := paths.KeystoreDirPath(trimmedRoot)
	issuedDir := issuedKeystoreDirPath(trimmedRoot)
	cached, err := keystoreRecords.Load(trimmedRoot, stampmemo.OfAll(legacyDir, issuedDir), func() ([]KeystoreRecord, error) {
		issued, issuedExists, err := readKeystoreDir(issuedDir)
		if err != nil {
			return nil, err
		}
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
			FileID: rec.FileID,
			KeyID:  rec.KeyID,
			Entry:  maps.Clone(rec.Entry),
		}
	}
	return cloned, nil
}

// InvalidateKeystore drops the parsed keystore snapshot after a write.
func InvalidateKeystore(projectRoot string) {
	keystoreRecords.Delete(strings.TrimSpace(projectRoot))
}
