package metrics

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage" // Storage provider interface for metrics calculation
	"github.com/zqk-os/zqk/pkg/when"
)

const (
	backlogStatusComplete = "complete"

	scoreWeightComplete   = 1.0
	scoreWeightInProgress = 0.5
	scoreWeightPlanned    = 0.25
	scoreMax              = 100.0
	scoreMin              = 0.0

	freqHealthyMin = 0.5
	freqHealthyMax = 2.0
	freqLow        = 0.1
	freqHigh       = 5.0

	pcsBoostHealthy    = 5.0
	pcsDropLowFreq     = 10.0
	pcsDropHighFreq    = 5.0
	pcsBoostIncreasing = 3.0
	pcsDropDecreasing  = 5.0
	pcsDropIrregular   = 3.0

	ratioLow        = 1.0
	ratioHigh       = 10.0
	ratioHealthyMin = 2.0
	ratioHealthyMax = 5.0

	eddAdjustUnderestimated = 10.0
	eddAdjustOverestimated  = 15.0
	eddAdjustHealthy        = 2.0
)

// ProjectMetrics contains calculated AI metrics for a project
type ProjectMetrics struct {
	PCS float64 // Project Confidence Score (0-100)
	EDD float64 // Effort Distribution Discrepancy (percentage variance)
	DB  *DependenciesBlockers
}

// DependenciesBlockers contains dependency and blocker information
type DependenciesBlockers struct {
	Dependencies []DependencyItem
	Blockers     []BlockerItem
	ActionItems  []ActionItem
	Summary      string
}

// DependencyItem represents a dependency
type DependencyItem struct {
	ID          string
	Type        string // "code", "work_item", "external"
	Description string
	Severity    string // "low", "medium", "high", "critical"
}

// BlockerItem represents a blocker
type BlockerItem struct {
	ID          string
	Type        string // "code", "work_item", "external"
	Description string
	Severity    string // "low", "medium", "high", "critical"
}

// ActionItem represents an action item
type ActionItem struct {
	ID          string
	Description string
	Priority    string // "low", "medium", "high", "critical"
}

// CommitMetrics contains aggregated commit statistics
type CommitMetrics struct {
	TotalCommits      int
	CommitsLast30Days int
	CommitsLast7Days  int
	AvgCommitsPerDay  float64
	CommitFrequency   float64 // Commits per day over last 30 days
	CommitPattern     string  // "increasing", "decreasing", "stable", "irregular"
	WorkItemRatio     float64 // Commits per work item
	LinesChanged      int
	FilesChanged      int
	Authors           []string
}

// CalculateProjectMetrics calculates PCS, EDD, and D&B metrics for a project
// with optional Git commit data integration. If includeCommitData is false,
// it will automatically include commit data if available.
func CalculateProjectMetrics(
	ctx context.Context,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	projectID string,
	includeCommitData bool,
) (*ProjectMetrics, error) {
	metrics := &ProjectMetrics{
		DB: &DependenciesBlockers{},
	}

	// Calculate base metrics (without commit data)
	basePCS, err := calculateBasePCS(ctx, storageProvider, secCtx, projectID)
	if err != nil {
		return nil, errfmt.Newf("failed to calculate base PCS").Wrap(err)
	}

	baseEDD, err := calculateBaseEDD(ctx, storageProvider, secCtx, projectID)
	if err != nil {
		return nil, errfmt.Newf("failed to calculate base EDD").Wrap(err)
	}

	baseDB, err := calculateBaseDB(ctx, storageProvider, secCtx, projectID)
	if err != nil {
		return nil, errfmt.Newf("failed to calculate base D&B").Wrap(err)
	}

	metrics.DB = baseDB

	// Auto-detect commit data availability if not explicitly requested
	shouldIncludeCommitData := includeCommitData
	if !includeCommitData {
		hasCommitData, commitAvailErr := hasCommitDataAvailable(ctx, storageProvider, secCtx)
		if commitAvailErr != nil {
			logging.LogSwallowedError(commitAvailErr)
		}
		shouldIncludeCommitData = hasCommitData
	}

	// Enhance with commit data if available and requested
	if shouldIncludeCommitData {
		commitMetrics, err := calculateCommitMetrics(ctx, storageProvider, secCtx, projectID)
		if err != nil {
			// Log error but continue with base metrics
			// This allows metrics to be calculated even if commit data is unavailable
			// Log warning but don't fail - commit metrics are optional
			// Note: This is in pkg/metrics, so we can't use cli context
			// Use system logger which writes to stderr
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			logging.Fluent(logger).Warn("Failed to calculate commit metrics").
				WithError(err).
				Log()
			metrics.PCS = basePCS
			metrics.EDD = baseEDD
		} else {
			// Enhance PCS with commit frequency and patterns
			metrics.PCS = enhancePCSWithCommits(basePCS, commitMetrics)

			// Enhance EDD with commit-to-work-item ratios
			metrics.EDD = enhanceEDDWithCommits(baseEDD, commitMetrics)

			// Enhance D&B with code-level dependencies from commits
			metrics.DB = enhanceDBWithCommits(baseDB, commitMetrics, ctx, storageProvider, secCtx, projectID)
		}
	} else {
		metrics.PCS = basePCS
		metrics.EDD = baseEDD
	}

	return metrics, nil
}

// hasCommitDataAvailable checks if commit data (code_reference objects) are available
func hasCommitDataAvailable(ctx context.Context, storageProvider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) (bool, error) {
	filter := storage.ListFilter{
		Kind:  objects.KindCodeReference,
		Limit: 1, // Just check if any exist
	}

	result, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil {
		return false, err
	}

	return len(result.Objects) > 0, nil
}

// calculateBasePCS calculates the base Project Confidence Score without commit data
func calculateBasePCS(ctx context.Context, storageProvider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, _ string) (float64, error) {
	// Base PCS calculation based on work item status distribution
	// This is a simplified version - can be enhanced with more factors
	filter := storage.ListFilter{
		Kind: objects.KindBacklogItem,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$in": []string{
					backlogStatusComplete,
					objects.ObjectStatusInProgress,
					objects.ObjectStatusValidated,
					objects.ObjectStatusPlanned,
				},
			},
		},
	}

	result, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil {
		return 0, err
	}

	totalItems := len(result.Objects)
	if totalItems == 0 {
		return 50.0, nil // Default to neutral score
	}

	completeCount := 0
	inProgressCount := 0
	plannedCount := 0

	for _, obj := range result.Objects {
		status, _ := obj[objects.FieldKeyStatus].(string)
		switch status {
		case backlogStatusComplete:
			completeCount++
		case objects.ObjectStatusInProgress, objects.ObjectStatusValidated:
			inProgressCount++
		case objects.ObjectStatusPlanned:
			plannedCount++
		}
	}

	// Calculate score: weight completed items higher, in-progress medium, planned lower
	score := (float64(completeCount)*scoreWeightComplete + float64(inProgressCount)*scoreWeightInProgress + float64(plannedCount)*scoreWeightPlanned) / float64(totalItems) * scoreMax

	return math.Min(scoreMax, math.Max(scoreMin, score)), nil
}

// calculateBaseEDD calculates the base Effort Distribution Discrepancy without commit data
func calculateBaseEDD(ctx context.Context, storageProvider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, _ string) (float64, error) {
	// Base EDD calculation based on estimated vs actual effort
	// This is a simplified version - can be enhanced with actual effort tracking
	filter := storage.ListFilter{
		Kind: objects.KindBacklogItem,
		Filters: map[string]any{
			objects.FieldKeyStatus: backlogStatusComplete,
		},
	}

	result, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil {
		return 0, err
	}

	if len(result.Objects) == 0 {
		return 0.0, nil // No variance if no completed items
	}

	// For now, return 0 (no discrepancy) - this should be enhanced with actual effort tracking
	// TODO: Calculate based on estimated_effort vs actual effort
	return 0.0, nil
}

// ComputeEffortVariance calculates the percentage variance between estimated and actual effort for a single object.
func ComputeEffortVariance(estimated, actual string) float64 {
	var est, act float64
	if _, err := fmt.Sscanf(estimated, "%f", &est); err != nil {
		logging.LogSwallowedError(err)
	}
	if _, err := fmt.Sscanf(actual, "%f", &act); err != nil {
		logging.LogSwallowedError(err)
	}
	if est == 0 {
		return 0.0
	}
	return ((act - est) / est) * 100.0
}

// calculateBaseDB calculates the base Dependencies & Blockers without commit data
func calculateBaseDB(ctx context.Context, storageProvider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, _ string) (*DependenciesBlockers, error) {
	db := &DependenciesBlockers{
		Dependencies: []DependencyItem{},
		Blockers:     []BlockerItem{},
		ActionItems:  []ActionItem{},
	}

	// Find risk_blocker objects
	filter := storage.ListFilter{
		Kind: objects.KindRiskBlocker,
		Filters: map[string]any{
			objects.FieldKeyStatus: map[string]any{
				"$in": []string{"active", "open"},
			},
		},
	}

	result, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil {
		return db, err
	}

	for _, obj := range result.Objects {
		id, _ := obj[objects.FieldKeyID].(string)
		title, _ := obj[objects.FieldKeyTitle].(string)
		severity, _ := obj[objects.FieldKeySeverity].(string)
		blockerType, _ := obj[objects.FieldKeyType].(string)

		switch blockerType {
		case "blocker":
			db.Blockers = append(db.Blockers, BlockerItem{
				ID:          id,
				Type:        "work_item",
				Description: title,
				Severity:    severity,
			})
		case "dependency":
			db.Dependencies = append(db.Dependencies, DependencyItem{
				ID:          id,
				Type:        "work_item",
				Description: title,
				Severity:    severity,
			})
		}
	}

	db.Summary = generateDBSummary(db)

	return db, nil
}

// calculateCommitMetrics calculates commit-related metrics for a project
func calculateCommitMetrics(ctx context.Context, storageProvider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, _ string) (*CommitMetrics, error) {
	metrics := &CommitMetrics{
		Authors: []string{},
	}

	filter := storage.ListFilter{
		Kind: objects.KindCodeReference,
	}

	result, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	thirtyDaysAgo := now.AddDate(0, 0, -30)
	sevenDaysAgo := now.AddDate(0, 0, -7)

	commitHashes := make(map[string]bool)
	authorSet := make(map[string]bool)

	for _, obj := range result.Objects {
		accumulateCommitReference(metrics, obj, commitHashes, authorSet, thirtyDaysAgo, sevenDaysAgo)
	}

	if metrics.CommitsLast30Days > 0 {
		metrics.CommitFrequency = float64(metrics.CommitsLast30Days) / 30.0
		metrics.AvgCommitsPerDay = metrics.CommitFrequency
	}

	metrics.CommitPattern = determineCommitPattern(metrics.CommitsLast7Days, metrics.CommitsLast30Days)
	metrics.WorkItemRatio = computeWorkItemRatio(ctx, storageProvider, secCtx, metrics.TotalCommits)

	return metrics, nil
}

func accumulateCommitReference(
	metrics *CommitMetrics,
	obj map[string]any,
	commitHashes, authorSet map[string]bool,
	thirtyDaysAgo, sevenDaysAgo time.Time,
) {
	commitHash := objects.GetString(obj, objects.FieldKeyCommitHash)
	if commitHash == emptyValue {
		return
	}

	if !commitHashes[commitHash] {
		commitHashes[commitHash] = true
		metrics.TotalCommits++

		if commitDateStr := objects.GetString(obj, objects.FieldKeyCommitDate); commitDateStr != emptyValue {
			if commitDate, err := time.Parse(time.RFC3339, commitDateStr); err == nil {
				if commitDate.After(thirtyDaysAgo) {
					metrics.CommitsLast30Days++
				}
				if commitDate.After(sevenDaysAgo) {
					metrics.CommitsLast7Days++
				}
			}
		}

		if author := objects.GetString(obj, objects.FieldKeyAuthor); author != emptyValue && !authorSet[author] {
			authorSet[author] = true
			metrics.Authors = append(metrics.Authors, author)
		}
	}

	metrics.LinesChanged += extractIntValue(obj[objects.FieldKeyLinesAdded]) + extractIntValue(obj[objects.FieldKeyLinesRemoved])
	metrics.FilesChanged++
}

func extractIntValue(raw any) int {
	switch v := raw.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	default:
		return 0
	}
}

func determineCommitPattern(commitsLast7Days, commitsLast30Days int) string {
	return when.Result[string]().
		When(func() bool { return commitsLast7Days > commitsLast30Days/4 }).
		Then(func() string { return "increasing" }).
		OrElseWhen(func() bool { return commitsLast7Days < commitsLast30Days/6 }).
		Then(func() string { return "decreasing" }).
		OrElse(func() string { return "stable" }).
		Run()
}

func computeWorkItemRatio(ctx context.Context, storageProvider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, totalCommits int) float64 {
	workItemFilter := storage.ListFilter{
		Kind: objects.KindBacklogItem,
	}
	workItemResult, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), workItemFilter)
	if err == nil && len(workItemResult.Objects) > 0 {
		return float64(totalCommits) / float64(len(workItemResult.Objects))
	}
	return 0
}

// enhancePCSWithCommits enhances PCS with commit frequency and patterns
func enhancePCSWithCommits(basePCS float64, commitMetrics *CommitMetrics) float64 {
	enhancedPCS := basePCS

	// Optimal range: 0.5-2 commits per day
	if commitMetrics.CommitFrequency > 0 {
		freq := commitMetrics.CommitFrequency
		enhancedPCS += when.Result[float64]().
			When(func() bool { return freq >= freqHealthyMin && freq <= freqHealthyMax }).
			Then(func() float64 { return pcsBoostHealthy }).
			OrElseWhen(func() bool { return freq < freqLow }).
			Then(func() float64 { return -pcsDropLowFreq }).
			OrElseWhen(func() bool { return freq > freqHigh }).
			Then(func() float64 { return -pcsDropHighFreq }).
			Run()
	}

	switch commitMetrics.CommitPattern {
	case "increasing":
		enhancedPCS += pcsBoostIncreasing
	case "decreasing":
		enhancedPCS -= pcsDropDecreasing
	case "irregular":
		enhancedPCS -= pcsDropIrregular
	}

	return math.Min(scoreMax, math.Max(scoreMin, enhancedPCS))
}

// enhanceEDDWithCommits enhances EDD with commit-to-work-item ratios
func enhanceEDDWithCommits(baseEDD float64, commitMetrics *CommitMetrics) float64 {
	enhancedEDD := baseEDD

	// Optimal ratio: 2-5 commits per work item
	if commitMetrics.WorkItemRatio > 0 {
		ratio := commitMetrics.WorkItemRatio
		enhancedEDD += when.Result[float64]().
			When(func() bool { return ratio < ratioLow }).
			Then(func() float64 { return eddAdjustUnderestimated }).
			OrElseWhen(func() bool { return ratio > ratioHigh }).
			Then(func() float64 { return -eddAdjustOverestimated }).
			OrElseWhen(func() bool { return ratio >= ratioHealthyMin && ratio <= ratioHealthyMax }).
			Then(func() float64 { return -eddAdjustHealthy }).
			Run()
	}

	return enhancedEDD
}

// enhanceDBWithCommits enhances D&B with code-level dependencies from commits
func enhanceDBWithCommits(
	baseDB *DependenciesBlockers,
	commitMetrics *CommitMetrics,
	ctx context.Context,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	_ string,
) *DependenciesBlockers {
	enhancedDB := &DependenciesBlockers{
		Dependencies: make([]DependencyItem, len(baseDB.Dependencies)),
		Blockers:     make([]BlockerItem, len(baseDB.Blockers)),
		ActionItems:  make([]ActionItem, len(baseDB.ActionItems)),
		Summary:      baseDB.Summary,
	}

	copy(enhancedDB.Dependencies, baseDB.Dependencies)
	copy(enhancedDB.Blockers, baseDB.Blockers)
	copy(enhancedDB.ActionItems, baseDB.ActionItems)

	// Detect code-level dependencies from commit patterns and file co-changes
	deps, blockers := detectCommitBasedDependencies(ctx, storageProvider, secCtx, commitMetrics)
	enhancedDB.Dependencies = append(enhancedDB.Dependencies, deps...)
	enhancedDB.Blockers = append(enhancedDB.Blockers, blockers...)

	// Detect dependencies from commit patterns
	if commitMetrics.CommitFrequency > 0 && commitMetrics.CommitPattern == "irregular" {
		// Irregular commit patterns might indicate dependency issues
		enhancedDB.Dependencies = append(enhancedDB.Dependencies, DependencyItem{
			ID:          "code-dependency-pattern",
			Type:        "code",
			Description: fmt.Sprintf("Irregular commit patterns detected (%.2f commits/day). May indicate code-level dependencies or coordination issues.", commitMetrics.CommitFrequency),
			Severity:    "medium",
		})
	}

	// If commit frequency is very low, might indicate blockers
	if commitMetrics.CommitFrequency < 0.1 && commitMetrics.TotalCommits > 0 {
		enhancedDB.Blockers = append(enhancedDB.Blockers, BlockerItem{
			ID:          "code-blocker-frequency",
			Type:        "code",
			Description: fmt.Sprintf("Very low commit frequency (%.2f commits/day). May indicate development blockers.", commitMetrics.CommitFrequency),
			Severity:    "high",
		})
	}

	// Detect potential blockers from work item ratio
	if commitMetrics.WorkItemRatio > 0 && commitMetrics.WorkItemRatio < 0.5 {
		enhancedDB.Blockers = append(enhancedDB.Blockers, BlockerItem{
			ID:          "code-blocker-workitem-ratio",
			Type:        "code",
			Description: fmt.Sprintf("Low commit-to-work-item ratio (%.2f). Work items may be blocked or under-scoped.", commitMetrics.WorkItemRatio),
			Severity:    "medium",
		})
	}

	enhancedDB.Summary = generateDBSummary(enhancedDB)

	return enhancedDB
}

// detectCommitBasedDependencies analyzes code_reference objects to detect
// code-level dependencies based on file co-changes and commit relationships
func detectCommitBasedDependencies(
	ctx context.Context,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	commitMetrics *CommitMetrics,
) ([]DependencyItem, []BlockerItem) {
	filter := storage.ListFilter{
		Kind: objects.KindCodeReference,
	}

	result, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil || len(result.Objects) == 0 {
		return nil, nil
	}

	fileCommitMap, commitFileMap := buildCommitFileMaps(result.Objects)
	dependencies := detectCoChangeDependencies(commitFileMap, commitMetrics.TotalCommits)
	blockers := detectStaleFileBlockers(result.Objects, fileCommitMap)

	return dependencies, blockers
}

func buildCommitFileMaps(objs []map[string]any) (map[string][]string, map[string][]string) {
	fileCommitMap := make(map[string][]string)
	commitFileMap := make(map[string][]string)

	for _, obj := range objs {
		filePath := objects.GetString(obj, objects.FieldKeyFilePath)
		commitHash := objects.GetString(obj, objects.FieldKeyCommitHash)

		if filePath != emptyValue && commitHash != emptyValue {
			fileCommitMap[filePath] = append(fileCommitMap[filePath], commitHash)
			commitFileMap[commitHash] = append(commitFileMap[commitHash], filePath)
		}
	}
	return fileCommitMap, commitFileMap
}

func detectCoChangeDependencies(commitFileMap map[string][]string, totalCommits int) []DependencyItem {
	filePairs := make(map[string]int)
	for _, files := range commitFileMap {
		for i := 0; i < len(files); i++ {
			for j := i + 1; j < len(files); j++ {
				if files[i] < files[j] {
					filePairs[fmt.Sprintf("%s|%s", files[i], files[j])]++
				} else {
					filePairs[fmt.Sprintf("%s|%s", files[j], files[i])]++
				}
			}
		}
	}

	coChangeThreshold := 3
	if totalCommits < 10 {
		coChangeThreshold = 2
	}

	var dependencies []DependencyItem
	for pair, count := range filePairs {
		if count < coChangeThreshold {
			continue
		}
		parts := splitPair(pair)
		if len(parts) == 2 {
			dependencies = append(dependencies, DependencyItem{
				ID:          fmt.Sprintf("code-dep-cochange-%d", len(dependencies)+1),
				Type:        "code",
				Description: fmt.Sprintf("Files %s and %s are frequently changed together (%d commits), indicating potential code dependency.", parts[0], parts[1], count),
				Severity:    "medium",
			})
		}
	}
	return dependencies
}

func detectStaleFileBlockers(objs []map[string]any, fileCommitMap map[string][]string) []BlockerItem {
	thirtyDaysAgo := time.Now().AddDate(0, 0, -30)
	var blockers []BlockerItem

	for filePath, commits := range fileCommitMap {
		uniqueCommits := make(map[string]bool, len(commits))
		for _, commit := range commits {
			uniqueCommits[commit] = true
		}
		if len(uniqueCommits) < 5 {
			continue
		}
		if !fileHasRecentCommit(objs, filePath, uniqueCommits, thirtyDaysAgo) {
			blockers = append(blockers, BlockerItem{
				ID:          fmt.Sprintf("code-blocker-stale-%d", len(blockers)+1),
				Type:        "code",
				Description: fmt.Sprintf("File %s has %d commits but no recent activity (last 30 days), may indicate blocked work.", filePath, len(uniqueCommits)),
				Severity:    "low",
			})
		}
	}
	return blockers
}

func fileHasRecentCommit(objs []map[string]any, filePath string, uniqueCommits map[string]bool, since time.Time) bool {
	for _, obj := range objs {
		if objects.GetString(obj, objects.FieldKeyFilePath) != filePath {
			continue
		}
		commitDateStr := objects.GetString(obj, objects.FieldKeyCommitDate)
		if commitDateStr == emptyValue {
			continue
		}
		commitDate, err := time.Parse(time.RFC3339, commitDateStr)
		if err == nil && commitDate.After(since) && uniqueCommits[objects.GetString(obj, objects.FieldKeyCommitHash)] {
			return true
		}
	}
	return false
}

// splitPair splits a "file1|file2" pair string into two file paths
func splitPair(pair string) []string {
	idx := strings.Index(pair, "|")
	if idx == -1 {
		return []string{pair}
	}
	return []string{pair[:idx], pair[idx+1:]}
}

// generateDBSummary generates a natural language summary of dependencies and blockers
func generateDBSummary(db *DependenciesBlockers) string {
	if len(db.Dependencies) == 0 && len(db.Blockers) == 0 {
		return "No dependencies or blockers identified."
	}

	summary := ""
	if len(db.Blockers) > 0 {
		criticalBlockers := 0
		highBlockers := 0
		for _, blocker := range db.Blockers {
			switch blocker.Severity {
			case "critical":
				criticalBlockers++
			case "high":
				highBlockers++
			}
		}

		if criticalBlockers > 0 {
			summary += fmt.Sprintf("%d critical blocker(s) identified. ", criticalBlockers)
		}
		if highBlockers > 0 {
			summary += fmt.Sprintf("%d high-priority blocker(s) identified. ", highBlockers)
		}
		if len(db.Blockers) > criticalBlockers+highBlockers {
			summary += fmt.Sprintf("%d additional blocker(s) present. ", len(db.Blockers)-criticalBlockers-highBlockers)
		}
	}

	if len(db.Dependencies) > 0 {
		criticalDeps := 0
		highDeps := 0
		for _, dep := range db.Dependencies {
			switch dep.Severity {
			case "critical":
				criticalDeps++
			case "high":
				highDeps++
			}
		}

		if criticalDeps > 0 {
			summary += fmt.Sprintf("%d critical dependency(ies) identified. ", criticalDeps)
		}
		if highDeps > 0 {
			summary += fmt.Sprintf("%d high-priority dependency(ies) identified. ", highDeps)
		}
		if len(db.Dependencies) > criticalDeps+highDeps {
			summary += fmt.Sprintf("%d additional dependency(ies) present. ", len(db.Dependencies)-criticalDeps-highDeps)
		}
	}

	return summary
}
