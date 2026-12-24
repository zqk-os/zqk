package snapshot

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ExpandCheckSnapshot loads a check snapshot JSONL file, processes it, and generates expanded output.
// Returns immediately and processes in the background for large files.
func ExpandCheckSnapshot(snapshotPath, outputPath string, logger logging.Logger) error {
	goroutinelabels.NewGoroutine("check_snapshot_expander", fmt.Sprintf("expanding check snapshot %s", snapshotPath)).
		StartSimple(func() {
			if err := ExpandCheckSnapshotBackground(snapshotPath, outputPath, logger); err != nil {
				logging.Fluent(logger).Error("Check snapshot expansion failed", err).
					String("input", snapshotPath).
					String("output", outputPath).
					Log()
			}
		})

	logging.Fluent(logger).Info("Started check snapshot expansion in background").
		String("input", snapshotPath).
		String("output", outputPath).
		Log()
	return nil
}

// ExpandCheckSnapshotBackground performs the actual expansion work synchronously.
func ExpandCheckSnapshotBackground(snapshotPath, outputPath string, logger logging.Logger) error {
	file, err := fileutil.Open(snapshotPath)
	if err != nil {
		return errfmt.Newf("failed to open snapshot file").Wrap(err)
	}
	defer file.Close()

	outFile, err := fileutil.Create(outputPath)
	if err != nil {
		return errfmt.Newf("failed to create output file").Wrap(err)
	}
	defer outFile.Close()

	reader := bufio.NewReader(file)
	encoder := json.NewEncoder(outFile)
	encoder.SetEscapeHTML(false)

	processedCount := 0
	skippedCount := 0

	for {
		line, readErr := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var result systemcheck.CheckResult
			if err := json.Unmarshal(trimmed, &result); err != nil {
				if skippedCount == 0 {
					logging.Fluent(logger).Warn("Skipping malformed line in snapshot (likely corruption)").WithError(err).Log()
				}
				skippedCount++
			} else {
				enriched := EnrichCheckResult(&result)
				if err := encoder.Encode(enriched); err != nil {
					return errfmt.Newf("failed to encode result").Wrap(err)
				}

				processedCount++
				if processedCount%1000 == 0 {
					if syncErr := outFile.Sync(); syncErr != nil {
						logging.Fluent(logger).Warn("Failed periodic sync of expanded check snapshot").WithError(syncErr).Log()
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return errfmt.Newf("failed to read snapshot line").Wrap(readErr)
		}
	}

	if syncErr := outFile.Sync(); syncErr != nil {
		return errfmt.Newf("failed to sync expanded snapshot output").Wrap(syncErr)
	}

	logging.Fluent(logger).Info("Expanded check snapshot").
		String("input", snapshotPath).
		String("output", outputPath).
		Int("processed", processedCount).
		Int("skipped", skippedCount).
		Log()

	return nil
}

// EnrichCheckResult enriches a check result with additional context.
func EnrichCheckResult(result *systemcheck.CheckResult) *systemcheck.CheckResult {
	return result
}
