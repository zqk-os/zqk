// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPublicPayloadChecker_NilReceiver(t *testing.T) {
	var c *PublicPayloadChecker
	if got := c.Options(); got.ReleaseDir != "" || got.Version != "" {
		t.Fatalf("expected zero options from nil checker, got %+v", got)
	}
	if _, err := c.Verify(); err == nil {
		t.Fatal("expected error from nil PublicPayloadChecker.Verify")
	}
}

func TestIsInsecureArchivePath_BackslashAndDriveLetters(t *testing.T) {
	bad := []string{
		"/etc/passwd",
		`\etc\passwd`,
		`..\evil`,
		`a\..\..\evil`,
		`C:\Windows\System32\cmd.exe`,
		`c:relative.txt`,
		`sub/../../escape`,
		`..`,
	}
	for _, p := range bad {
		if !isInsecureArchivePath(p) {
			t.Errorf("expected %q to be rejected as insecure archive path", p)
		}
	}

	good := []string{
		"zqk",
		"bin/zqk",
		"LICENSE",
		"docs/v1..2.md",
	}
	for _, p := range good {
		if isInsecureArchivePath(p) {
			t.Errorf("expected %q to be accepted as safe archive path", p)
		}
	}
}

func TestVerifyTarGzContents_RejectsHardlinkEscapeAndBackslash(t *testing.T) {
	writeTarGz := func(t *testing.T, headers []*tar.Header) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "test.tar.gz")
		f, err := fileutil.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, paths.FilePerm600)
		if err != nil {
			t.Fatalf("create tar.gz: %v", err)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for _, h := range headers {
			if err := tw.WriteHeader(h); err != nil {
				t.Fatalf("write tar header: %v", err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatalf("close tar: %v", err)
		}
		if err := gz.Close(); err != nil {
			t.Fatalf("close gzip: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close file: %v", err)
		}
		return p
	}

	t.Run("hardlink_absolute", func(t *testing.T) {
		p := writeTarGz(t, []*tar.Header{
			{Name: "zqk", Mode: 0755, Typeflag: tar.TypeReg},
			{Name: "evil_link", Mode: 0644, Typeflag: tar.TypeLink, Linkname: "/etc/passwd"},
		})
		err := verifyTarGzContents(p, PayloadVerificationOptions{})
		if err == nil || !strings.Contains(err.Error(), "insecure hardlink target") {
			t.Fatalf("expected insecure hardlink target error for hardlink, got: %v", err)
		}
	})

	t.Run("hardlink_dotdot", func(t *testing.T) {
		p := writeTarGz(t, []*tar.Header{
			{Name: "zqk", Mode: 0755, Typeflag: tar.TypeReg},
			{Name: "evil_link", Mode: 0644, Typeflag: tar.TypeLink, Linkname: "../../secret"},
		})
		err := verifyTarGzContents(p, PayloadVerificationOptions{})
		if err == nil || !strings.Contains(err.Error(), "insecure hardlink target") {
			t.Fatalf("expected insecure hardlink target error for dotdot hardlink, got: %v", err)
		}
	})

	t.Run("backslash_entry", func(t *testing.T) {
		p := writeTarGz(t, []*tar.Header{
			{Name: `..\evil`, Mode: 0644, Typeflag: tar.TypeReg},
		})
		err := verifyTarGzContents(p, PayloadVerificationOptions{})
		if err == nil || !strings.Contains(err.Error(), "insecure path traversal") {
			t.Fatalf("expected insecure path traversal error for backslash entry, got: %v", err)
		}
	})
}

func TestVerifyZipContents_RejectsOversizedSymlinkAndDriveTarget(t *testing.T) {
	writeZip := func(t *testing.T, name string, mode os.FileMode, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "test.zip")
		f, err := fileutil.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, paths.FilePerm600)
		if err != nil {
			t.Fatalf("create zip: %v", err)
		}
		zw := zip.NewWriter(f)
		// Add valid binary entry first
		binHdr := &zip.FileHeader{Name: "zqk.exe", Method: zip.Deflate}
		binHdr.SetMode(0755)
		wBin, err := zw.CreateHeader(binHdr)
		if err != nil {
			t.Fatalf("create bin entry: %v", err)
		}
		if _, err := wBin.Write([]byte("bin")); err != nil {
			t.Fatalf("write bin entry: %v", err)
		}
		// Add test entry
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("create entry: %v", err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write entry: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("close zip: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close file: %v", err)
		}
		return p
	}

	t.Run("oversized_symlink_target", func(t *testing.T) {
		p := writeZip(t, "bomb_link", os.ModeSymlink|0777, strings.Repeat("a", maxZipSymlinkTargetBytes+100))
		err := verifyZipContents(p, PayloadVerificationOptions{})
		if err == nil || !strings.Contains(err.Error(), "exceeds maximum length") {
			t.Fatalf("expected oversized symlink error, got: %v", err)
		}
	})

	t.Run("drive_letter_symlink_target", func(t *testing.T) {
		p := writeZip(t, "drive_link", os.ModeSymlink|0777, `C:\Windows\System32`)
		err := verifyZipContents(p, PayloadVerificationOptions{})
		if err == nil || !strings.Contains(err.Error(), "insecure symlink target") {
			t.Fatalf("expected insecure symlink target error, got: %v", err)
		}
	})

	t.Run("backslash_zip_entry", func(t *testing.T) {
		p := writeZip(t, `..\escape.txt`, 0644, "evil")
		err := verifyZipContents(p, PayloadVerificationOptions{})
		if err == nil || !strings.Contains(err.Error(), "insecure path traversal") {
			t.Fatalf("expected insecure path traversal error, got: %v", err)
		}
	})
}
