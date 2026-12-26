//go:build linux

package huggingface

import (
	"bufio"
	"path/filepath"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	linuxNFSSuperMagic  = 0x6969
	linuxFUSESuperMagic = 0x65735546
	linuxSMBSuperMagic  = 0x517B
	linuxCIFSMagic      = 0xFF534D42
	linuxSMB2Magic      = 0xFE534D42
)

func statPathMount(path string) (RawMountStats, error) {
	return statPathMountWithProc(path, "/proc/mounts", func(p string) (uint64, int64, error) {
		st, avail, err := statfsAvailableBytes(p)
		if err != nil {
			return 0, 0, err
		}
		return uint64(st.Type), avail, nil //nolint:gosec // G115: statfs magic constant comparison
	})
}

func statPathMountWithProc(
	path, procMountsPath string,
	statfsFn func(string) (uint64, int64, error),
) (RawMountStats, error) {
	fsMagic, avail, err := statfsFn(path)
	if err != nil {
		return RawMountStats{}, err
	}

	res := RawMountStats{
		AvailBytes: avail,
	}

	if abs, err := filepath.Abs(path); err == nil {
		if mp, fsType, src, ok := lookupProcMount(procMountsPath, abs); ok {
			res.MountPoint = mp
			res.FSType = fsType
			res.Source = src
			return res, nil
		}
	}

	res.FSType = fsTypeFromStatfsMagic(fsMagic)
	return res, nil
}

func fsTypeFromStatfsMagic(magic uint64) string {
	switch magic {
	case linuxNFSSuperMagic:
		return "nfs"
	case linuxFUSESuperMagic:
		return "fuse"
	case linuxSMBSuperMagic, linuxSMB2Magic:
		return "smbfs"
	case linuxCIFSMagic:
		return "cifs"
	default:
		return ""
	}
}

func lookupProcMount(procMountsPath, targetPath string) (mountPoint, fsType, source string, ok bool) {
	f, err := fileutil.Open(procMountsPath) //nolint:gosec // G304: reads /proc/mounts for mount-table inspection
	if err != nil {
		return "", "", "", false
	}
	defer f.Close()

	cleanTarget := filepath.Clean(targetPath)
	bestLen := -1
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		src := fields[0]
		mp := filepath.Clean(unescapeProcMountField(fields[1]))
		ft := fields[2]
		if cleanTarget == mp || mp == "/" || strings.HasPrefix(cleanTarget, mp+"/") {
			if len(mp) > bestLen {
				bestLen = len(mp)
				mountPoint = mp
				fsType = ft
				source = src
				ok = true
			}
		}
	}
	return mountPoint, fsType, source, ok
}

func unescapeProcMountField(s string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}
