package scheduler

import (
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/convergerollup"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/quality"
)

// CEFDiamondMeasureResult is the CEF diamond evaluation-surface payload for convergence measure.
// Distinct from TestBundleConvergenceSnapshot so health.jsonl ticks stay untwinned.
type CEFDiamondMeasureResult struct {
	EvaluationSurfaceID             string         `json:"evaluation_surface_id"`
	MatrixName                      string         `json:"matrix_name"`
	CSVPath                         string         `json:"csv_path"`
	DeltaAssessment                 string         `json:"delta_assessment"`
	PrimaryMeasurementOutcome       string         `json:"primary_measurement_outcome"`
	PrimaryMeasurementOutcomeDetail string         `json:"primary_measurement_outcome_detail"`
	LastMeasurementAt               string         `json:"last_measurement_at"`
	NextAction                      string         `json:"next_action"`
	ReadyForSessionCompletion       bool           `json:"ready_for_session_completion"`
	SessionCompletionBlockedReasons []string       `json:"session_completion_blocked_reasons,omitempty"`
	AfterStateSnapshot              map[string]any `json:"after_state_snapshot"`
	ObjectUpdateBody                map[string]any `json:"object_update_body"`
}

const (
	cefMatrixAliasDefault     = EvaluationSurfaceCEFDiamondScorecard
	cefColSeatRole            = "seat_role"
	cefColEnvelopeMin         = "envelope_min"
	cefColPackageComplete     = "package_complete"
	cefColFreezeSHA           = "freeze_sha"
	cefColAssessedAt          = "assessed_at"
	cefColRunID               = "run_id"
	cefSeatRoleEnvelope       = "envelope"
	cefPackageCompletePending = "pending"
	cefPackageCompleteYes     = "yes"
)

// BuildCEFDiamondMeasureResult loads the cef_diamond_scorecard matrix rows for sessionID and
// derives delta / completion gates from envelope_min vs thresholds.min_axis_grade.
func BuildCEFDiamondMeasureResult(projectRoot, sessionID string, thresholds map[string]any) (*CEFDiamondMeasureResult, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("project root required")
	}
	if strings.TrimSpace(sessionID) == emptyValue {
		return nil, errfmt.Errorf("session-id required for cef_diamond_scorecard measure")
	}
	res, err := quality.ResolveMatrixForCLI(projectRoot, cefMatrixAliasDefault, "", "", "")
	if err != nil {
		return nil, errfmt.Newf("resolve cef_diamond_scorecard matrix").Wrap(err)
	}
	refCol := strings.TrimSpace(res.SessionRefColumn)
	if refCol == emptyValue {
		refCol = "cvs_id"
	}
	rows, err := quality.QueryMatrixCSV(res.CSVPath, res.ProfilePath, res.Alias, nil, "", false, sessionID, refCol, 0, nil)
	if err != nil {
		return nil, errfmt.Newf("query cef_diamond_scorecard rows").Wrap(err)
	}
	minAxis := thresholdMinAxisGrade(thresholds)
	return cefMeasureFromRows(res.Alias, res.CSVPath, rows.Rows, minAxis)
}

func thresholdMinAxisGrade(thresholds map[string]any) int {
	const defaultMin = 4
	if thresholds == nil {
		return defaultMin
	}
	raw, ok := thresholds["min_axis_grade"]
	if !ok || raw == nil {
		return defaultMin
	}
	switch v := raw.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil {
			return n
		}
	}
	return defaultMin
}

type cefDiamondRowStats struct {
	lastCompleteEnv int
	lastCompleteSHA string
	lastCompleteAt  string
	haveComplete    bool
	pendingCount    int
	inflightSHA     string
	inflightSeats   []string
	matrixRowTotal  int
	matrixFullyDone int
}

type cefDiamondOutcome struct {
	blocked []string
	ready   bool
	delta   string
	outcome string
	detail  string
	next    string
}

func collectCEFDiamondRowStats(rows []map[string]string) cefDiamondRowStats {
	stats := cefDiamondRowStats{matrixRowTotal: len(rows)}
	for _, row := range rows {
		pkg := strings.ToLower(strings.TrimSpace(row[cefColPackageComplete]))
		role := strings.ToLower(strings.TrimSpace(row[cefColSeatRole]))
		if pkg == cefPackageCompleteYes || pkg == "na" {
			stats.matrixFullyDone++
		}
		if pkg == cefPackageCompletePending {
			stats.pendingCount++
			if stats.inflightSHA == emptyValue {
				stats.inflightSHA = strings.TrimSpace(row[cefColFreezeSHA])
			}
			if role != emptyValue && role != cefSeatRoleEnvelope {
				seat := strings.TrimSpace(row["agent_run_id"])
				if seat == emptyValue {
					seat = strings.TrimSpace(row[cefColRunID])
				}
				if seat != emptyValue {
					stats.inflightSeats = append(stats.inflightSeats, seat)
				}
			}
			continue
		}
		if role != cefSeatRoleEnvelope || pkg != cefPackageCompleteYes {
			continue
		}
		envStr := strings.TrimSpace(row[cefColEnvelopeMin])
		if envStr == emptyValue {
			continue
		}
		env, err := strconv.Atoi(envStr)
		if err != nil {
			continue
		}
		assessed := strings.TrimSpace(row[cefColAssessedAt])
		if !stats.haveComplete || assessed >= stats.lastCompleteAt {
			stats.haveComplete = true
			stats.lastCompleteEnv = env
			stats.lastCompleteAt = assessed
			stats.lastCompleteSHA = strings.TrimSpace(row[cefColFreezeSHA])
		}
	}
	return stats
}

func evaluateCEFDiamondOutcome(stats cefDiamondRowStats, minAxis int) cefDiamondOutcome {
	out := cefDiamondOutcome{
		blocked: make([]string, 0, 4),
		delta:   "unknown",
		outcome: string(convergerollup.MeasurementYieldsAmbiguousOutcome),
		detail:  "no complete envelope row for session",
		next:    "Fill CEF diamond matrix rows (dual-seat remesure) then re-run convergence measure",
	}
	switch {
	case stats.pendingCount > 0:
		out.blocked = append(out.blocked, "dual_seat_remesure_in_flight")
		if stats.haveComplete && stats.lastCompleteEnv < minAxis {
			out.blocked = append(out.blocked, "envelope_min_below_"+strconv.Itoa(minAxis))
			out.delta = "trending_toward"
			out.outcome = string(convergerollup.MeasurementYieldsDivergence)
			out.detail = "inflight remesure; last complete envelope_min below floor"
		} else {
			out.delta = "neutral"
			out.outcome = string(convergerollup.MeasurementYieldsAmbiguousOutcome)
			out.detail = "inflight remesure pending package_complete"
		}
		out.next = "Complete dual-seat CEF package for inflight freeze, objectify residuals, remesure"
	case stats.haveComplete && stats.lastCompleteEnv >= minAxis:
		out.ready = true
		out.delta = "trending_toward"
		out.outcome = string(convergerollup.MeasurementYieldsConvergence)
		out.detail = "envelope_min meets min_axis_grade"
		out.next = "Verify desired_end_state axes; VDS evaluate before session completion"
	case stats.haveComplete:
		out.blocked = append(out.blocked, "envelope_min_below_"+strconv.Itoa(minAxis))
		out.delta = "trending_away"
		out.outcome = string(convergerollup.MeasurementYieldsDivergence)
		out.detail = "last complete envelope_min below floor"
		out.next = "Remediate weakest diamond axes; remesure dual-seat until envelope_min>=" + strconv.Itoa(minAxis)
	default:
		out.blocked = append(out.blocked, "no_complete_envelope_row")
	}
	return out
}

func buildCEFDiamondAfterSnapshot(matrixName string, stats cefDiamondRowStats, out cefDiamondOutcome) map[string]any {
	after := map[string]any{
		convSugKeyEvaluationSurface:                     EvaluationSurfaceCEFDiamondScorecard,
		"evaluation_surface_id":                         EvaluationSurfaceCEFDiamondScorecard,
		"matrix_name":                                   matrixName,
		"matrix_row_total":                              stats.matrixRowTotal,
		"matrix_fully_done_rows":                        stats.matrixFullyDone,
		"package_complete_pending":                      stats.pendingCount,
		objects.FieldKeyReadyForSessionCompletion:       out.ready,
		convSugKeySessionCompletionBlockedReasons:       out.blocked,
		objects.FieldKeyNote:                            "Out of scope: scheduler test-bundle health.jsonl / failing fingerprints.",
		objects.FieldKeyPrimaryMeasurementOutcome:       out.outcome,
		objects.FieldKeyPrimaryMeasurementOutcomeDetail: out.detail,
	}
	if stats.haveComplete {
		after["last_complete_envelope_min"] = stats.lastCompleteEnv
		after["last_complete_freeze_sha"] = stats.lastCompleteSHA
		after["last_complete_assessed_at"] = stats.lastCompleteAt
	}
	if stats.pendingCount > 0 {
		after["inflight_freeze_sha"] = stats.inflightSHA
		if len(stats.inflightSeats) > 0 {
			after["inflight_seats"] = stats.inflightSeats
		}
	}
	return after
}

func cefMeasureFromRows(matrixName, csvPath string, rows []map[string]string, minAxis int) (*CEFDiamondMeasureResult, error) {
	stats := collectCEFDiamondRowStats(rows)
	out := evaluateCEFDiamondOutcome(stats, minAxis)
	after := buildCEFDiamondAfterSnapshot(matrixName, stats, out)

	measuredAt := stats.lastCompleteAt
	if measuredAt == emptyValue && stats.pendingCount > 0 {
		measuredAt = "inflight"
	}

	body := map[string]any{
		objects.FieldKeyDeltaAssessment:    out.delta,
		objects.FieldKeyLastMeasurementAt:  measuredAt,
		objects.FieldKeyAfterStateSnapshot: after,
		objects.FieldKeyNextAction:         out.next,
	}

	return &CEFDiamondMeasureResult{
		EvaluationSurfaceID:             EvaluationSurfaceCEFDiamondScorecard,
		MatrixName:                      matrixName,
		CSVPath:                         csvPath,
		DeltaAssessment:                 out.delta,
		PrimaryMeasurementOutcome:       out.outcome,
		PrimaryMeasurementOutcomeDetail: out.detail,
		LastMeasurementAt:               measuredAt,
		NextAction:                      out.next,
		ReadyForSessionCompletion:       out.ready,
		SessionCompletionBlockedReasons: out.blocked,
		AfterStateSnapshot:              after,
		ObjectUpdateBody:                body,
	}, nil
}
