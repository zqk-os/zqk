package detector

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBinaryDetector_GetPath(t *testing.T) {
	t.Parallel()
	// Test when binary is not found in an isolated empty search path
	emptyDir := t.TempDir()
	detector := NewBinaryDetector().WithSearchPaths([]string{emptyDir})
	detector.binaryName = "zqk-migrate-nonexistent-test-binary"
	if _, err := detector.GetPath(); err == nil {
		t.Fatalf("expected error when binary %q is absent from PATH and %s", detector.binaryName, emptyDir)
	}

	// Test with custom search path
	testDir := t.TempDir()
	testBinary := filepath.Join(testDir, "zqk-migrate")

	// Create a dummy binary
	if err := fileutil.WriteFile(testBinary, []byte("#!/bin/sh\necho 'test'"), paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create test binary: %v", err)
	}

	detector = NewBinaryDetector().WithSearchPaths([]string{testDir})
	path, err := detector.GetPath()
	if err != nil {
		t.Fatalf("Expected to find binary, got error: %v", err)
	}
	if path != testBinary {
		t.Errorf("Expected path %s, got %s", testBinary, path)
	}
}

func TestGetBinaryHash(t *testing.T) {
	t.Parallel()
	// Create a test file
	testFile := filepath.Join(t.TempDir(), "test.bin")
	testData := []byte("test data for hashing")
	if err := fileutil.WriteFile(testFile, testData, paths.FilePerm644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	hash1, err := GetBinaryHash(testFile)
	if err != nil {
		t.Fatalf("Failed to calculate hash: %v", err)
	}

	// Calculate again - should be the same
	hash2, err := GetBinaryHash(testFile)
	if err != nil {
		t.Fatalf("Failed to calculate hash: %v", err)
	}

	if hash1 != hash2 {
		t.Errorf("Hash should be deterministic, got %s and %s", hash1, hash2)
	}

	// Modify file - hash should change
	if err := fileutil.WriteFile(testFile, []byte("modified data"), paths.FilePerm644); err != nil {
		t.Fatalf("Failed to modify test file: %v", err)
	}

	hash3, err := GetBinaryHash(testFile)
	if err != nil {
		t.Fatalf("Failed to calculate hash: %v", err)
	}

	if hash1 == hash3 {
		t.Error("Hash should change when file is modified")
	}
}

func TestVerifyBinaryIntegrity(t *testing.T) {
	t.Parallel()
	// Create a test file
	testFile := filepath.Join(t.TempDir(), "test.bin")
	testData := []byte("test data")
	if err := fileutil.WriteFile(testFile, testData, paths.FilePerm644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}

	// Get correct hash
	correctHash, err := GetBinaryHash(testFile)
	if err != nil {
		t.Fatalf("Failed to calculate hash: %v", err)
	}

	// Verify with correct hash - should succeed
	if err := VerifyBinaryIntegrity(testFile, correctHash); err != nil {
		t.Errorf("Verification should succeed with correct hash: %v", err)
	}

	// Verify with wrong hash - should fail
	wrongHash := "0000000000000000000000000000000000000000000000000000000000000000"
	if err := VerifyBinaryIntegrity(testFile, wrongHash); err == nil {
		t.Error("Verification should fail with wrong hash")
	}
}

func TestBinaryDetector_GetVersion(t *testing.T) {
	t.Parallel()
	testDir := t.TempDir()
	mockBin := filepath.Join(testDir, "zqk-migrate")
	if err := fileutil.WriteFile(mockBin, []byte("#!/bin/sh\necho '1.2.3'\n"), paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create mock binary: %v", err)
	}

	detector := NewBinaryDetector().WithSearchPaths([]string{testDir})
	version, err := detector.GetVersion(mockBin)
	if err != nil {
		t.Fatalf("GetVersion(%s) failed: %v", mockBin, err)
	}
	if version != "1.2.3" {
		t.Errorf("Version = %q, want %q", version, "1.2.3")
	}
}

func TestBinaryDetector_IsTrustedSigner(t *testing.T) {
	t.Parallel()
	detector := NewBinaryDetector().WithTrustedSigners([]string{
		"Developer ID Application: ZQK",
		"Developer ID Application: Test",
	})

	tests := []struct {
		name     string
		identity string
		expected bool
	}{
		{
			name:     "Trusted signer",
			identity: "Developer ID Application: ZQK (TEAM_ID)",
			expected: true,
		},
		{
			name:     "Another trusted signer",
			identity: "Developer ID Application: Test (TEAM_ID)",
			expected: true,
		},
		{
			name:     "Untrusted signer",
			identity: "Developer ID Application: Untrusted (TEAM_ID)",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := detector.isTrustedSigner(tt.identity)
			if result != tt.expected {
				t.Errorf("Expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestSupportsMigration(t *testing.T) {
	t.Parallel()
	// This will check if binary is available
	// Result depends on whether binary is installed
	available := SupportsMigration()
	t.Logf("Migration support available: %v", available)
}
