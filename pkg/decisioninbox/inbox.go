// Package decisioninbox implements the scoped, expiring, revocable decision inbox
// for approval questions so answered questions are not asked again across seats.
package decisioninbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	// SafetyClassReversible allows an optional default option with a deadline.
	SafetyClassReversible = "reversible"
	// SafetyClassDestructive requires explicit approval and forbids defaults.
	SafetyClassDestructive = "destructive"
	// SafetyClassPermission requires explicit approval and forbids defaults.
	SafetyClassPermission = "permission"
	// SafetyClassCredential requires explicit approval and forbids defaults.
	SafetyClassCredential = "credential"
	// SafetyClassPublishing requires explicit approval and forbids defaults.
	SafetyClassPublishing = "publishing"
	// SafetyClassScopeChange requires explicit approval and forbids defaults.
	SafetyClassScopeChange = "scope_change"

	// DefaultDecisionTTL is applied when an answer does not specify an explicit TTL or expiry.
	DefaultDecisionTTL = 24 * time.Hour

	wildcardScope = "*"
)

var restrictedActionTokens = map[string]struct{}{
	"destructive":  {},
	"permission":   {},
	"permissions":  {},
	"credential":   {},
	"credentials":  {},
	"publishing":   {},
	"publish":      {},
	"scope_change": {},
}

// MustWait reports whether the given safetyClass or actionClass must wait for
// explicit approval and therefore must never have a default option applied.
func MustWait(safetyClass, actionClass string) bool {
	sc := strings.ToLower(strings.TrimSpace(safetyClass))
	if sc != SafetyClassReversible {
		return true
	}
	ac := strings.ToLower(strings.TrimSpace(actionClass))
	if ac == "scope_change" || ac == "scope-change" || ac == "scope change" {
		return true
	}
	tokens := strings.FieldsFunc(ac, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == '/' || r == ':' || r == ' '
	})
	for i, tok := range tokens {
		if _, restricted := restrictedActionTokens[tok]; restricted {
			return true
		}
		if tok == "scope" && i+1 < len(tokens) && tokens[i+1] == "change" {
			return true
		}
	}
	return false
}

// StandingDecision is a scoped, expiring, revocable decision derived from an answered question.
type StandingDecision struct {
	ID           string   `json:"id" yaml:"id"`
	Title        string   `json:"title,omitempty" yaml:"title,omitempty"`
	ActionClass  string   `json:"action_class" yaml:"action_class"`
	ProjectScope string   `json:"project_scope,omitempty" yaml:"project_scope,omitempty"`
	SeatScope    []string `json:"seat_scope,omitempty" yaml:"seat_scope,omitempty"`
	Answer       string   `json:"answer" yaml:"answer"`
	QuestionRef  string   `json:"question_ref,omitempty" yaml:"question_ref,omitempty"`
	DecidedBy    string   `json:"decided_by,omitempty" yaml:"decided_by,omitempty"`
	ExpiresAt    string   `json:"expires_at,omitempty" yaml:"expires_at,omitempty"`
	Delegation   bool     `json:"delegation,omitempty" yaml:"delegation,omitempty"`
	DelegatedTo  []string `json:"delegated_to,omitempty" yaml:"delegated_to,omitempty"`
	Status       string   `json:"status,omitempty" yaml:"status,omitempty"`
}

// OpenQuestion represents an unanswered approval question in the decision inbox.
type OpenQuestion struct {
	ID              string   `json:"id" yaml:"id"`
	Status          string   `json:"status" yaml:"status"`
	SeatID          string   `json:"seat_id,omitempty" yaml:"seat_id,omitempty"`
	ProjectScope    string   `json:"project_scope,omitempty" yaml:"project_scope,omitempty"`
	ActionClass     string   `json:"action_class" yaml:"action_class"`
	SafetyClass     string   `json:"safety_class" yaml:"safety_class"`
	QuestionText    string   `json:"question_text" yaml:"question_text"`
	Options         []string `json:"options,omitempty" yaml:"options,omitempty"`
	Checked         []string `json:"checked,omitempty" yaml:"checked,omitempty"`
	Recommendation  string   `json:"recommendation,omitempty" yaml:"recommendation,omitempty"`
	DefaultOption   string   `json:"default_option,omitempty" yaml:"default_option,omitempty"`
	DefaultDeadline string   `json:"default_deadline,omitempty" yaml:"default_deadline,omitempty"`
	CreatedAt       string   `json:"created_at,omitempty" yaml:"created_at,omitempty"`
}

// LookupQuery specifies the filter criteria for finding applicable standing decisions.
type LookupQuery struct {
	ActionClass  string
	ProjectScope string
	SeatID       string
	PersonaID    string
	PersonaIDs   []string
	Now          time.Time
}

// AskInput describes an approval question to record or resolve against standing decisions.
type AskInput struct {
	QuestionText     string
	Title            string
	ActionClass      string
	SafetyClass      string
	ProjectScope     string
	SeatID           string
	PersonaIDs       []string
	Options          []string
	Checked          []string
	Recommendation   string
	DefaultOption    string
	DefaultDeadline  string
	CitedDecisionRef string
	ForceAsk         bool
	Now              time.Time
}

// AskResult reports whether a new question was created or an existing standing decision applied.
type AskResult struct {
	Asked          bool              `json:"asked"`
	QuestionID     string            `json:"question_id,omitempty"`
	CitedDecision  *StandingDecision `json:"cited_decision,omitempty"`
	ReusedDecision *StandingDecision `json:"reused_decision,omitempty"`
}

// AnswerInput records an answer to an open question and optionally mints a scoped, expiring, revocable decision.
type AnswerInput struct {
	QuestionID   string
	Answer       string
	DecidedBy    string
	ProjectScope string
	SeatScope    []string
	TTL          time.Duration
	ExpiresAt    string
	Delegation   bool
	DelegatedTo  []string
	Once         bool
	Now          time.Time
}

// AnswerResult summarizes the resolved question and minted standing decision (if any).
type AnswerResult struct {
	QuestionID string `json:"question_id"`
	DecisionID string `json:"decision_id,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
	Once       bool   `json:"once,omitempty"`
}

// RevokeInput revokes an existing standing decision.
type RevokeInput struct {
	DecisionID string
	RevokedBy  string
	Reason     string
	Now        time.Time
}

// ApplyDefaultsResult summarizes expired reversible questions resolved by default and any skipped must-wait items.
type ApplyDefaultsResult struct {
	Applied         []AnswerResult `json:"applied,omitempty"`
	SkippedMustWait []string       `json:"skipped_must_wait,omitempty"`
}

func resolveSecCtx(ctx context.Context) *storage.SecurityContext {
	if secCtx := pkgctx.GetSecurityContext(ctx); secCtx != nil {
		return secCtx
	}
	return pkgctx.NewSystemSecurityContext()
}

func nowOrUTC(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t.UTC()
}

func generateScopedID(prefix string) string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UTC().UnixNano())
	}
	return fmt.Sprintf("%s-%d-%s", prefix, time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}

func listObjectsByKind(ctx context.Context, store storage.ObjectStorageProvider, kind string) ([]map[string]any, error) {
	if store == nil {
		return nil, errfmt.Errorf("object storage is required")
	}
	secCtx := resolveSecCtx(ctx)
	storageCtx := pkgctx.GetStorageContext()
	res, err := store.List(ctx, secCtx, storageCtx, storage.ListFilter{
		Kind:  kind,
		Limit: 0,
	})
	if err != nil {
		return nil, errfmt.Newf("list %s objects", kind).Wrap(err)
	}
	return res.Objects, nil
}

// LookupDecisions returns active, non-expired, non-revoked standing decisions matching q.
func LookupDecisions(ctx context.Context, store storage.ObjectStorageProvider, q LookupQuery) ([]StandingDecision, error) {
	objs, err := listObjectsByKind(ctx, store, objects.KindDecision)
	if err != nil {
		return nil, err
	}
	now := nowOrUTC(q.Now)
	seatTokens := collectSeatTokens(q.SeatID, q.PersonaID, q.PersonaIDs)
	actionClass := strings.ToLower(strings.TrimSpace(q.ActionClass))
	projectScope := strings.TrimSpace(q.ProjectScope)

	type rankedDecision struct {
		dec       StandingDecision
		sortStamp string
	}
	var matches []rankedDecision
	for _, obj := range objs {
		dec, ok := standingDecisionFromObject(obj, now)
		if !ok {
			continue
		}
		if actionClass != "" {
			decAC := strings.ToLower(strings.TrimSpace(dec.ActionClass))
			if decAC == "" || (decAC != wildcardScope && decAC != actionClass) {
				continue
			}
		}
		if !matchesProjectScope(dec.ProjectScope, projectScope) {
			continue
		}
		if !matchesSeatScope(dec.SeatScope, dec.DelegatedTo, seatTokens) {
			continue
		}
		stamp := objects.GetString(obj, objects.FieldKeyUpdatedAt)
		if stamp == "" {
			stamp = objects.GetString(obj, objects.FieldKeyCreatedAt)
		}
		matches = append(matches, rankedDecision{dec: dec, sortStamp: stamp})
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].sortStamp != matches[j].sortStamp {
			return matches[i].sortStamp > matches[j].sortStamp
		}
		return matches[i].dec.ID > matches[j].dec.ID
	})

	out := make([]StandingDecision, 0, len(matches))
	for _, m := range matches {
		out = append(out, m.dec)
	}
	return out, nil
}

// ListStandingForSeat returns all standing decisions and delegations that apply to the given seat/project.
func ListStandingForSeat(ctx context.Context, store storage.ObjectStorageProvider, projectScope, seatID string, personaIDs []string, now time.Time) ([]StandingDecision, []StandingDecision, error) {
	all, err := LookupDecisions(ctx, store, LookupQuery{
		ProjectScope: projectScope,
		SeatID:       seatID,
		PersonaIDs:   personaIDs,
		Now:          now,
	})
	if err != nil {
		return nil, nil, err
	}
	var delegations []StandingDecision
	for _, d := range all {
		if d.Delegation || len(d.DelegatedTo) > 0 {
			delegations = append(delegations, d)
		}
	}
	return all, delegations, nil
}

// ListOpenQuestions returns all open approval questions ordered newest first.
func ListOpenQuestions(ctx context.Context, store storage.ObjectStorageProvider) ([]OpenQuestion, error) {
	objs, err := listObjectsByKind(ctx, store, objects.KindQuestion)
	if err != nil {
		return nil, err
	}
	var out []OpenQuestion
	for _, obj := range objs {
		kind := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind)))
		if kind != "" && kind != objects.KindQuestion {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
		if status != objects.ObjectStatusOpen {
			continue
		}
		qText := objects.GetString(obj, objects.FieldKeyQuestionText)
		if qText == "" {
			qText = objects.GetString(obj, objects.FieldKeyTitle)
		}
		out = append(out, OpenQuestion{
			ID:              objects.GetString(obj, objects.FieldKeyID),
			Status:          status,
			SeatID:          objects.GetString(obj, objects.FieldKeySeatID),
			ProjectScope:    objects.GetString(obj, objects.FieldKeyProjectScope),
			ActionClass:     objects.GetString(obj, objects.FieldKeyActionClass),
			SafetyClass:     objects.GetString(obj, objects.FieldKeySafetyClass),
			QuestionText:    qText,
			Options:         stringSliceFromAny(obj[objects.FieldKeyOptions]),
			Checked:         stringSliceFromAny(obj[objects.FieldKeyChecked]),
			Recommendation:  objects.GetString(obj, objects.FieldKeyRecommendation),
			DefaultOption:   objects.GetString(obj, objects.FieldKeyDefaultOption),
			DefaultDeadline: objects.GetString(obj, objects.FieldKeyDefaultDeadline),
			CreatedAt:       objects.GetString(obj, objects.FieldKeyCreatedAt),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// AskQuestion checks for an applicable standing decision (unless ForceAsk is true), validates
// reversibility/default constraints, and records a new question if no standing decision applies.
func AskQuestion(ctx context.Context, store storage.ObjectStorageProvider, in AskInput) (*AskResult, error) {
	if store == nil {
		return nil, errfmt.Errorf("object storage is required")
	}
	questionText := strings.TrimSpace(in.QuestionText)
	if questionText == "" {
		return nil, errfmt.Errorf("question_text is required")
	}
	actionClass := strings.TrimSpace(in.ActionClass)
	if actionClass == "" {
		return nil, errfmt.Errorf("action_class is required")
	}
	safetyClass := strings.ToLower(strings.TrimSpace(in.SafetyClass))
	if safetyClass == "" {
		safetyClass = SafetyClassReversible
	}
	if !isValidSafetyClass(safetyClass) {
		return nil, errfmt.Errorf("invalid safety_class %q", safetyClass)
	}

	defaultOpt := strings.TrimSpace(in.DefaultOption)
	defaultDeadline := strings.TrimSpace(in.DefaultDeadline)
	if defaultOpt != "" || defaultDeadline != "" {
		if MustWait(safetyClass, actionClass) {
			return nil, errfmt.Errorf("default option/deadline forbidden for must-wait class (safety_class=%q, action_class=%q)", safetyClass, actionClass)
		}
		if defaultOpt == "" || defaultDeadline == "" {
			return nil, errfmt.Errorf("default_option and default_deadline must both be provided together")
		}
		if _, err := parseTimestamp(defaultDeadline); err != nil {
			return nil, errfmt.Newf("invalid default_deadline %q", defaultDeadline).Wrap(err)
		}
		if len(in.Options) > 0 && !containsFold(in.Options, defaultOpt) {
			return nil, errfmt.Errorf("default_option %q must be one of the declared options", defaultOpt)
		}
	}

	now := nowOrUTC(in.Now)
	if !in.ForceAsk {
		if citedID := strings.TrimSpace(in.CitedDecisionRef); citedID != "" {
			standing, err := LookupDecisions(ctx, store, LookupQuery{
				ActionClass:  actionClass,
				ProjectScope: in.ProjectScope,
				SeatID:       in.SeatID,
				PersonaIDs:   in.PersonaIDs,
				Now:          now,
			})
			if err != nil {
				return nil, err
			}
			for i := range standing {
				if standing[i].ID == citedID {
					dec := standing[i]
					return &AskResult{
						Asked:          false,
						CitedDecision:  &dec,
						ReusedDecision: &dec,
					}, nil
				}
			}
			return nil, errfmt.Errorf("cited decision %q not found or not applicable/standing", citedID)
		}

		standing, err := LookupDecisions(ctx, store, LookupQuery{
			ActionClass:  actionClass,
			ProjectScope: in.ProjectScope,
			SeatID:       in.SeatID,
			PersonaIDs:   in.PersonaIDs,
			Now:          now,
		})
		if err != nil {
			return nil, err
		}
		if len(standing) > 0 {
			dec := standing[0]
			return &AskResult{
				Asked:          false,
				ReusedDecision: &dec,
			}, nil
		}
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = questionText
	}
	id := generateScopedID("QUE")
	obj := map[string]any{
		objects.FieldKeyID:           id,
		objects.FieldKeyKind:         objects.KindQuestion,
		objects.FieldKeyStatus:       objects.ObjectStatusOpen,
		objects.FieldKeyTitle:        title,
		objects.FieldKeyDescription:  questionText,
		objects.FieldKeyQuestionText: questionText,
		objects.FieldKeyActionClass:  actionClass,
		objects.FieldKeySafetyClass:  safetyClass,
	}
	if ps := strings.TrimSpace(in.ProjectScope); ps != "" {
		obj[objects.FieldKeyProjectScope] = ps
	}
	if sid := strings.TrimSpace(in.SeatID); sid != "" {
		obj[objects.FieldKeySeatID] = sid
	}
	if len(in.Options) > 0 {
		obj[objects.FieldKeyOptions] = cleanStringSlice(in.Options)
	}
	if len(in.Checked) > 0 {
		obj[objects.FieldKeyChecked] = cleanStringSlice(in.Checked)
	}
	if rec := strings.TrimSpace(in.Recommendation); rec != "" {
		obj[objects.FieldKeyRecommendation] = rec
	}
	if defaultOpt != "" {
		obj[objects.FieldKeyDefaultOption] = defaultOpt
		obj[objects.FieldKeyDefaultDeadline] = defaultDeadline
	}
	if cited := strings.TrimSpace(in.CitedDecisionRef); cited != "" {
		obj[objects.FieldKeyCitedDecisionRef] = cited
	}

	secCtx := resolveSecCtx(ctx)
	createCtx := pkgctx.WithPromoteOnCreate(ctx)
	if err := store.Create(createCtx, secCtx, obj); err != nil {
		return nil, errfmt.Newf("create question %s", id).Wrap(err)
	}
	return &AskResult{
		Asked:      true,
		QuestionID: id,
	}, nil
}

// AnswerQuestion records an answer on an existing question and, unless Once is true,
// mints a scoped, expiring, revocable standing decision.
func AnswerQuestion(ctx context.Context, store storage.ObjectStorageProvider, in AnswerInput) (*AnswerResult, error) {
	if store == nil {
		return nil, errfmt.Errorf("object storage is required")
	}
	qid := strings.TrimSpace(in.QuestionID)
	if qid == "" {
		return nil, errfmt.Errorf("question_id is required")
	}
	answer := strings.TrimSpace(in.Answer)
	if answer == "" {
		return nil, errfmt.Errorf("answer is required")
	}

	secCtx := resolveSecCtx(ctx)
	qObj, err := store.Read(ctx, secCtx, qid)
	if err != nil {
		return nil, errfmt.Newf("get question %s", qid).Wrap(err)
	}

	if in.Once {
		if in.Delegation || len(cleanStringSlice(in.DelegatedTo)) > 0 {
			return nil, errfmt.Errorf("once cannot be combined with delegation")
		}
		qUpdates := map[string]any{
			objects.FieldKeyAnswer: answer,
			objects.FieldKeyStatus: objects.ObjectStatusResolved,
		}
		if err := store.Update(ctx, secCtx, qid, qUpdates); err != nil {
			return nil, errfmt.Newf("update question %s", qid).Wrap(err)
		}
		return &AnswerResult{
			QuestionID: qid,
			Once:       true,
		}, nil
	}

	now := nowOrUTC(in.Now)
	expiresAt := strings.TrimSpace(in.ExpiresAt)
	if expiresAt != "" {
		if _, parseErr := parseTimestamp(expiresAt); parseErr != nil {
			return nil, errfmt.Newf("invalid expires_at %q", expiresAt).Wrap(parseErr)
		}
	} else {
		ttl := in.TTL
		if ttl <= 0 {
			ttl = DefaultDecisionTTL
		}
		expiresAt = now.Add(ttl).Format(time.RFC3339)
	}

	actionClass := objects.GetString(qObj, objects.FieldKeyActionClass)
	if actionClass == "" {
		actionClass = wildcardScope
	}
	projectScope := strings.TrimSpace(in.ProjectScope)
	if projectScope == "" {
		projectScope = objects.GetString(qObj, objects.FieldKeyProjectScope)
	}
	qTitle := objects.GetString(qObj, objects.FieldKeyTitle)
	if qTitle == "" {
		qTitle = objects.GetString(qObj, objects.FieldKeyQuestionText)
	}

	decID := generateScopedID("DEC")
	decDescription := fmt.Sprintf("Standing decision for %s: %s (question %s)", actionClass, answer, qid)
	decObj := map[string]any{
		objects.FieldKeyID:          decID,
		objects.FieldKeyKind:        objects.KindDecision,
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyTitle:       fmt.Sprintf("Decision (%s): %s", actionClass, qTitle),
		objects.FieldKeyDescription: decDescription,
		objects.FieldKeyActionClass: actionClass,
		objects.FieldKeyAnswer:      answer,
		objects.FieldKeyQuestionRef: qid,
		objects.FieldKeyExpiresAt:   expiresAt,
		objects.FieldKeyRevoked:     false,
	}
	if projectScope != "" {
		decObj[objects.FieldKeyProjectScope] = projectScope
	}
	if seatScope := cleanStringSlice(in.SeatScope); len(seatScope) > 0 {
		decObj[objects.FieldKeySeatScope] = seatScope
	}
	if decidedBy := strings.TrimSpace(in.DecidedBy); decidedBy != "" {
		decObj[objects.FieldKeyDecidedBy] = decidedBy
	}
	if in.Delegation {
		decObj[objects.FieldKeyDelegation] = true
	}
	if delegatedTo := cleanStringSlice(in.DelegatedTo); len(delegatedTo) > 0 {
		decObj[objects.FieldKeyDelegatedTo] = delegatedTo
	}

	createCtx := pkgctx.WithPromoteOnCreate(ctx)
	if err := store.Create(createCtx, secCtx, decObj); err != nil {
		return nil, errfmt.Newf("create decision %s", decID).Wrap(err)
	}

	qUpdates := map[string]any{
		objects.FieldKeyAnswer:    answer,
		objects.FieldKeyAnswerRef: decID,
		objects.FieldKeyStatus:    objects.ObjectStatusResolved,
	}
	if err := store.Update(ctx, secCtx, qid, qUpdates); err != nil {
		return nil, errfmt.Newf("update question %s", qid).Wrap(err)
	}

	return &AnswerResult{
		QuestionID: qid,
		DecisionID: decID,
		ExpiresAt:  expiresAt,
	}, nil
}

// RevokeDecision marks an existing standing decision as revoked and archived so it is no longer returned.
func RevokeDecision(ctx context.Context, store storage.ObjectStorageProvider, in RevokeInput) error {
	if store == nil {
		return errfmt.Errorf("object storage is required")
	}
	decID := strings.TrimSpace(in.DecisionID)
	if decID == "" {
		return errfmt.Errorf("decision_id is required")
	}
	secCtx := resolveSecCtx(ctx)
	if _, err := store.Read(ctx, secCtx, decID); err != nil {
		return errfmt.Newf("get decision %s", decID).Wrap(err)
	}

	now := nowOrUTC(in.Now)
	stamp := now.Format(time.RFC3339)
	updates := map[string]any{
		objects.FieldKeyRevoked:   true,
		objects.FieldKeyRevokedAt: stamp,
		objects.FieldKeyStatus:    objects.ObjectStatusArchived,
	}
	if by := strings.TrimSpace(in.RevokedBy); by != "" {
		updates[objects.FieldKeyRevokedBy] = by
	}
	if reason := strings.TrimSpace(in.Reason); reason != "" {
		updates[objects.FieldKeyRevokeReason] = reason
	}

	if err := store.Update(ctx, secCtx, decID, updates); err != nil {
		return errfmt.Newf("update decision %s", decID).Wrap(err)
	}
	return nil
}

// ApplyExpiredDefaults resolves open reversible questions whose default_deadline has elapsed.
// It strictly refuses to apply defaults to any question whose safety_class or action_class must wait.
func ApplyExpiredDefaults(ctx context.Context, store storage.ObjectStorageProvider, now time.Time) (*ApplyDefaultsResult, error) {
	objs, err := listObjectsByKind(ctx, store, objects.KindQuestion)
	if err != nil {
		return nil, err
	}

	ts := nowOrUTC(now)
	out := &ApplyDefaultsResult{}
	for _, obj := range objs {
		if objects.GetString(obj, objects.FieldKeyStatus) != objects.ObjectStatusOpen {
			continue
		}
		defaultOpt := objects.GetString(obj, objects.FieldKeyDefaultOption)
		defaultDeadline := objects.GetString(obj, objects.FieldKeyDefaultDeadline)
		if defaultOpt == "" || defaultDeadline == "" {
			continue
		}
		qid := objects.GetString(obj, objects.FieldKeyID)
		safetyClass := objects.GetString(obj, objects.FieldKeySafetyClass)
		actionClass := objects.GetString(obj, objects.FieldKeyActionClass)
		if MustWait(safetyClass, actionClass) {
			out.SkippedMustWait = append(out.SkippedMustWait, qid)
			continue
		}
		deadline, err := parseTimestamp(defaultDeadline)
		if err != nil || ts.Before(deadline) {
			continue
		}
		ansRes, err := AnswerQuestion(ctx, store, AnswerInput{
			QuestionID: qid,
			Answer:     defaultOpt,
			DecidedBy:  "system:default_deadline",
			Now:        ts,
		})
		if err != nil {
			return nil, err
		}
		out.Applied = append(out.Applied, *ansRes)
	}
	return out, nil
}

func standingDecisionFromObject(obj map[string]any, now time.Time) (StandingDecision, bool) {
	status := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
	if status != objects.ObjectStatusActive && status != objects.ObjectStatusApproved {
		return StandingDecision{}, false
	}
	if revoked, _ := obj[objects.FieldKeyRevoked].(bool); revoked {
		return StandingDecision{}, false
	}
	if objects.GetString(obj, objects.FieldKeyRevokedAt) != "" {
		return StandingDecision{}, false
	}
	expiresAt := objects.GetString(obj, objects.FieldKeyExpiresAt)
	if expiresAt != "" {
		expTime, err := parseTimestamp(expiresAt)
		if err != nil || !expTime.After(now) {
			return StandingDecision{}, false
		}
	}
	delegation, _ := obj[objects.FieldKeyDelegation].(bool)
	return StandingDecision{
		ID:           objects.GetString(obj, objects.FieldKeyID),
		Title:        objects.GetString(obj, objects.FieldKeyTitle),
		ActionClass:  objects.GetString(obj, objects.FieldKeyActionClass),
		ProjectScope: objects.GetString(obj, objects.FieldKeyProjectScope),
		SeatScope:    stringSliceFromAny(obj[objects.FieldKeySeatScope]),
		Answer:       objects.GetString(obj, objects.FieldKeyAnswer),
		QuestionRef:  objects.GetString(obj, objects.FieldKeyQuestionRef),
		DecidedBy:    objects.GetString(obj, objects.FieldKeyDecidedBy),
		ExpiresAt:    expiresAt,
		Delegation:   delegation,
		DelegatedTo:  stringSliceFromAny(obj[objects.FieldKeyDelegatedTo]),
		Status:       status,
	}, true
}

func matchesProjectScope(decScope, queryScope string) bool {
	ds := strings.TrimSpace(decScope)
	qs := strings.TrimSpace(queryScope)
	if ds == "" || ds == wildcardScope || qs == "" {
		return true
	}
	return strings.EqualFold(ds, qs)
}

func matchesSeatScope(seatScope, delegatedTo []string, seatTokens map[string]struct{}) bool {
	if len(seatScope) == 0 && len(delegatedTo) == 0 {
		return true
	}
	for _, s := range seatScope {
		if s == wildcardScope {
			return true
		}
	}
	if len(seatTokens) == 0 {
		return len(seatScope) == 0
	}
	for _, s := range seatScope {
		if _, ok := seatTokens[strings.ToLower(strings.TrimSpace(s))]; ok {
			return true
		}
	}
	for _, s := range delegatedTo {
		if s == wildcardScope {
			return true
		}
		if _, ok := seatTokens[strings.ToLower(strings.TrimSpace(s))]; ok {
			return true
		}
	}
	return false
}

func collectSeatTokens(seatID, personaID string, personaIDs []string) map[string]struct{} {
	tokens := make(map[string]struct{})
	add := func(v string) {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" {
			tokens[v] = struct{}{}
		}
	}
	add(seatID)
	add(personaID)
	for _, p := range personaIDs {
		add(p)
	}
	return tokens
}

func isValidSafetyClass(sc string) bool {
	switch sc {
	case SafetyClassReversible, SafetyClassDestructive, SafetyClassPermission, SafetyClassCredential, SafetyClassPublishing, SafetyClassScopeChange:
		return true
	default:
		return false
	}
}

func parseTimestamp(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errfmt.Errorf("expected RFC3339 or YYYY-MM-DD timestamp")
}

func containsFold(items []string, target string) bool {
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item), strings.TrimSpace(target)) {
			return true
		}
	}
	return false
}

func cleanStringSlice(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func stringSliceFromAny(v any) []string {
	switch x := v.(type) {
	case []string:
		return cleanStringSlice(x)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return cleanStringSlice(out)
	default:
		return nil
	}
}
