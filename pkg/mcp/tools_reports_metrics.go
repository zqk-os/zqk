// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package mcp

import (
	"math"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	reportKeyObjectsMatured = "objects_matured"
	reportKeyObjectsDraft   = "objects_draft"
	reportKeyObjectsPending = "objects_pending"

	reportKeyHealthScore    = "health_score"
	reportKeyMemoryUsageMB  = "memory_usage_mb"
	reportKeyGoroutineCount = "goroutine_count"
	reportKeyCircuitHealth  = "circuit_health"

	reportKeyTestsPassed  = "tests_passed"
	reportKeyTestsFailed  = "tests_failed"
	reportKeyTestsSkipped = "tests_skipped"
	reportKeyCoveragePct  = "coverage_pct"

	vitalityCircuitHealthy       = "healthy"
	vitalityCircuitUninitialized = "uninitialized"

	vitalityHealthyBaseScore       = 100
	vitalityUninitializedBaseScore = 60
	vitalityHighGoroutineThreshold = 1000
	vitalityHighGoroutinePenalty   = 10
	vitalityMaxGoroutineThreshold  = 5000
	vitalityMaxGoroutinePenalty    = 25

	bytesPerMiB        = 1024 * 1024
	decimalRoundFactor = 100
)

type objectStatusYAML struct {
	Status string `yaml:"status"`
}

type qaEvidenceYAML struct {
	Kind         string   `yaml:"kind"`
	Status       string   `yaml:"status"`
	Passed       *int     `yaml:"passed"`
	TestsPassed  *int     `yaml:"tests_passed"`
	Failed       *int     `yaml:"failed"`
	TestsFailed  *int     `yaml:"tests_failed"`
	Skipped      *int     `yaml:"skipped"`
	TestsSkipped *int     `yaml:"tests_skipped"`
	CoveragePct  *float64 `yaml:"coverage_pct"`
}

type maturationCounts struct {
	matured int
	draft   int
	pending int
}

type qaEvidenceCounts struct {
	passed      int
	failed      int
	skipped     int
	coveragePct float64
}

func cloneReportArgs(args map[string]any) map[string]any {
	cloned := make(map[string]any, len(args))
	for k, v := range args {
		cloned[k] = v
	}
	return cloned
}

func setIfAbsent(m map[string]any, key string, val any) {
	if _, exists := m[key]; !exists {
		m[key] = val
	}
}

func hasAllKeys(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, exists := m[k]; !exists {
			return false
		}
	}
	return true
}

func enrichMaturationReportArgs(projectRoot string, args map[string]any) map[string]any {
	enriched := cloneReportArgs(args)
	if hasAllKeys(enriched, reportKeyObjectsMatured, reportKeyObjectsDraft, reportKeyObjectsPending) {
		return enriched
	}

	counts := collectWorkspaceMaturationCounts(projectRoot)
	setIfAbsent(enriched, reportKeyObjectsMatured, counts.matured)
	setIfAbsent(enriched, reportKeyObjectsDraft, counts.draft)
	setIfAbsent(enriched, reportKeyObjectsPending, counts.pending)
	return enriched
}

func collectWorkspaceMaturationCounts(projectRoot string) maturationCounts {
	var counts maturationCounts
	if strings.TrimSpace(projectRoot) == "" {
		return counts
	}

	draftPlaneDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.ObjectDraftsDir)
	walkYAMLFiles(draftPlaneDir, func(_ string) {
		counts.draft++
	})

	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	walkYAMLFiles(processDir, func(path string) {
		data, err := fileutil.ReadFile(path)
		if err != nil {
			return
		}
		var doc objectStatusYAML
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return
		}
		switch classifyMaturationStatus(doc.Status) {
		case reportKeyObjectsMatured:
			counts.matured++
		case reportKeyObjectsDraft:
			counts.draft++
		default:
			counts.pending++
		}
	})

	return counts
}

func classifyMaturationStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "complete", "completed", "resolved", "validated", "approved", "active", "verified", "published", "archived":
		return reportKeyObjectsMatured
	case "draft", "conceptual", "originated":
		return reportKeyObjectsDraft
	default:
		return reportKeyObjectsPending
	}
}

func enrichVitalityReportArgs(projectRoot string, args map[string]any) map[string]any {
	enriched := cloneReportArgs(args)
	if hasAllKeys(enriched, reportKeyHealthScore, reportKeyMemoryUsageMB, reportKeyGoroutineCount, reportKeyCircuitHealth) {
		return enriched
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	memMB := math.Round((float64(ms.Alloc)/bytesPerMiB)*decimalRoundFactor) / decimalRoundFactor
	goroutines := runtime.NumGoroutine()

	initialized := strings.TrimSpace(projectRoot) != "" && fileutil.Exists(filepath.Join(projectRoot, paths.ProjectDataDir))
	circuit := vitalityCircuitUninitialized
	score := vitalityUninitializedBaseScore
	if initialized {
		circuit = vitalityCircuitHealthy
		score = vitalityHealthyBaseScore
	}
	if goroutines > vitalityMaxGoroutineThreshold {
		score -= vitalityMaxGoroutinePenalty
	} else if goroutines > vitalityHighGoroutineThreshold {
		score -= vitalityHighGoroutinePenalty
	}
	if score < 0 {
		score = 0
	}

	setIfAbsent(enriched, reportKeyHealthScore, score)
	setIfAbsent(enriched, reportKeyMemoryUsageMB, memMB)
	setIfAbsent(enriched, reportKeyGoroutineCount, goroutines)
	setIfAbsent(enriched, reportKeyCircuitHealth, circuit)
	return enriched
}

func enrichQASuccessReportArgs(projectRoot string, args map[string]any) map[string]any {
	enriched := cloneReportArgs(args)
	if hasAllKeys(enriched, reportKeyTestsPassed, reportKeyTestsFailed, reportKeyTestsSkipped, reportKeyCoveragePct) {
		return enriched
	}

	counts := collectWorkspaceQACounts(projectRoot)
	setIfAbsent(enriched, reportKeyTestsPassed, counts.passed)
	setIfAbsent(enriched, reportKeyTestsFailed, counts.failed)
	setIfAbsent(enriched, reportKeyTestsSkipped, counts.skipped)
	setIfAbsent(enriched, reportKeyCoveragePct, counts.coveragePct)
	return enriched
}

func collectWorkspaceQACounts(projectRoot string) qaEvidenceCounts {
	if strings.TrimSpace(projectRoot) == "" {
		return qaEvidenceCounts{}
	}

	processDir := filepath.Join(projectRoot, paths.ProcessDir)

	// Prefer explicit test_result / qa_success evidence objects when present.
	resultDirs := []string{
		filepath.Join(processDir, "test_results"),
		filepath.Join(processDir, "qa_success"),
	}
	counts, found := scanQAEvidenceDirs(resultDirs)
	if found {
		return counts
	}

	// Fall back to test_cases records if no dedicated test_result objects exist.
	caseDirs := []string{
		filepath.Join(projectRoot, paths.ProcessTestCasesDir),
	}
	caseCounts, _ := scanQAEvidenceDirs(caseDirs)
	return caseCounts
}

func scanQAEvidenceDirs(dirs []string) (qaEvidenceCounts, bool) {
	var counts qaEvidenceCounts
	var coverageSum float64
	coverageCount := 0
	foundAny := false

	for _, dir := range dirs {
		walkYAMLFiles(dir, func(path string) {
			data, err := fileutil.ReadFile(path)
			if err != nil {
				return
			}
			var doc qaEvidenceYAML
			if err := yaml.Unmarshal(data, &doc); err != nil {
				return
			}

			foundAny = true
			hasExplicitCounts := false
			if p, ok := firstIntPtr(doc.TestsPassed, doc.Passed); ok {
				if p > 0 {
					counts.passed += p
				}
				hasExplicitCounts = true
			}
			if f, ok := firstIntPtr(doc.TestsFailed, doc.Failed); ok {
				if f > 0 {
					counts.failed += f
				}
				hasExplicitCounts = true
			}
			if s, ok := firstIntPtr(doc.TestsSkipped, doc.Skipped); ok {
				if s > 0 {
					counts.skipped += s
				}
				hasExplicitCounts = true
			}
			if !hasExplicitCounts {
				switch strings.ToLower(strings.TrimSpace(doc.Status)) {
				case "passed", "complete", "completed", "verified", "success":
					counts.passed++
				case "failed", "error", "rejected":
					counts.failed++
				case "skipped", "ignored", "deferred":
					counts.skipped++
				}
			}
			if doc.CoveragePct != nil && *doc.CoveragePct >= 0 {
				coverageSum += *doc.CoveragePct
				coverageCount++
			}
		})
	}

	if coverageCount > 0 {
		counts.coveragePct = math.Round((coverageSum/float64(coverageCount))*decimalRoundFactor) / decimalRoundFactor
	}
	return counts, foundAny
}

func firstIntPtr(ptrs ...*int) (int, bool) {
	for _, p := range ptrs {
		if p != nil {
			return *p, true
		}
	}
	return 0, false
}

func walkYAMLFiles(root string, visit func(path string)) {
	entries, err := fileutil.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		fullPath := filepath.Join(root, entry.Name())
		if entry.IsDir() {
			walkYAMLFiles(fullPath, visit)
			continue
		}
		if fileutil.IsYAMLPath(entry.Name()) {
			visit(fullPath)
		}
	}
}
