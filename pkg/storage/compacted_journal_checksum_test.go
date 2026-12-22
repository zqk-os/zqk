package storage

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestReadCompactedChangeJournalArtifactRejectsChecksumMismatch(t *testing.T) {
	artifact := &CompactedChangeJournalArtifact{
		Header: &CompactedJournalHeader{FormatVersion: CompactedChangeJournalFormatVersion},
		Dictionary: &SnapshotDictionary{
			FieldNames: map[int]string{0: "id"},
			Values:     map[int]string{0: "CHA-1"},
			Patterns:   map[int]string{},
		},
		Data: &SnapshotData{Objects: []CompressedObject{{"id": "CHA-1"}}},
	}
	checksum, err := calculateCompactedArtifactChecksum(artifact)
	if err != nil {
		t.Fatal(err)
	}
	artifact.Header.Checksum = checksum
	data, err := yaml.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "compacted.yaml")
	if err := fileutil.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCompactedChangeJournalArtifact(path); err != nil {
		t.Fatalf("valid artifact rejected: %v", err)
	}

	artifact.Header.Checksum = "0000"
	data, err = yaml.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCompactedChangeJournalArtifact(path); err == nil {
		t.Fatal("expected checksum mismatch to be rejected")
	}
}
