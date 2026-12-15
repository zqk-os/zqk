// Command coverage-rollup parses or merges Go coverprofiles into a verified package
// coverage telemetry artifact (JSON + sha256 sidecar) for CI upload.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/coverage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("coverage-rollup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	inPath := fs.String("in", "coverage.out", "path or glob to go coverprofile(s)")
	shards := fs.String("shards", "", "glob pattern or comma-separated list of shard profiles to merge (e.g. 'coverage-*.out')")
	outProfile := fs.String("out", "", "destination path for merged coverprofile (optional)")
	outDir := fs.String("out-dir", ".", "directory for package-coverage-rollup.json (+ .sha256)")
	threshold := fs.Float64("threshold", community.DefaultCoverageThresholdPct, "statement coverage threshold percent")
	failBelow := fs.Bool("fail-below-threshold", false, "exit 1 when coverage is below threshold")
	allowEmptyShards := fs.Bool("allow-empty-shards", false, "exit 0 (skipped) when no shard profiles match and no impacted shard markers exist")
	impactedMarkers := fs.String("impacted-markers", "", "optional glob pattern for impacted-shard marker files; if any match when zero profiles exist, fail closed")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var report *community.CoverageRollupReport
	var err error

	pattern := strings.TrimSpace(*shards)
	if pattern == "" && (strings.Contains(*inPath, "*") || strings.Contains(*inPath, ",")) {
		pattern = strings.TrimSpace(*inPath)
	}

	if pattern != "" {
		// Multi-shard merging mode
		var files []string
		if strings.Contains(pattern, ",") {
			for _, part := range strings.Split(pattern, ",") {
				p := strings.TrimSpace(part)
				if p != "" {
					files = append(files, p)
				}
			}
		} else {
			matches, globErr := filepath.Glob(pattern)
			if globErr != nil {
				fmt.Fprintf(stderr, "coverage-rollup: invalid glob %q: %v\n", pattern, globErr)
				return 2
			}
			files = matches
		}

		if len(files) == 0 {
			markerPattern := strings.TrimSpace(*impactedMarkers)
			if markerPattern != "" {
				markers, markerErr := filepath.Glob(markerPattern)
				if markerErr != nil {
					fmt.Fprintf(stderr, "coverage-rollup: invalid impacted-markers glob %q: %v\n", markerPattern, markerErr)
					return 2
				}
				if len(markers) > 0 {
					sort.Strings(markers)
					fmt.Fprintf(stderr, "coverage-rollup: %d impacted shard marker(s) found (%s) but no shard profiles matched %q\n",
						len(markers), strings.Join(markers, ", "), pattern)
					return 2
				}
			}
			if *allowEmptyShards {
				fmt.Fprintf(stdout, "status=skipped reason=no_shard_profiles pattern=%q\n", pattern)
				return 0
			}
			fmt.Fprintf(stderr, "coverage-rollup: no shard profiles found matching %q\n", pattern)
			return 2
		}
		sort.Strings(files)

		m := coverage.NewMerger()
		merged, mergeErr := m.MergeFiles(files...)
		if mergeErr != nil {
			fmt.Fprintf(stderr, "coverage-rollup: merge: %v\n", mergeErr)
			return 2
		}

		if *outProfile != "" {
			if writeErr := fileutil.WriteSecureFile(*outProfile, merged.Format()); writeErr != nil {
				fmt.Fprintf(stderr, "coverage-rollup: write merged profile: %v\n", writeErr)
				return 2
			}
		}

		report, err = merged.Rollup(*threshold)
		if err != nil {
			fmt.Fprintf(stderr, "coverage-rollup: rollup: %v\n", err)
			return 2
		}
	} else {
		// Single-file mode
		report, err = community.ParseCoverProfile(*inPath)
		if err != nil {
			fmt.Fprintf(stderr, "coverage-rollup: parse: %v\n", err)
			return 2
		}
		report.ThresholdPct = *threshold
		report.MeetsThreshold = report.CoveragePct >= report.ThresholdPct
	}

	artifactPath, checksumPath, err := community.WriteVerifiedCoverageArtifact(*outDir, report)
	if err != nil {
		fmt.Fprintf(stderr, "coverage-rollup: write: %v\n", err)
		return 2
	}
	verified, err := community.VerifyCoverageArtifact(artifactPath)
	if err != nil {
		fmt.Fprintf(stderr, "coverage-rollup: verify: %v\n", err)
		return 2
	}

	fmt.Fprintf(stdout, "schema=%s coverage_pct=%.2f threshold=%.2f meets_threshold=%s packages=%d artifact=%s checksum=%s verified=%s\n",
		verified.Schema,
		verified.CoveragePct,
		verified.ThresholdPct,
		strconv.FormatBool(verified.MeetsThreshold),
		verified.PackageCount,
		filepath.Base(artifactPath),
		filepath.Base(checksumPath),
		strconv.FormatBool(verified.Verified),
	)

	if *failBelow && !verified.MeetsThreshold {
		fmt.Fprintf(stderr, "coverage-rollup: coverage %.2f%% below threshold %.2f%%\n",
			verified.CoveragePct, verified.ThresholdPct)
		return 1
	}
	return 0
}
