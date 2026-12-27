package huggingface

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
)

// MountInfo describes the filesystem mount backing a local checkpoint path,
// including whether it is network/FUSE-mounted and whether the local cache is
// smaller than the model checkpoint.
type MountInfo struct {
	Path                  string   `json:"path" yaml:"path"`
	MountPoint            string   `json:"mount_point,omitempty" yaml:"mount_point,omitempty"`
	FSType                string   `json:"fs_type,omitempty" yaml:"fs_type,omitempty"`
	Source                string   `json:"source,omitempty" yaml:"source,omitempty"`
	IsNetworkMount        bool     `json:"is_network_mount" yaml:"is_network_mount"`
	LocalCachePath        string   `json:"local_cache_path,omitempty" yaml:"local_cache_path,omitempty"`
	LocalCacheBytes       int64    `json:"local_cache_bytes,omitempty" yaml:"local_cache_bytes,omitempty"`
	LocalCacheHuman       string   `json:"local_cache_human,omitempty" yaml:"local_cache_human,omitempty"`
	CacheSmallerThanModel bool     `json:"cache_smaller_than_model" yaml:"cache_smaller_than_model"`
	Warnings              []string `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// RawMountStats represents low-level filesystem mount metadata returned by the OS
// or injected in tests.
type RawMountStats struct {
	MountPoint string
	FSType     string
	Source     string
	AvailBytes int64
}

// MountOptions configures mounted-bucket and cache-size detection.
type MountOptions struct {
	// StatMountFn overrides OS mount probing (useful in unit tests).
	StatMountFn func(path string) (RawMountStats, error)
	// CacheSizeBytesOverride explicitly specifies the local cache limit in bytes.
	CacheSizeBytesOverride int64
	// LocalCachePath overrides the default Hugging Face cache directory.
	LocalCachePath string
}

// DetectMount inspects the filesystem backing path and checks whether it resides
// on a network/FUSE mount (such as hf/xet buckets, gcsfuse, s3fs, nfs, or smb)
// with a local cache smaller than checkpointBytes.
func DetectMount(path string, checkpointBytes int64, opts MountOptions) *MountInfo {
	absPath := path
	if p, err := filepath.Abs(path); err == nil {
		absPath = p
	}

	info := &MountInfo{
		Path: absPath,
	}

	statFn := opts.StatMountFn
	if statFn == nil {
		statFn = statPathMount
	}

	stats, err := statFn(absPath)
	if err == nil {
		info.MountPoint = stats.MountPoint
		info.FSType = stats.FSType
		info.Source = stats.Source
		info.IsNetworkMount = isNetworkOrFUSEMount(stats.FSType, stats.Source)
	}

	if !info.IsNetworkMount {
		return info
	}

	cachePath := strings.TrimSpace(opts.LocalCachePath)
	if cachePath == "" {
		cachePath = resolveDefaultHFCacheDir()
	}
	info.LocalCachePath = cachePath

	cacheBytes := resolveLocalCacheBytes(opts.CacheSizeBytesOverride, cachePath, statFn)
	if cacheBytes > 0 {
		info.LocalCacheBytes = cacheBytes
		info.LocalCacheHuman = strutil.FormatBytesIEC(cacheBytes)
	}

	mountLabel := info.FSType
	if mountLabel == "" {
		mountLabel = "network/fuse"
	}
	if info.MountPoint != "" {
		mountLabel = fmt.Sprintf("%s at %s", mountLabel, info.MountPoint)
	}

	if checkpointBytes > 0 && cacheBytes > 0 && cacheBytes < checkpointBytes {
		info.CacheSmallerThanModel = true
		info.Warnings = append(info.Warnings, fmt.Sprintf(
			"checkpoint resides on a network/FUSE mount (%s) and local cache (%s) is smaller than the model checkpoint (%s); load time will reflect network I/O rather than local disk",
			mountLabel,
			strutil.FormatBytesIEC(cacheBytes),
			strutil.FormatBytesIEC(checkpointBytes),
		))
	} else {
		info.Warnings = append(info.Warnings, fmt.Sprintf(
			"checkpoint resides on a network/FUSE mount (%s); cold load time will reflect network I/O unless weights are already warm in local cache",
			mountLabel,
		))
	}

	return info
}

func isNetworkOrFUSEMount(fsType, source string) bool {
	ft := strings.ToLower(strings.TrimSpace(fsType))
	src := strings.ToLower(strings.TrimSpace(source))

	networkFSPrefixes := []string{
		"fuse",
		"macfuse",
		"osxfuse",
		"nfs",
		"smb",
		"cifs",
		"afp",
		"webdav",
		"davfs",
		"sshfs",
		"gcsfuse",
		"s3fs",
		"mountpoint-s3",
		"rclone",
		"xet",
		"hf",
	}
	for _, prefix := range networkFSPrefixes {
		if ft == prefix || strings.HasPrefix(ft, prefix+".") || strings.HasPrefix(ft, prefix+"-") || strings.HasPrefix(ft, prefix+"_") || strings.Contains(ft, prefix) {
			return true
		}
	}

	networkSourceHints := []string{
		"gcsfuse",
		"s3fs",
		"mountpoint-s3",
		"rclone",
		"xetfs",
		"hf://",
		"hf-bucket",
		"s3://",
		"gs://",
		"nfs://",
		"smb://",
	}
	for _, hint := range networkSourceHints {
		if strings.Contains(src, hint) {
			return true
		}
	}
	return false
}

func resolveDefaultHFCacheDir() string {
	for _, envName := range []string{"HF_XET_CACHE", "HF_HUB_CACHE", "HF_HOME"} {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "huggingface")
}

func resolveLocalCacheBytes(override int64, cachePath string, statFn func(string) (RawMountStats, error)) int64 {
	if override > 0 {
		return override
	}
	for _, envName := range []string{"HF_XET_CACHE_SIZE", "HF_CACHE_SIZE_BYTES", "ZQK_HF_CACHE_MAX_BYTES"} {
		if raw := strings.TrimSpace(os.Getenv(envName)); raw != "" {
			if n, ok := parseByteSize(raw); ok && n > 0 {
				return n
			}
		}
	}
	if cachePath == "" || statFn == nil {
		return 0
	}
	probePath := cachePath
	for probePath != "" && probePath != "/" {
		if _, err := os.Stat(probePath); err == nil {
			if st, serr := statFn(probePath); serr == nil && st.AvailBytes > 0 {
				return st.AvailBytes
			}
			break
		}
		parent := filepath.Dir(probePath)
		if parent == probePath {
			break
		}
		probePath = parent
	}
	return 0
}

// parseByteSize parses byte counts like "1073741824", "10G", "10GiB", "512M", "512MiB".
func parseByteSize(raw string) (int64, bool) {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if s == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n, true
	}
	suffixes := []struct {
		suffix string
		mult   float64
	}{
		{"TIB", 1024 * 1024 * 1024 * 1024},
		{"TB", 1000 * 1000 * 1000 * 1000},
		{"GIB", 1024 * 1024 * 1024},
		{"GB", 1000 * 1000 * 1000},
		{"MIB", 1024 * 1024},
		{"MB", 1000 * 1000},
		{"KIB", 1024},
		{"KB", 1000},
		{"T", 1024 * 1024 * 1024 * 1024},
		{"G", 1024 * 1024 * 1024},
		{"M", 1024 * 1024},
		{"K", 1024},
		{"B", 1},
	}
	for _, entry := range suffixes {
		if strings.HasSuffix(s, entry.suffix) {
			numPart := strings.TrimSpace(strings.TrimSuffix(s, entry.suffix))
			f, err := strconv.ParseFloat(numPart, 64)
			if err == nil && f > 0 {
				return int64(f * entry.mult), true
			}
		}
	}
	return 0, false
}
