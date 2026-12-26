//go:build linux

package huggingface

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStatPathMountLinux_FallbackMagicAndErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	stats, err := statPathMount(dir)
	if err != nil {
		t.Fatalf("statPathMount(%q) error = %v", dir, err)
	}
	if stats.AvailBytes < 0 {
		t.Fatalf("expected non-negative AvailBytes, got %d", stats.AvailBytes)
	}

	if _, missingErr := statPathMount(filepath.Join(dir, "does-not-exist")); missingErr == nil {
		t.Fatal("expected error from statPathMount on missing path")
	}

	missingProc := filepath.Join(dir, "no-such-proc-mounts")
	cases := []struct {
		name     string
		magic    uint64
		wantType string
	}{
		{name: "nfs", magic: linuxNFSSuperMagic, wantType: "nfs"},
		{name: "fuse", magic: linuxFUSESuperMagic, wantType: "fuse"},
		{name: "smb", magic: linuxSMBSuperMagic, wantType: "smbfs"},
		{name: "smb2", magic: linuxSMB2Magic, wantType: "smbfs"},
		{name: "cifs", magic: linuxCIFSMagic, wantType: "cifs"},
		{name: "unknown", magic: 0xEF53, wantType: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, statErr := statPathMountWithProc(dir, missingProc, func(string) (uint64, int64, error) {
				return tc.magic, 4096, nil
			})
			if statErr != nil {
				t.Fatalf("statPathMountWithProc error = %v", statErr)
			}
			if got.FSType != tc.wantType || got.AvailBytes != 4096 {
				t.Fatalf("got %+v, want FSType=%q AvailBytes=4096", got, tc.wantType)
			}
		})
	}

	_, err = statPathMountWithProc(dir, missingProc, func(string) (uint64, int64, error) {
		return 0, 0, errors.New("statfs failed")
	})
	if err == nil {
		t.Fatal("expected error from statfsFn")
	}
}

func TestStatPathMountLinux_ProcMountsHitPopulatesFields(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	absDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	escapedDir := strings.ReplaceAll(absDir, " ", `\040`)
	mountsFile := filepath.Join(dir, "proc-mounts")
	content := "/dev/root / ext4 rw 0 0\n" + "xetfs " + escapedDir + " fuse.xet rw 0 0\n"
	if err := fileutil.WriteFile(mountsFile, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write mounts file: %v", err)
	}

	got, err := statPathMountWithProc(dir, mountsFile, func(string) (uint64, int64, error) {
		return 0, 8192, nil
	})
	if err != nil {
		t.Fatalf("statPathMountWithProc error = %v", err)
	}
	if got.MountPoint != absDir || got.FSType != "fuse.xet" || got.Source != "xetfs" || got.AvailBytes != 8192 {
		t.Fatalf("unexpected proc mount hit: %+v", got)
	}
}

func TestLookupProcMountLinux_LongestPrefixEscapingAndMissingFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if _, _, _, ok := lookupProcMount(filepath.Join(dir, "missing"), "/data"); ok {
		t.Fatal("expected ok=false for missing proc mounts file")
	}

	mountsFile := filepath.Join(dir, "mounts")
	content := "" +
		"malformed-line-too-short\n" +
		"only twofields\n" +
		"/dev/sda1 / ext4 rw 0 0\n" +
		"gcsfuse /mnt/my\\040models fuse.gcsfuse rw 0 0\n" +
		"xetfs /mnt/my\\040models/nested\\011dir fuse.xet rw 0 0\n"
	if err := fileutil.WriteFile(mountsFile, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write mounts file: %v", err)
	}

	mp, fsType, src, ok := lookupProcMount(mountsFile, "/mnt/my models/nested\tdir/weights.safetensors")
	if !ok || mp != "/mnt/my models/nested\tdir" || fsType != "fuse.xet" || src != "xetfs" {
		t.Fatalf("unexpected longest prefix match: mp=%q fsType=%q src=%q ok=%v", mp, fsType, src, ok)
	}

	mp, fsType, src, ok = lookupProcMount(mountsFile, "/mnt/my models")
	if !ok || mp != "/mnt/my models" || fsType != "fuse.gcsfuse" || src != "gcsfuse" {
		t.Fatalf("unexpected exact match: mp=%q fsType=%q src=%q ok=%v", mp, fsType, src, ok)
	}

	mp, fsType, src, ok = lookupProcMount(mountsFile, "/var/tmp/local")
	if !ok || mp != "/" || fsType != "ext4" || src != "/dev/sda1" {
		t.Fatalf("unexpected root match: mp=%q fsType=%q src=%q ok=%v", mp, fsType, src, ok)
	}

	noRootFile := filepath.Join(dir, "mounts-noroot")
	if err := fileutil.WriteFile(noRootFile, []byte("nfs-src /srv/nfs nfs4 rw 0 0\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write no-root mounts file: %v", err)
	}
	if _, _, _, ok := lookupProcMount(noRootFile, "/other/path"); ok {
		t.Fatal("expected ok=false when no mount prefix matches")
	}

	if got := unescapeProcMountField(`a\040b\011c\012d\134e`); got != "a b\tc\nd\\e" {
		t.Fatalf("unescapeProcMountField got %q", got)
	}
}
