package qa

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/walutil"
)

// Cap concurrent performAudit workers. Catch-up from a reset IDE watermark previously
// spawned one unbounded `go` per historical in_progress/complete transition; audits now run on
// a bounded, labeled [goroutinelabels.Pool] (no raw goroutines — POL-CODE concurrency policy).
const (
	maxConcurrentAuditorAudits = 8
	auditorPoolName            = "qa_auditor_audit"
	auditorPoolPurpose         = "performing QA audits for lifecycle status transitions"
	// Queue depth so WAL replay can hand off a burst of historical transitions without blocking.
	auditorPoolQueueSize = 64
)

// AuditorService monitors the lifecycle WAL and performs automated QA audits.
type AuditorService struct {
	astAuditor *ASTAuditor
	storage    storage.ObjectStorageProvider
	wal        *lifecycle.LifecycleEventWAL
	signer     Signer
	emitter    *InterruptEmitter
	engine     *GuidanceEngine
	gate       Gate
}

func NewAuditorService(wal *lifecycle.LifecycleEventWAL, s storage.ObjectStorageProvider, signer Signer, emitter *InterruptEmitter, engine *GuidanceEngine, gate Gate) *AuditorService {
	return &AuditorService{
		astAuditor: NewASTAuditor(),
		storage:    s,
		wal:        wal,
		signer:     signer,
		emitter:    emitter,
		engine:     engine,
		gate:       gate,
	}
}

func (s *AuditorService) projectRoot() string {
	if s.emitter != nil && s.emitter.ProjectRoot() != "" {
		return s.emitter.ProjectRoot()
	}
	if g, ok := s.gate.(*AuditorGate); ok && g.projectRoot != "" {
		return g.projectRoot
	}
	return ""
}

func (s *AuditorService) getIDEPath() string {
	rel := filepath.Join(paths.ProjectDataDir, paths.IdesSubdir, "qa_auditor.ide")
	if root := s.projectRoot(); root != "" {
		return filepath.Join(root, rel)
	}
	return rel
}

func (s *AuditorService) loadIDE() walutil.ReplayCursor {
	data, err := fileutil.ReadFile(s.getIDEPath())
	if err != nil {
		return walutil.ReplayCursor{}
	}
	cursor, err := walutil.ParseReplayCursorCheckpoint(data)
	if err != nil {
		return walutil.ReplayCursor{}
	}
	return cursor
}

func (s *AuditorService) saveIDE(cursor walutil.ReplayCursor) error {
	path := s.getIDEPath()
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	return fileutil.WriteSecureFile(path, walutil.FormatReplayCursorCheckpoint(cursor))
}

var auditTriggeringStatuses = map[string]bool{
	"in_progress": true,
	"complete":    true,
	"completed":   true,
}

var auditTriggeringKinds = map[string]bool{
	objects.KindBacklogItem: true,
	objects.KindAgentTask:   true,
	objects.KindRequirement: true,
	objects.KindCriteria:    true,
}

// isAuditTriggeringEvent reports whether a WAL event is a status transition into a state
// that should schedule a QA audit.
func isAuditTriggeringEvent(ev *lifecycle.LifecycleEvent) bool {
	return ev != nil &&
		ev.EventType == lifecycle.EventTypeStatusTransition &&
		auditTriggeringStatuses[ev.ToStatus] &&
		(auditTriggeringKinds[ev.Kind] || ev.Kind == "")
}

// Run monitors the WAL and performs audits on relevant events.
func (s *AuditorService) Run(ctx context.Context) error {
	logger := logging.NewEventLogger(ctx)
	cursor := s.loadIDE()

	auditPool := goroutinelabels.NewPool(
		goroutinelabels.DefaultBudget(),
		auditorPoolName, auditorPoolPurpose,
		maxConcurrentAuditorAudits, auditorPoolQueueSize,
	)
	auditPool.Start(ctx)
	defer auditPool.Stop()

	poll := lifecycle.WALIdlePollMin
	for {
		var delivered int
		next, err := s.wal.ReplayFromCursor(cursor, func(ev *lifecycle.LifecycleEvent) error {
			delivered++
			if isAuditTriggeringEvent(ev) {
				id, kind := ev.ID, ev.Kind
				if submitErr := auditPool.Submit(ctx, func(auditCtx context.Context) error {
					s.performAudit(auditCtx, id, kind)
					return nil
				}); submitErr != nil {
					return submitErr
				}
			}
			return nil
		})

		if err != nil {
			logging.FluentEvent(logger).Error(ErrMsgServiceReplayFailed, err).Log()
		} else {
			cursor = next
			if saveErr := s.saveIDE(cursor); saveErr != nil {
				logging.LogSwallowedError(saveErr)
			}
		}

		if delivered > 0 {
			poll = lifecycle.WALIdlePollMin
		} else {
			poll = lifecycle.NextWALIdlePoll(poll)
		}

		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// AuditNow runs one QA audit for id with terminal gate verification enabled.
func (s *AuditorService) AuditNow(ctx context.Context, id, kind string) {
	s.performAuditWithMode(ctx, id, kind, true)
}

func (s *AuditorService) performAudit(ctx context.Context, id string, kind string) {
	s.performAuditWithMode(ctx, id, kind, false)
}

func (s *AuditorService) emitDisparity(ctx context.Context, logger *logging.EventLogger, logFmt, id, reason string) {
	logging.FluentEvent(logger).Warn(fmt.Sprintf(logFmt, id, reason)).Log()
	if s.emitter == nil {
		return
	}
	if err := s.emitter.EmitDisparityInterrupt(ctx, id, reason); err != nil {
		logging.FluentEvent(logger).Error(fmt.Sprintf(LogFmtAuditorEmitHITLFailed, err), err).Log()
	}
}

func (s *AuditorService) verifyRequirementCriteria(ctx context.Context, logger *logging.EventLogger, secCtx *pkgctx.SecurityContext, id string, obj map[string]any) bool {
	critRefs := extractArtifactPaths(obj[objects.FieldKeyCriteriaRefs])
	if len(critRefs) == 0 {
		s.emitDisparity(ctx, logger, LogFmtAuditorContentDisparity, id, ReasonMissingCriteria)
		return false
	}
	for _, cID := range critRefs {
		criterion, err := s.storage.Read(ctx, secCtx, cID)
		if err != nil {
			s.emitDisparity(ctx, logger, LogFmtAuditorContentDisparity, id, fmt.Sprintf("Referenced criterion %s not found: %v", cID, err))
			return false
		}
		cStatus, _ := criterion[objects.FieldKeyStatus].(string)
		if !IsCompleteStatus(cStatus) {
			s.emitDisparity(ctx, logger, LogFmtAuditorContentDisparity, id, fmt.Sprintf("Referenced criterion %s is not complete (status=%s)", cID, cStatus))
			return false
		}
	}
	logging.FluentEvent(logger).Info(fmt.Sprintf("🔍 [QA-AUDITOR] Verified all %d referenced criteria for requirement %s", len(critRefs), id)).Log()
	return true
}

func (s *AuditorService) verifyCriteriaTestProof(ctx context.Context, logger *logging.EventLogger, secCtx *pkgctx.SecurityContext, id string, obj map[string]any) bool {
	hasTestProof := false
	for _, tID := range extractArtifactPaths(obj[objects.FieldKeyTestCaseRefs]) {
		if tc, err := s.storage.Read(ctx, secCtx, tID); err == nil && IsTestCaseProven(tc) {
			hasTestProof = true
			break
		}
	}
	if !hasTestProof {
		if listRes, err := s.storage.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindTestCase}); err == nil && listRes != nil {
			for _, tc := range listRes.Objects {
				if !IsTestCaseProven(tc) {
					continue
				}
				for _, r := range extractArtifactPaths(tc[objects.FieldKeyCriteriaRefs]) {
					if r == id {
						hasTestProof = true
						break
					}
				}
				if hasTestProof {
					break
				}
			}
		}
	}
	if !hasTestProof {
		s.emitDisparity(ctx, logger, LogFmtAuditorContentDisparity, id, ReasonMissingTestProof)
		return false
	}
	logging.FluentEvent(logger).Info(fmt.Sprintf("🔍 [QA-AUDITOR] Verified passing test case proof for criterion %s", id)).Log()
	return true
}

func (s *AuditorService) verifyBacklogTraceability(ctx context.Context, logger *logging.EventLogger, secCtx *pkgctx.SecurityContext, id string, obj map[string]any, artifactPaths []string) bool {
	hasTraceability := HasStringEvidence(obj[objects.FieldKeyCommitHashes])
	hasTestAsset := false
	for _, path := range artifactPaths {
		if strings.HasSuffix(path, "_test.go") {
			hasTestAsset = true
			break
		}
	}
	if !hasTestAsset {
		hasTestAsset = s.hasCompletedCriterion(ctx, secCtx, obj[objects.FieldKeyCriteriaRefs])
	}
	if !hasTraceability && !hasTestAsset {
		s.emitDisparity(ctx, logger, LogFmtAuditorContentDisparity, id, "Missing verified test assets or traceability linkage")
		return false
	}
	return true
}

func (s *AuditorService) runStructuralASTAudit(ctx context.Context, logger *logging.EventLogger, id, kind string, obj map[string]any, artifactPaths []string) bool {
	root := s.projectRoot()
	var scoper *changeScoper
	if IsDeliverableBearingKind(kind) {
		scoper = newChangeScoper(ctx, s.astAuditor, gitChangeBaselineReader{root: root}, root, ExtractArtifactList(obj[objects.FieldKeyCommitHashes]))
	}
	var astViolations []Violation
	for _, path := range artifactPaths {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		logging.FluentEvent(logger).Info(fmt.Sprintf(LogFmtAuditorScanAST, path)).Log()
		violations, err := s.astAuditor.AuditFile(path)
		if err != nil {
			logging.FluentEvent(logger).Error(fmt.Sprintf(LogFmtAuditorScanFailed, path, err), err).Log()
			s.emitDisparity(ctx, logger, LogFmtAuditorASTDisparity, id, fmt.Sprintf("AST scan failed for %s: %v", path, err))
			return false
		}
		var blocking []Violation
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				blocking = append(blocking, v)
			}
		}
		astViolations = append(astViolations, scoper.Scope(ctx, path, blocking)...)
	}
	if len(astViolations) == 0 {
		return true
	}
	reason := formatASTViolationDisparityReason(root, astViolations)
	if s.engine != nil {
		v := astViolations[0]
		g := s.engine.Recommend(v.Type, fmt.Sprintf("%s:%d:%d - %s", v.Pos.Filename, v.Pos.Line, v.Pos.Column, v.Message))
		logging.FluentEvent(logger).Info(fmt.Sprintf(LogFmtAuditorGuidance, g.Summary)).Log()
		for _, step := range g.Steps {
			logging.FluentEvent(logger).Info(fmt.Sprintf("   - %s\n", step)).Log()
		}
	}
	s.emitDisparity(ctx, logger, LogFmtAuditorASTDisparity, id, reason)
	return false
}

func isBlockingASTSeverity(severity string) bool {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "high", "medium", "error":
		return true
	default:
		return false
	}
}

func formatASTViolationDisparityReason(projectRoot string, violations []Violation) string {
	if len(violations) == 0 {
		return fmt.Sprintf(LogFmtAuditorASTViolation, 0)
	}
	base := strings.TrimSuffix(fmt.Sprintf(LogFmtAuditorASTViolation, len(violations)), ".")
	detail := formatASTViolationDetail(projectRoot, violations[0])
	reason := fmt.Sprintf(LogFmtAuditorASTViolation, len(violations))
	if detail != "" {
		reason = base + astDisparitySeparator + detail
	}
	if len(violations) > 1 {
		reason += fmt.Sprintf(astDisparityMoreFmt, len(violations)-1)
	}
	return reason
}

func formatASTViolationDetail(projectRoot string, v Violation) string {
	loc := formatASTViolationLocation(projectRoot, v.Pos.Filename, v.Pos.Line)
	vType := strings.TrimSpace(v.Type)
	var headerParts []string
	if loc != "" {
		headerParts = append(headerParts, loc)
	}
	if vType != "" {
		headerParts = append(headerParts, "["+vType+"]")
	}
	header := strings.Join(headerParts, " ")
	msg := sanitizeASTDisparityMessage(v.Message, maxASTDisparityMessageRunes)
	switch {
	case header != "" && msg != "":
		return header + ": " + msg
	case header != "":
		return header
	default:
		return msg
	}
}

func formatASTViolationLocation(projectRoot, filePath string, line int) string {
	rel := formatASTViolationPath(projectRoot, filePath)
	switch {
	case rel != "" && line > 0:
		return fmt.Sprintf("%s:%d", rel, line)
	case rel != "":
		return rel
	case line > 0:
		return fmt.Sprintf("L%d", line)
	default:
		return ""
	}
}

func formatASTViolationPath(projectRoot, filePath string) string {
	trimmed := strings.TrimSpace(filePath)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	root := strings.TrimSpace(projectRoot)
	if root == "" || !filepath.IsAbs(cleaned) {
		return filepath.ToSlash(cleaned)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return filepath.ToSlash(cleaned)
	}
	rel, err := filepath.Rel(absRoot, cleaned)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(cleaned)
	}
	return filepath.ToSlash(rel)
}

func sanitizeASTDisparityMessage(message string, maxRunes int) string {
	singleLine := strings.Join(strings.Fields(message), " ")
	if maxRunes <= 0 {
		return singleLine
	}
	runes := []rune(singleLine)
	if len(runes) <= maxRunes {
		return singleLine
	}
	ellipsisLen := len([]rune(astDisparityEllipsis))
	if maxRunes <= ellipsisLen {
		return string(runes[:maxRunes])
	}
	prefix := strings.TrimRight(string(runes[:maxRunes-ellipsisLen]), " ")
	return prefix + astDisparityEllipsis
}

func (s *AuditorService) verifyContentSignals(ctx context.Context, logger *logging.EventLogger, id string, obj map[string]any) bool {
	title, ok := obj[objects.FieldKeyTitle].(string)
	if !ok {
		logging.FluentEvent(logger).Warn(fmt.Sprintf(LogFmtAuditorMissingTitle, id)).Log()
	}
	description, ok := obj[objects.FieldKeyDescription].(string)
	if !ok {
		logging.FluentEvent(logger).Warn(fmt.Sprintf(LogFmtAuditorMissingDesc, id)).Log()
	}
	hasSmoke := title != "" && (contains(title, "smoke") || contains(title, "mirrors"))
	hasTODO := description != "" && contains(description, "TODO")
	if hasSmoke || hasTODO {
		s.emitDisparity(ctx, logger, LogFmtAuditorContentDisparity, id, LogFmtAuditorSmokeAndMirrors)
		return false
	}
	return true
}

func (s *AuditorService) issueQASuccess(ctx context.Context, logger *logging.EventLogger, secCtx *pkgctx.SecurityContext, id string) {
	sig, err := s.signer.Sign([]byte(id + "success"))
	if err != nil {
		logging.FluentEvent(logger).Error(fmt.Sprintf(LogFmtAuditorSignFailed, id, err), err).Log()
		return
	}
	qaSuccess, err := buildQASuccessObject(id, sig, s.signer.PublicKey())
	if err != nil {
		logging.FluentEvent(logger).Error(fmt.Sprintf(LogFmtAuditorBuildSuccessFailed, id, err), err).Log()
		return
	}
	if err := s.storage.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, qaSuccess); err != nil {
		logging.FluentEvent(logger).Error(fmt.Sprintf(LogFmtAuditorCreateSuccessFailed, id, err), err).Log()
		return
	}
	if root := s.projectRoot(); root != "" {
		if ackErr := ResolveDisparityInterrupt(root, id, disparityDefaultResolveReason); ackErr != nil {
			logging.LogSwallowedError(ackErr)
		}
	}
	logging.FluentEvent(logger).Info(fmt.Sprintf(LogFmtAuditorSuccess, id)).Log()
}

func (s *AuditorService) performAuditWithMode(ctx context.Context, id string, kind string, isTerminalAudit bool) {
	logger := logging.NewEventLogger(ctx)
	logging.FluentEvent(logger).Info(fmt.Sprintf(LogFmtAuditorStart, kind, id)).Log()

	secCtx := pkgctx.NewSystemSecurityContext()
	obj, err := s.storage.Read(ctx, secCtx, id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "no such file") {
			logging.FluentEvent(logger).Info(fmt.Sprintf("Skipping audit for deleted object %s", id)).Log()
			return
		}
		logging.FluentEvent(logger).Error(fmt.Sprintf(LogFmtAuditorReadFailed, id, err), err).Log()
		return
	}

	status, _ := obj[objects.FieldKeyStatus].(string)
	isComplete := IsCompleteStatus(status)
	artifactPaths := ExtractObjectArtifacts(obj)

	if kind == objects.KindRequirement && (isComplete || isTerminalAudit) && !s.verifyRequirementCriteria(ctx, logger, secCtx, id, obj) {
		return
	}
	if kind == objects.KindCriteria && (isComplete || isTerminalAudit) && !s.verifyCriteriaTestProof(ctx, logger, secCtx, id, obj) {
		return
	}
	if kind == objects.KindBacklogItem && (isComplete || isTerminalAudit) && !s.verifyBacklogTraceability(ctx, logger, secCtx, id, obj, artifactPaths) {
		return
	}
	if isComplete || (isTerminalAudit && (kind == objects.KindBacklogItem || kind == objects.KindAgentTask)) {
		verified, valErr := ValidateDeliverableArtifacts(obj, s.projectRoot())
		if valErr != nil {
			s.emitDisparity(ctx, logger, LogFmtAuditorContentDisparity, id, valErr.Error())
			return
		}
		if len(verified) > 0 {
			artifactPaths = verified
		}
	}

	isOntologicalSpec := (kind == objects.KindRequirement || kind == objects.KindCriteria) && (isComplete || isTerminalAudit)
	if len(artifactPaths) == 0 && !isOntologicalSpec {
		logging.FluentEvent(logger).Info(fmt.Sprintf("Skipping QASuccess issuance: no verifiable artifacts or ontological criteria defined for %s (%s)", id, kind)).Log()
		return
	}
	if !s.runStructuralASTAudit(ctx, logger, id, kind, obj, artifactPaths) {
		return
	}
	if !s.verifyContentSignals(ctx, logger, id, obj) {
		return
	}
	if !isTerminalAudit && (status == objects.ObjectStatusInProgress || status == "in_progress") {
		logging.FluentEvent(logger).Info(fmt.Sprintf("Skipping QASuccess issuance: status is in_progress for %s", id)).Log()
		return
	}
	if (kind == objects.KindRequirement || kind == objects.KindCriteria) && !isComplete && !isTerminalAudit {
		logging.FluentEvent(logger).Info(fmt.Sprintf("Skipping QASuccess issuance: %s is not complete for %s", kind, id)).Log()
		return
	}
	s.issueQASuccess(ctx, logger, secCtx, id)
}

func (s *AuditorService) hasCompletedCriterion(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	value any,
) bool {
	var refs []string
	switch values := value.(type) {
	case []any:
		for _, candidate := range values {
			if ref, ok := candidate.(string); ok && strings.TrimSpace(ref) != "" {
				refs = append(refs, ref)
			}
		}
	case []string:
		refs = values
	}

	for _, ref := range refs {
		criterion, err := s.storage.Read(ctx, secCtx, ref)
		if err != nil {
			continue
		}
		criterionStatus, _ := criterion[objects.FieldKeyStatus].(string)
		if IsCompleteStatus(criterionStatus) {
			return true
		}
	}
	return false
}

func contains(s, substr string) bool {
	// Simple case-insensitive contains for the simulation
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}
