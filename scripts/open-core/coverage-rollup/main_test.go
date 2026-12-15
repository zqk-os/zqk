package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRun_ZeroShards_FailClosedByDefault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := run([]string{
		"-shards", filepath.Join(dir, "coverage-*.out"),
		"-out", filepath.Join(dir, "coverage.out"),
		"-out-dir", dir,
	}, &stdout, &stderr)

	if code != 2 {
		t.Fatalf("expected exit code 2, got %d (stdout=%q, stderr=%q)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "no shard profiles found matching") {
		t.Fatalf("expected stderr to mention missing shard profiles, got %q", stderr.String())
	}
}

func TestRun_ZeroShards_AllowEmptySkipsCleanly(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		createDir bool
	}{
		{name: "empty shard directory", createDir: true},
		{name: "missing shard directory", createDir: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			shardDir := filepath.Join(base, "shard-coverage")
			if tc.createDir {
				if err := fileutil.EnsureDir(shardDir); err != nil {
					t.Fatalf("ensure shardDir: %v", err)
				}
			}
			outDir := filepath.Join(base, "out")
			if err := fileutil.EnsureDir(outDir); err != nil {
				t.Fatalf("ensure outDir: %v", err)
			}
			outProfile := filepath.Join(outDir, "coverage.out")

			var stdout, stderr bytes.Buffer
			code := run([]string{
				"-shards", filepath.Join(shardDir, "coverage-*.out"),
				"-impacted-markers", filepath.Join(shardDir, "impacted-*.marker"),
				"-allow-empty-shards",
				"-out", outProfile,
				"-out-dir", outDir,
			}, &stdout, &stderr)

			if code != 0 {
				t.Fatalf("expected exit code 0, got %d (stdout=%q, stderr=%q)", code, stdout.String(), stderr.String())
			}
			if !strings.HasPrefix(stdout.String(), "status=skipped reason=no_shard_profiles") {
				t.Fatalf("expected skip receipt on stdout, got %q", stdout.String())
			}
			if fileutil.Exists(outProfile) {
				t.Fatalf("expected merged profile %s not to be created on skip", outProfile)
			}
			if fileutil.Exists(filepath.Join(outDir, community.CoverageArtifactFilename)) {
				t.Fatalf("expected rollup artifact not to be created on skip")
			}
		})
	}
}

func TestRun_ZeroShards_FailsClosedWhenImpactedMarkerPresent(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	shardDir := filepath.Join(base, "shard-coverage")
	if err := fileutil.EnsureDir(shardDir); err != nil {
		t.Fatalf("ensure shardDir: %v", err)
	}
	markerPath := filepath.Join(shardDir, "impacted-storage.marker")
	if err := fileutil.WriteSecureFile(markerPath, []byte("suite=storage\n")); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"-shards", filepath.Join(shardDir, "coverage-*.out"),
		"-impacted-markers", filepath.Join(shardDir, "impacted-*.marker"),
		"-allow-empty-shards",
		"-out-dir", base,
	}, &stdout, &stderr)

	if code != 2 {
		t.Fatalf("expected fail-closed exit code 2 when impacted marker exists, got %d (stdout=%q, stderr=%q)",
			code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "1 impacted shard marker(s) found") {
		t.Fatalf("expected stderr to report impacted shard marker, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "impacted-storage.marker") {
		t.Fatalf("expected stderr to include marker filename, got %q", stderr.String())
	}
}

func TestRun_ZeroShards_InvalidImpactedMarkerGlobFailsClosed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := run([]string{
		"-shards", filepath.Join(dir, "coverage-*.out"),
		"-impacted-markers", filepath.Join(dir, "impacted-[invalid"),
		"-allow-empty-shards",
		"-out-dir", dir,
	}, &stdout, &stderr)

	if code != 2 {
		t.Fatalf("expected exit code 2 on invalid marker glob, got %d", code)
	}
	if !strings.Contains(stderr.String(), "invalid impacted-markers glob") {
		t.Fatalf("expected invalid marker glob error, got %q", stderr.String())
	}
}

func TestRun_WithShardsAndAllowEmpty_MergesNormally(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	shardDir := filepath.Join(base, "shard-coverage")
	if err := fileutil.EnsureDir(shardDir); err != nil {
		t.Fatalf("ensure shardDir: %v", err)
	}
	profile := "mode: set\ngithub.com/zqk-os/zqk/pkg/example/a.go:1.1,5.2 4 1\n"
	if err := fileutil.WriteSecureFile(filepath.Join(shardDir, "coverage-storage.out"), []byte(profile)); err != nil {
		t.Fatalf("write shard profile: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(shardDir, "impacted-storage.marker"), []byte("suite=storage\n")); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	outDir := filepath.Join(base, "out")
	if err := fileutil.EnsureDir(outDir); err != nil {
		t.Fatalf("ensure outDir: %v", err)
	}
	outProfile := filepath.Join(outDir, "coverage.out")

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"-shards", filepath.Join(shardDir, "coverage-*.out"),
		"-impacted-markers", filepath.Join(shardDir, "impacted-*.marker"),
		"-allow-empty-shards",
		"-out", outProfile,
		"-out-dir", outDir,
		"-threshold", "85",
	}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("expected exit code 0, got %d (stdout=%q, stderr=%q)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "verified=true") {
		t.Fatalf("expected verified rollup output, got %q", stdout.String())
	}
	if !fileutil.Exists(outProfile) {
		t.Fatalf("expected merged profile at %s", outProfile)
	}
	if !fileutil.Exists(filepath.Join(outDir, community.CoverageArtifactFilename)) {
		t.Fatalf("expected rollup artifact")
	}
}
