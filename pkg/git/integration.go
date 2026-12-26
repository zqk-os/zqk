package git

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// CommitIntegrationService integrates Git commits with work items
type CommitIntegrationService struct {
	analyzer      *CommitAnalyzer
	storage       storage.ObjectStorageProvider
	secCtx        *pkgctx.SecurityContext
	logger        *logging.EventLogger
	linkTimeout   time.Duration
	maxConcurrent int
	mu            sync.Mutex
}

// NewCommitIntegrationService creates a new commit integration service
func NewCommitIntegrationService(
	repoPath string,
	storageProvider storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
) *CommitIntegrationService {
	return &CommitIntegrationService{
		analyzer:      NewCommitAnalyzer(repoPath),
		storage:       storageProvider,
		secCtx:        secCtx,
		logger:        logging.NewEventLogger(pkgctx.NewSystemContext()), // Long-lived component, use system context
		linkTimeout:   2 * time.Minute,                                   // Default timeout for linking operations
		maxConcurrent: 10,                                                // Max concurrent link operations
	}
}

// SetLogger sets the logger for the integration service
func (cis *CommitIntegrationService) SetLogger(logger *logging.EventLogger) {
	if err := concurrency.RunInLockWithLogger(
		&cis.mu, LockNameGitIntegrationSetLogger, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			cis.logger = logger
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

// LinkCommitToWorkItems links a commit to work items based on extracted references
// Uses non-blocking operations with timeout and retry support
func (cis *CommitIntegrationService) LinkCommitToWorkItems(ctx context.Context, commit *Commit) error {
	// Create context with timeout
	timeoutCtx, cancel := context.WithTimeout(ctx, cis.linkTimeout)
	defer cancel()

	// Fail closed before spawning background work when the context is already
	// canceled or the linking deadline has already elapsed.
	if err := timeoutCtx.Err(); err != nil {
		return cis.recordLinkTimeout(commit)
	}

	// Use channel for non-blocking error collection
	errChan := make(chan error, 1)
	goroutinelabels.NewGoroutine("git_commit_linker", "linking commit to work items").
		StartSimple(func() {
			errChan <- cis.linkCommitToWorkItemsSync(timeoutCtx, commit)
		})

	// Wait for completion or timeout. If both cases are ready concurrently,
	// fail closed on timeoutCtx.Err() so a fast store cannot mask cancellation.
	select {
	case err := <-errChan:
		if timeoutCtx.Err() != nil {
			return cis.recordLinkTimeout(commit)
		}
		return err
	case <-timeoutCtx.Done():
		return cis.recordLinkTimeout(commit)
	}
}

func (cis *CommitIntegrationService) recordLinkTimeout(commit *Commit) error {
	RecordTimeout()
	RecordLinking(cis.linkTimeout, false)
	return errfmt.Errorf("linking commit %s timed out after %v", commit.ShortHash, cis.linkTimeout)
}

// linkCommitToWorkItemsSync performs the actual linking (synchronous)
func (cis *CommitIntegrationService) linkCommitToWorkItemsSync(ctx context.Context, commit *Commit) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}

	startTime := time.Now()
	defer func() {
		if ctx.Err() != nil {
			return
		}
		duration := time.Since(startTime)
		RecordLinking(duration, retErr == nil)
	}()
	// Create code_reference objects for each file changed (non-blocking batch)
	type codeRefResult struct {
		codeRef map[string]any
		err     error
	}

	refChan := make(chan codeRefResult, len(commit.FilesChanged))
	var wg sync.WaitGroup

	for _, fileChange := range commit.FilesChanged {
		fc := fileChange
		goroutinelabels.NewGoroutine("git_code_reference_creator", fmt.Sprintf("creating code reference for %s", fc.Path)).
			WithWaitGroup(&wg).
			StartSimple(func() {
				if err := ctx.Err(); err != nil {
					refChan <- codeRefResult{err: err}
					return
				}
				ref, err := cis.createCodeReference(ctx, commit, fc)
				refChan <- codeRefResult{codeRef: ref, err: err}
			})
	}

	// Wait for all code references to be created
	goroutinelabels.NewGoroutine("git_ref_collector", "collecting git reference results").
		WithCleanup(func() {
			close(refChan)
		}).
		StartSimple(func() {
			wg.Wait()
		})

	// Collect results
	var firstErr error
	for result := range refChan {
		if result.err != nil && firstErr == nil {
			firstErr = result.err
			// Continue processing other files
		}
	}

	if firstErr != nil {
		return errfmt.Newf("failed to create code references").Wrap(firstErr)
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	// Update work items with commit references
	if err := cis.updateWorkItemsWithCommit(ctx, commit); err != nil {
		return errfmt.Newf("failed to update work items").Wrap(err)
	}

	return nil
}

// createCodeReference creates a code reference for a file change
func (cis *CommitIntegrationService) createCodeReference(ctx context.Context, commit *Commit, fileChange FileChange) (map[string]any, error) {
	codeRefID := buildCodeReferenceID(commit.Hash, fileChange.Path)
	codeRef := buildCodeReferenceObject(codeRefID, commit, fileChange)

	exists, err := cis.storage.Exists(ctx, cis.secCtx, codeRefID)
	if err != nil {
		return nil, errfmt.Newf("failed to check if code reference exists").Wrap(err)
	}

	if !exists {
		if err := cis.storage.Create(ctx, cis.secCtx, codeRef); err != nil {
			return nil, errfmt.Newf("failed to create code reference").Wrap(err)
		}
		// Promote code reference from conceptual to originated (CAS membrane crossed)
		if err := cis.storage.Update(ctx, cis.secCtx, codeRefID, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusOriginated}); err != nil {
			return nil, errfmt.Newf("promote code reference %s", codeRefID).Wrap(err)
		}
		return codeRef, nil
	}

	// Update existing code reference (merge references)
	existing, err := cis.storage.Read(ctx, cis.secCtx, codeRefID)
	if err != nil {
		return nil, errfmt.Newf("failed to read existing code reference").Wrap(err)
	}

	updates := mergeCodeReferenceUpdates(existing, commit)
	if len(updates) > 0 {
		if err := cis.storage.Update(ctx, cis.secCtx, codeRefID, updates); err != nil {
			return nil, errfmt.Newf("failed to update code reference").Wrap(err)
		}
	}

	return codeRef, nil
}

// buildCodeReferenceID computes a deterministic COD-\d{3,} ID from commit hash and file path.
func buildCodeReferenceID(commitHash, filePath string) string {
	pathHash := uint64(0)
	for i := 0; i < len(filePath); i++ {
		pathHash = pathHash*31 + uint64(filePath[i])
	}

	commitHashNum := uint64(0)
	for i := 0; i < len(commitHash); i++ {
		commitHashNum = commitHashNum*31 + uint64(commitHash[i])
	}

	// Range: 100-999996 (always at least 3 digits, pattern: ^[A-Z]+-\d{3,}$)
	combinedHash := (pathHash + commitHashNum) % 999897
	combinedHash += 100
	return fmt.Sprintf("COD-%d", combinedHash)
}

func buildCodeReferenceObject(codeRefID string, commit *Commit, fileChange FileChange) map[string]any {
	codeRef := map[string]any{
		objects.FieldKeyID:            codeRefID,
		objects.FieldKeyKind:          objects.KindCodeReference,
		objects.FieldKeyTitle:         fmt.Sprintf("Code reference: %s in %s", fileChange.Path, commit.ShortHash),
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		// code_reference extends base_object; create enters the draft plane at conceptual
		// before promote updates it to originated.
		objects.FieldKeyStatus:       objects.ObjectStatusConceptual,
		objects.FieldKeyFilePath:     fileChange.Path,
		objects.FieldKeyLineStart:    float64(1),
		objects.FieldKeyLineEnd:      float64(fileChange.LinesAdded + fileChange.LinesRemoved),
		objects.FieldKeyCommitHash:   commit.Hash,
		objects.FieldKeyCommitDate:   commit.Date.Format(time.RFC3339),
		objects.FieldKeyAuthor:       commit.Author,
		objects.FieldKeyAuthorEmail:  commit.AuthorEmail,
		objects.FieldKeyChangeType:   fileChange.Status,
		objects.FieldKeyLinesAdded:   float64(fileChange.LinesAdded),
		objects.FieldKeyLinesRemoved: float64(fileChange.LinesRemoved),
	}

	for _, field := range commitWorkItemRefFields(commit) {
		if len(field.refs) > 0 {
			codeRef[field.key] = field.refs
		}
	}

	return codeRef
}

type workItemRefField struct {
	key  string
	refs []string
}

func commitWorkItemRefFields(commit *Commit) []workItemRefField {
	return []workItemRefField{
		{key: objects.FieldKeyBacklogItemRefs, refs: commit.BacklogItemRefs},
		{key: objects.FieldKeyMilestoneRefs, refs: commit.MilestoneRefs},
		{key: objects.FieldKeyGoalRefs, refs: commit.GoalRefs},
		{key: objects.FieldKeyWorkstreamRefs, refs: commit.WorkstreamRefs},
		{key: objects.FieldKeyRequirementRefs, refs: commit.RequirementRefs},
	}
}

func mergeCodeReferenceUpdates(existing map[string]any, commit *Commit) map[string]any {
	updates := map[string]any{}
	for _, field := range commitWorkItemRefFields(commit) {
		if existingRefs, ok := existing[field.key].([]any); ok {
			updates[field.key] = mergeStringLists(existingRefs, field.refs)
		} else if len(field.refs) > 0 {
			updates[field.key] = field.refs
		}
	}
	return updates
}

// updateWorkItemsWithCommit updates backlog items to reference the commit.
// Only backlog_item defines commit_hashes in v2 schemas; goal and milestone
// objects are linked to commits via code_reference (goal_refs, milestone_refs)
// rather than mutating deprecated commit_hashes fields on them.
func (cis *CommitIntegrationService) updateWorkItemsWithCommit(ctx context.Context, commit *Commit) error {
	for _, bliID := range commit.BacklogItemRefs {
		if err := cis.addCommitToWorkItem(ctx, objects.KindBacklogItem, bliID, commit); err != nil {
			return errfmt.Errorf("failed to update backlog item %s: %w", bliID, err)
		}
	}

	return nil
}

// addCommitToWorkItem adds a commit reference to a work item
func (cis *CommitIntegrationService) addCommitToWorkItem(ctx context.Context, _, id string, commit *Commit) error {
	// Read work item
	workItem, err := cis.storage.Read(ctx, cis.secCtx, id)
	if err != nil {
		// Work item doesn't exist, skip
		logging.LogSwallowedError(err)
		return nil
	}

	// Get existing commit hashes (if any)
	commitHashes := []string{}
	existingRefs, ok := workItem[objects.FieldKeyCommitHashes].([]any)
	if ok {
		for _, ref := range existingRefs {
			if refStr, ok := ref.(string); ok {
				commitHashes = append(commitHashes, refStr)
			}
		}
	}

	// Add commit hash if not already present
	commitHash := commit.Hash
	found := false
	for _, hash := range commitHashes {
		if hash == commitHash {
			found = true
			break
		}
	}
	if !found {
		commitHashes = append(commitHashes, commitHash)
	}

	// Update work item
	updates := map[string]any{
		objects.FieldKeyCommitHashes: commitHashes,
	}

	return cis.storage.Update(ctx, cis.secCtx, id, updates)
}

// mergeStringLists merges two string lists, removing duplicates
func mergeStringLists(existing []any, newItems []string) []string {
	seen := make(map[string]bool)
	result := []string{}

	// Add existing
	for _, item := range existing {
		if str, ok := item.(string); ok {
			if !seen[str] {
				seen[str] = true
				result = append(result, str)
			}
		}
	}

	// Add new
	for _, item := range newItems {
		if !seen[item] {
			seen[item] = true
			result = append(result, item)
		}
	}

	return result
}

// sanitizeForID sanitizes a string for use in an ID
//
//nolint:unused // Helper function - reserved for future use
func sanitizeForID(s string) string {
	// Replace invalid characters with dashes
	result := ""
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			result += string(r)
		} else {
			result += "-"
		}
	}
	// Limit length
	if len(result) > 50 {
		result = result[:50]
	}
	return result
}
