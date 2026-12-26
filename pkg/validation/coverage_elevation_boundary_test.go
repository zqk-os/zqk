package validation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type boundaryStubValueValidator struct{}

func (boundaryStubValueValidator) Validate(_ context.Context, _ map[string]any, _ string, _ *ValidationOptions) (*ValidationResult, error) {
	return &ValidationResult{}, nil
}

func (boundaryStubValueValidator) Name() string { return "stub_val" }

func (boundaryStubValueValidator) SupportsFeature(string) bool { return false }

type boundaryFailingOutputHandler struct {
	writeErr error
	flushErr error
	closeErr error
}

func (h *boundaryFailingOutputHandler) Write(any) error { return h.writeErr }
func (h *boundaryFailingOutputHandler) Flush() error    { return h.flushErr }
func (h *boundaryFailingOutputHandler) Close() error    { return h.closeErr }

type boundaryFlushingWriter struct {
	buf      bytes.Buffer
	flushed  bool
	closed   bool
	writeErr error
	closeErr error
}

func (w *boundaryFlushingWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return w.buf.Write(p)
}

func (w *boundaryFlushingWriter) Flush() error {
	w.flushed = true
	return nil
}

func (w *boundaryFlushingWriter) Close() error {
	w.closed = true
	return w.closeErr
}

func TestEffortWallClock_EdgeAndInvertedBoundaries(t *testing.T) {
	t.Parallel()

	_, okOverflow := ParseEffortHours("9e999h")
	assert.False(t, okOverflow)

	_, okNil := parseObjectTime(nil, objects.FieldKeyStartedAt)
	assert.False(t, okNil)
	_, okBadTime := parseObjectTime(map[string]any{objects.FieldKeyStartedAt: "not-a-timestamp"}, objects.FieldKeyStartedAt)
	assert.False(t, okBadTime)

	wallNoEnd, okNoEnd, invNoEnd := effortWallSpanHours(map[string]any{
		objects.FieldKeyStartedAt: "2026-06-01T10:00:00Z",
	})
	assert.Zero(t, wallNoEnd)
	assert.False(t, okNoEnd)
	assert.False(t, invNoEnd)

	hugeFormatted := FormatEffortHours(float64(math.MaxInt) * 2)
	assert.True(t, strings.HasSuffix(hugeFormatted, "h"))

	invertedObj := map[string]any{
		objects.FieldKeyKind:         objects.KindBacklogItem,
		objects.FieldKeyStartedAt:    "2026-06-02T10:00:00Z",
		objects.FieldKeyCompletedAt:  "2026-06-01T10:00:00Z",
		objects.FieldKeyActualEffort: "4h",
	}
	wallStr, okWall := WallClockActualEffortString(invertedObj)
	assert.True(t, okWall)
	assert.Equal(t, "0h", wallStr)

	warnings := ValidateActualEffortWithinWallClock(invertedObj)
	require.Len(t, warnings, 1)
	assert.Equal(t, RuleActualEffortWallClock, warnings[0].Rule)

	invertedZero := map[string]any{
		objects.FieldKeyKind:         objects.KindBacklogItem,
		objects.FieldKeyStartedAt:    "2026-06-02T10:00:00Z",
		objects.FieldKeyCompletedAt:  "2026-06-01T10:00:00Z",
		objects.FieldKeyActualEffort: "0h",
	}
	assert.Empty(t, ValidateActualEffortWithinWallClock(invertedZero))

	noActual := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}
	assert.Empty(t, ValidateActualEffortWithinWallClock(noActual))
	assert.Empty(t, ValidateActualEffortWithinWallClock(map[string]any{
		objects.FieldKeyKind:         objects.KindBacklogItem,
		objects.FieldKeyActualEffort: "small",
	}))
	assert.Empty(t, ValidateActualEffortWithinWallClock(map[string]any{
		objects.FieldKeyKind:         objects.KindBacklogItem,
		objects.FieldKeyActualEffort: "2h",
	}))

	clamped, prevSmall, nextSmall := ClampActualEffortToWallClock(map[string]any{
		objects.FieldKeyActualEffort: "small",
	})
	assert.False(t, clamped)
	assert.Empty(t, prevSmall)
	assert.Empty(t, nextSmall)
	clampedNoSpan, prevNoSpan, nextNoSpan := ClampActualEffortToWallClock(map[string]any{
		objects.FieldKeyActualEffort: "2h",
	})
	assert.False(t, clampedNoSpan)
	assert.Empty(t, prevNoSpan)
	assert.Empty(t, nextNoSpan)
}

func TestPriorityCoercionAndTypeValidator_Boundaries(t *testing.T) {
	t.Parallel()

	reqObj := map[string]any{"priority": "high"}
	CoercePriority(objects.KindRequirement, reqObj)
	assert.Equal(t, "p1", reqObj["priority"])

	assert.NoError(t, ValidatePriority("", "high"))
	assert.Error(t, ValidatePriority("", "nonsense-priority"))
	assert.NoError(t, ValidatePriority(objects.KindRequirement, "p1"))

	assert.True(t, validateReferenceType(nil))
	assert.False(t, validateReferenceType(123))
	assert.False(t, validateReferenceType("   "))
	assert.True(t, validateReferenceType("GOAL-1"))

	assert.False(t, validateFloatType(nil))
	assert.False(t, validateFloatType("1.5"))
	assert.True(t, validateFloatType(float32(1.5)))

	type nonTimeStruct struct{ A int }
	assert.False(t, validateDateTimeType(nonTimeStruct{A: 1}))
	assert.True(t, validateDateTimeType(time.Now()))
}

func TestFieldValidators_BoundaryCases(t *testing.T) {
	t.Parallel()

	_, okSmallInt64 := resolveStringForPatternValidationWithField("created_at", int64(42))
	assert.False(t, okSmallInt64)
	_, okBadFrac := normalizeUnixTimestampStringForDateTimeField("created_at", "1735689600.5")
	assert.False(t, okBadFrac)
	_, okEmptyTs := normalizeUnixTimestampStringForDateTimeField("created_at", "   ")
	assert.False(t, okEmptyTs)
	_, okNonDigitTs := normalizeUnixTimestampStringForDateTimeField("created_at", "173568960a")
	assert.False(t, okNonDigitTs)
	_, okLowRangeTs := normalizeUnixTimestampStringForDateTimeField("created_at", "0000000001")
	assert.False(t, okLowRangeTs)

	_, okEmptyVer := normalizeSchemaVersionString("   ")
	assert.False(t, okEmptyVer)
	_, okTooManyParts := normalizeSchemaVersionString("1.2.3.4")
	assert.False(t, okTooManyParts)
	_, okBlankPart := normalizeSchemaVersionString("1..2")
	assert.False(t, okBlankPart)
	_, okAlphaPart := normalizeSchemaVersionString("1.a.2")
	assert.False(t, okAlphaPart)

	assert.Equal(t, "0.0.0", formatSchemaVersionFromFloat(-1.0))
	assert.Equal(t, "999.0.0", formatSchemaVersionFromFloat(1000.0))

	errSlice := ValidateRequiredField("tags", []string{}, true, true)
	require.NotNil(t, errSlice)
	assert.Equal(t, "minCount", errSlice.Rule)

	errMap := ValidateRequiredField("meta", map[string]any{}, true, true)
	require.NotNil(t, errMap)
	assert.Equal(t, "minCount", errMap.Rule)

	assert.Nil(t, ValidateEnumField("status", "any", nil))
	assert.Equal(t, "", formatEnumValues(nil))

	assert.True(t, IsFieldRequired(map[string]any{
		"validation": map[string]any{"required": true},
	}))
	assert.False(t, IsFieldRequired(map[string]any{
		"validation": map[string]any{"required": false},
	}))
}

func TestBucketingStrategyValidator_BoundaryCases(t *testing.T) {
	t.Parallel()

	errsNonArray := ValidateBucketingStrategy(map[string]any{
		objects.FieldKeyStrategyType: "state",
		objects.FieldKeyField:        "status",
		objects.FieldKeyAppliesTo:    "not-a-slice",
		objects.FieldKeyEnabled:      "not-a-bool",
	})
	assert.NotEmpty(t, errsNonArray)

	errsItems := ValidateBucketingStrategy(map[string]any{
		objects.FieldKeyStrategyType: "state",
		objects.FieldKeyField:        "status",
		objects.FieldKeyAppliesTo:    []any{123, "nonexistent_kind_xyz_boundary"},
		objects.FieldKeyArchiveStrategy: map[string]any{
			objects.FieldKeyEnabled: true,
			"tier_progression": []any{
				"not-a-map",
				map[string]any{
					objects.FieldKeyTier: "",
					"duration":           "12345",
				},
			},
		},
	})
	assert.GreaterOrEqual(t, len(errsItems), 4)
	assert.False(t, isValidDuration("12345"))
	assert.True(t, isValidDuration("0"))
	assert.True(t, isValidDuration("30d"))
}

func TestValidatorRegistryAndConfigLoaders_Boundaries(t *testing.T) {
	t.Parallel()

	assert.True(t, nilValidatorInterface(nil))
	assert.False(t, nilValidatorInterface(boundaryStubValueValidator{}))

	var nilGV *GoValidator
	regNilDefault := NewValidatorRegistryWithDefault(nilGV)
	assert.Nil(t, regNilDefault.Get(""))
	assert.Nil(t, regNilDefault.Get("missing"))

	regEmpty := &ValidatorRegistry{
		validators:       map[string]Validator{},
		defaultValidator: "absent",
	}
	assert.Nil(t, regEmpty.Get("missing"))

	tmpDir := t.TempDir()
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badYAML, []byte("validation: [invalid"), paths.FilePerm600))

	tcBad := parseValidationTimeoutConfigFile(badYAML)
	assert.Equal(t, 5, tcBad.DefaultSeconds)

	nestedStuck := filepath.Join(tmpDir, "nested_stuck.yaml")
	nestedYAML := "validation:\n  per_object_timeout:\n    default_seconds: 9\n    stuck_timeout_seconds: 45\n    kind_overrides:\n      goal: 12\n"
	require.NoError(t, fileutil.WriteFile(nestedStuck, []byte(nestedYAML), paths.FilePerm600))
	tcNested := parseValidationTimeoutConfigFile(nestedStuck)
	assert.Equal(t, 45*time.Second, tcNested.StuckTimeout())
	assert.Equal(t, 12*time.Second, tcNested.TimeoutForKind("goal"))

	var nilTC *ValidationTimeoutConfig
	assert.Equal(t, 30*time.Second, nilTC.StuckTimeout())
	zeroTC := &ValidationTimeoutConfig{DefaultSeconds: 0}
	assert.Equal(t, 5*time.Second, zeroTC.TimeoutForKind("goal"))

	tierMissing := parseValidationTierConfigFile(filepath.Join(tmpDir, "missing.yaml"))
	assert.NotEmpty(t, tierMissing.BlockingTiers)
	tierBad := parseValidationTierConfigFile(badYAML)
	assert.NotEmpty(t, tierBad.BlockingTiers)
	emptyTierPath := filepath.Join(tmpDir, "empty_tier.yaml")
	require.NoError(t, fileutil.WriteFile(emptyTierPath, []byte("validation:\n  tier_config:\n    blocking_tiers: []\n"), paths.FilePerm600))
	tierEmpty := parseValidationTierConfigFile(emptyTierPath)
	assert.Equal(t, []int{1, 2}, tierEmpty.BlockingTiers)
}

func TestNamespacesAndPathsConfig_Boundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badYAML, []byte("namespaces: [invalid"), paths.FilePerm600))

	nsMissing := parseNamespacesConfigFile(filepath.Join(tmpDir, "absent.yaml"))
	assert.NotEmpty(t, nsMissing.DefaultNamespace)
	nsBad := parseNamespacesConfigFile(badYAML)
	assert.NotEmpty(t, nsBad.DefaultNamespace)

	nsCustomLayer := &NamespacesConfig{NamespaceLayers: []string{"custom"}}
	nsCustomLayer.validate()
	assert.Equal(t, "custom:kernel", nsCustomLayer.DefaultNamespace)
	assert.Equal(t, "custom", nsCustomLayer.SystemOrigin)
	assert.Equal(t, "custom", nsCustomLayer.ProjectOrigin)

	nsBlank := &NamespacesConfig{}
	assert.Equal(t, []string{namespaceLayerZQK, namespaceLayerDomain, namespaceLayerIntegration}, nsBlank.GetNamespaceLayers())
	assert.Contains(t, nsBlank.GetNamespaceValidationPattern(), "zqk|domain|integration")
	assert.Equal(t, namespaceLayerZQK, nsBlank.GetSystemOrigin())
	assert.Equal(t, namespaceLayerZQK, nsBlank.GetProjectOrigin())
	nsBlank.validate()
	assert.Equal(t, "zqk:kernel", nsBlank.DefaultNamespace)

	nsRules := &NamespacesConfig{
		InferenceRules: []NamespaceInferenceRule{
			{Pattern: "[invalid-regex", Namespace: "zqk:bad"},
			{Pattern: "^custom_static$", NamespaceTemplate: "integration:static_fixed"},
		},
	}
	assert.Equal(t, "integration:static_fixed", nsRules.GetNamespaceForKind("custom_static"))
	assert.Equal(t, DefaultNamespaceKernel, nsRules.GetNamespaceForKind("totally_unknown"))

	pMissing := parsePathsConfigFile(filepath.Join(tmpDir, "missing_paths.yaml"))
	assert.NotEmpty(t, pMissing.Paths)
	pBad := parsePathsConfigFile(badYAML)
	assert.NotEmpty(t, pBad.Paths)

	pEmpty := &PathsConfig{}
	pEmpty.validate()
	assert.NotNil(t, pEmpty.Paths)
	assert.NotEmpty(t, pEmpty.SearchStrategy.RelativePaths)
	assert.Equal(t, "", pEmpty.FindPath("nonexistent_key"))
	assert.False(t, pEmpty.isValidPath(filepath.Join(tmpDir, "nope"), "object_specs"))
	assert.False(t, pEmpty.isValidPath(tmpDir, "some_config"))
	assert.True(t, pEmpty.isValidPath(tmpDir, "object_specs"))
	assert.True(t, pEmpty.isValidPath(badYAML, "paths_config"))
	assert.False(t, pEmpty.isValidPath(badYAML, "unrecognized_key"))
}

func TestStateCacheFingerprint_Boundaries(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", executableFingerprintForPath(""))
	missing := filepath.Join(t.TempDir(), "does-not-exist-zqk")
	assert.Equal(t, missing, executableFingerprintForPath(missing))

	dir := t.TempDir()
	// Directory open succeeds on Unix, Read fails -> fallback to "static" if build info absent.
	assert.NotEmpty(t, binaryBuildIdentifier(dir))
	assert.NotEmpty(t, binaryBuildIdentifier(missing))

	relEmptyRoot := validationFingerprintRelPaths("")
	assert.NotEmpty(t, relEmptyRoot)

	valDir := filepath.Join(dir, "pkg", "validation")
	require.NoError(t, fileutil.MkdirAll(valDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(valDir, "._sidecar.go"), []byte("x"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(valDir, "sample_test.go"), []byte("package validation"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(valDir, "sample.go"), []byte("package validation"), paths.FilePerm600))

	rels := validationFingerprintRelPaths(dir)
	assert.Contains(t, rels, "pkg/validation/sample.go")
	assert.NotContains(t, rels, "pkg/validation/._sidecar.go")
	assert.NotContains(t, rels, "pkg/validation/sample_test.go")
}

func TestMetrics_ErrorAndDurationBoundaries(t *testing.T) {
	t.Parallel()

	m := NewValidationMetrics()
	assert.Equal(t, 0.0, m.GetContentionRate())
	assert.Equal(t, 0.0, m.GetTimeoutRate())

	m.ValidatedObjects = 5
	m.TotalDuration = "0s"
	m.StartTime = time.Now().Add(-2 * time.Second)
	summary := m.String()
	assert.Contains(t, summary, "5 validated")

	m.ObjectsPerSecond = math.NaN()
	_, snapErr := m.JSONSnapshot()
	assert.Error(t, snapErr)

	mSaveBad := NewValidationMetrics()
	mSaveBad.PeakMemoryMB = math.NaN()
	assert.Error(t, mSaveBad.Save(filepath.Join(t.TempDir(), "metrics.json")))

	mSaveDir := NewValidationMetrics()
	assert.Error(t, mSaveDir.Save(t.TempDir()))
}

func TestOverlayDSL_BoundaryBranches(t *testing.T) {
	t.Parallel()

	gv := NewGoValidator()

	h, m := evalOverlayFieldStage(map[string]any{"reason": ""}, "field_cleared", "obj:reason", gv)
	assert.True(t, h)
	assert.True(t, m)

	h, m = evalOverlayFieldStage(map[string]any{}, "field_matches", "priority:^high$", gv)
	assert.True(t, h)
	assert.False(t, m)

	h, m = evalTitleBodyCohesion(map[string]any{
		objects.FieldKeyTitle:            "Storage Engine Cache Integrity",
		objects.FieldKeyProblemStatement: "Storage engine cache integrity fails when stale index entries remain on disk after updates.",
	}, "1")
	assert.True(t, h)
	assert.True(t, m)

	h, m = evalAtLeastConstraint(map[string]any{"tag": []string{"a"}}, "0:tags", nil)
	assert.True(t, h)
	assert.True(t, m)
	h, m = evalAtLeastConstraint(map[string]any{"tag": "single"}, "bad:tags", nil)
	assert.True(t, h)
	assert.True(t, m)

	h, m = evalOverlayWorkflowStage(nil, map[string]any{}, nil, "tdd_test_red_phase", "")
	assert.True(t, h)
	assert.True(t, m)
	h, m = evalOverlayWorkflowStage(nil, map[string]any{}, nil, "link_back", "a:b")
	assert.True(t, h)
	assert.True(t, m)
	h, m = evalOverlayWorkflowStage(nil, map[string]any{}, nil, "unknown_workflow_stage", "")
	assert.False(t, h)
	assert.False(t, m)

	h, m = evalOverlayWorkflowStage(gv, map[string]any{
		objects.FieldKeyCriteriaRefs: []string{"CRIT-1"},
	}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "validated", nil },
	}, "linked_criteria_validated_or_complete", "")
	assert.True(t, h)
	assert.True(t, m)

	h, m = evalOverlayWorkflowStage(gv, map[string]any{
		objects.FieldKeyVisionRef: "VIS-1",
	}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "draft", nil },
	}, "active_ref", "vision_ref")
	assert.True(t, h)
	assert.False(t, m)

	h, m = evalCodeEvidenceStage(nil, map[string]any{}, nil, "branch_is_ancestor_of_trunk")
	assert.True(t, h)
	assert.True(t, m)
	h, m = evalCodeEvidenceStage(nil, map[string]any{}, nil, "machine_checkable_closure_evidence")
	assert.True(t, h)
	assert.True(t, m)
}

func TestOverlayDSL_RoleIsBoundaries(t *testing.T) {
	t.Parallel()

	gv := NewGoValidator()
	h, m := evalRoleIs(gv, map[string]any{
		objects.FieldKeyID:     "GOAL-100",
		objects.FieldKeyStatus: "complete",
	}, objects.LifecycleRoleTerminal)
	assert.True(t, h)
	assert.True(t, m)

	h, m = evalRoleIs(nil, map[string]any{
		objects.FieldKeyID:     "GOAL-100",
		objects.FieldKeyStatus: "active",
	}, "nonexistent_role_xyz")
	assert.True(t, h)
	assert.False(t, m)

	h, m = evalRoleIs(nil, map[string]any{
		objects.FieldKeyKind:   "unknown_custom_kind",
		objects.FieldKeyStatus: "draft",
	}, "active")
	assert.True(t, h)
	assert.False(t, m)
}

func TestPreconditionPipeline_StageAndLookupBoundaries(t *testing.T) {
	t.Parallel()

	gv := NewGoValidator()

	met, rec := gv.EvaluatePrecondition("", map[string]any{}, nil)
	assert.True(t, met)
	assert.False(t, rec)

	met, rec = gv.EvaluatePrecondition("field_nonempty:title", map[string]any{"title": "ok"}, nil)
	assert.True(t, met)
	assert.True(t, rec)

	// Non-payload passthrough and nil gv/Outcome handling.
	out, err := lifecyclePrecondNormalize(&pipeline.Context{}, "not-payload")
	require.NoError(t, err)
	assert.Equal(t, "not-payload", out)
	out, err = lifecyclePrecondDecide(&pipeline.Context{}, "not-payload")
	require.NoError(t, err)
	assert.Equal(t, "not-payload", out)
	out, err = lifecyclePrecondFinalize(&pipeline.Context{}, "not-payload")
	require.NoError(t, err)
	assert.Equal(t, "not-payload", out)

	p := &lifecyclePrecondPayload{normalized: "field_nonempty:title", obj: map[string]any{"title": "hi"}}
	_, err = lifecyclePrecondDecide(&pipeline.Context{}, p)
	require.NoError(t, err)
	assert.True(t, p.met)
	pctxNilOutcome := &pipeline.Context{}
	_, err = lifecyclePrecondFinalize(pctxNilOutcome, p)
	require.NoError(t, err)
	assert.Equal(t, true, pctxNilOutcome.Outcome[pipeline.OutcomeKeyFinalizeDone])

	// Formal criteria_active_test_case rule on non-criteria vs criteria.
	metNonCrit, recNonCrit := gv.EvaluatePrecondition(PrecondActiveTestCaseRefLinked, map[string]any{
		objects.FieldKeyKind: objects.KindGoal,
	}, &ValidationOptions{})
	assert.False(t, metNonCrit)
	assert.True(t, recNonCrit)

	metCrit, recCrit := gv.EvaluatePrecondition(PrecondActiveTestCaseRefLinked, map[string]any{
		objects.FieldKeyKind:         objects.KindCriteria,
		objects.FieldKeyTestCaseRefs: []string{"TST-1"},
	}, &ValidationOptions{})
	assert.True(t, metCrit)
	assert.True(t, recCrit)

	// Machine-checkable closure evidence rule match.
	h, metMach := evalMachineCheckableStage(gv, "green fingerprint required", map[string]any{}, &ValidationOptions{})
	assert.True(t, h)
	assert.False(t, metMach)

	// Link-back parse and alignment boundaries.
	_, _, okParse := parseLinkBackFields("no separator here")
	assert.False(t, okParse)
	_, _, okMissingField := parseLinkBackFields("alpha belongs to beta")
	assert.False(t, okMissingField)
	hLB, metLB := evalLinkBackStage(gv, "alpha belongs to beta", map[string]any{}, nil)
	assert.False(t, hLB)
	assert.False(t, metLB)

	assert.True(t, gv.linkBackAligned("milestone_refs", "goal_refs", map[string]any{
		"goal_refs": []string{"GOAL-1"},
	}, nil))
	assert.False(t, skipLinkBackChild("MIL-1", &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "", errors.New("boom") },
	}))
	assert.False(t, gv.linkBackAligned("milestone_refs", "goal_refs", map[string]any{
		"goal_refs":      []string{"GOAL-1"},
		"milestone_refs": []string{"MIL-1"},
	}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "active", nil },
		ObjectLookup: func(string) (map[string]any, error) {
			return map[string]any{"goal_refs": []string{"GOAL-OTHER"}}, nil
		},
	}))
}

func TestPreconditionPipeline_TDDAndRequirementVerification(t *testing.T) {
	t.Parallel()

	gv := NewGoValidator()

	assert.Equal(t, []string{objects.FieldKeyPriorityPlanRef}, collectActiveRefFields("active priority_plan"))
	assert.False(t, gv.checkTDDTestRedPhase(map[string]any{}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "active", nil },
	}))
	assert.False(t, gv.criteriaHasReadyTestCase("", &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "active", nil },
	}))
	assert.True(t, gv.criteriaHasReadyTestCase("CRIT-1", &ValidationOptions{
		ObjectStatusLookup: func(id string) (string, error) {
			if id == "TST-BAD" {
				return "", errors.New("missing")
			}
			return "active", nil
		},
		ObjectLookup: func(string) (map[string]any, error) {
			return map[string]any{"test_case_refs": []string{"NOT-TST", "TST-BAD", "TST-OK"}}, nil
		},
	}))

	assert.True(t, gv.checkCriteriaLinkedToActiveTestCase(map[string]any{
		objects.FieldKeyID: "CRIT-REV",
	}, &ValidationOptions{
		DependentsLookup: func(string) []string { return []string{"TST-REV"} },
	}))

	// Requirement completion verification branches.
	assert.False(t, gv.checkRequirementCompletionVerified(map[string]any{}, nil))

	reqObj := map[string]any{
		objects.FieldKeyID:            "REQ-1",
		objects.FieldKeyMilestoneRefs: []string{"MIL-ERR"},
		objects.FieldKeyCriteriaRefs:  []string{"CRIT-1"},
		objects.FieldKeyTestCaseRefs:  []string{"TST-ARCH", "  "},
	}
	assert.True(t, gv.checkRequirementCompletionVerified(reqObj, &ValidationOptions{
		ObjectStatusLookup: func(id string) (string, error) {
			switch id {
			case "MIL-ERR":
				return "", errors.New("not found")
			case "CRIT-1":
				return "validated", nil
			case "TST-ARCH":
				return "archived", nil
			default:
				return "complete", nil
			}
		},
	}))

	assert.False(t, gv.checkRequirementCompletionVerified(reqObj, &ValidationOptions{
		ObjectStatusLookup: func(id string) (string, error) {
			if id == "CRIT-1" {
				return "validated", nil
			}
			return "", errors.New("lookup error")
		},
	}))

	ids := gv.collectLinkedTestCaseIDs(map[string]any{
		objects.FieldKeyID: "REQ-2",
	}, &ValidationOptions{
		DependentsLookup: func(string) []string { return []string{"GOAL-1", "TST-99"} },
	})
	assert.Equal(t, []string{"TST-99"}, ids)
}

func TestGoValidatorCustom_ComposedAndDynamicRuleBoundaries(t *testing.T) {
	t.Parallel()

	gv := NewGoValidator()
	ctx := context.Background()

	assert.Nil(t, validateFromComposedDefinition(ctx, "", gv, map[string]any{}, nil))
	assert.Nil(t, composeObjectLookup(nil))
	assert.Nil(t, composeObjectLookup(&ValidationOptions{}))

	lookupErr := composeObjectLookup(&ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "", errors.New("status fail") },
	})
	_, err := lookupErr("OBJ-1")
	assert.Error(t, err)

	lookupBlank := composeObjectLookup(&ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "   ", nil },
	})
	_, err = lookupBlank("OBJ-1")
	assert.Error(t, err)

	lookupNotFound := composeObjectLookup(&ValidationOptions{
		ObjectLookup: func(string) (map[string]any, error) { return nil, errors.New("miss") },
	})
	_, err = lookupNotFound("OBJ-1")
	assert.Error(t, err)

	// evaluateDynamicRule with nil params and unknown rule type.
	assert.Nil(t, gv.evaluateDynamicRule(map[string]any{
		objects.FieldKeyID:       "RULE-1",
		objects.FieldKeyRuleType: "unknown_type",
	}, map[string]any{}, nil))

	fpErrs := evaluateFieldPresence(gv, nil, map[string]any{}, nil, "R-FP", map[string]any{
		objects.FieldKeyFieldName: "summary",
	})
	require.Len(t, fpErrs, 1)

	arErrs := evaluateActiveReference(gv, nil, map[string]any{
		"goal_ref": "GOAL-1",
	}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "draft", nil },
	}, "R-AR", map[string]any{"reference_field": "goal_ref"})
	require.Len(t, arErrs, 1)

	alErrs := evaluateAlignment(gv, nil, map[string]any{
		"goal_refs":      []string{"GOAL-1"},
		"milestone_refs": []string{"MIL-DRAFT", "MIL-MISMATCH", "MIL-OK"},
	}, &ValidationOptions{
		ObjectStatusLookup: func(id string) (string, error) {
			if id == "MIL-DRAFT" {
				return "draft", nil
			}
			return "active", nil
		},
		ObjectLookup: func(id string) (map[string]any, error) {
			if id == "MIL-OK" {
				return map[string]any{"goal_refs": []string{"GOAL-1"}}, nil
			}
			return map[string]any{"goal_refs": []string{"GOAL-OTHER"}}, nil
		},
	}, "R-AL", map[string]any{"child_field": "milestone_refs", "parent_field": "goal_refs"})
	require.Len(t, alErrs, 1)

	assert.Nil(t, gv.validateCustomWarnings(ctx, objects.KindGoal, map[string]any{}, nil))
}

func TestIDValidatorValidation_AndNamespaceRegistry_Boundaries(t *testing.T) {
	t.Parallel()

	v := NewIDValidator(t.TempDir())
	v.patterns["custom_pref_only"] = &IDPatternConfig{Kind: "custom_pref_only", Prefixes: []string{"CP-"}}
	v.patterns["custom_pat_only"] = &IDPatternConfig{Kind: "custom_pat_only", Pattern: `^PAT-\d+$`}
	v.patterns["custom_empty"] = &IDPatternConfig{Kind: "custom_empty"}
	v.patterns["custom_bad_pat"] = &IDPatternConfig{Kind: "custom_bad_pat", Pattern: "[bad"}
	v.patterns[objects.KindAccount] = &IDPatternConfig{Kind: objects.KindAccount, Pattern: "[bad"}

	assert.Equal(t, `^PAT-\d+$`, v.GetPattern("custom_pat_only"))
	assert.Equal(t, "", v.GetPattern("nonexistent_kind"))

	var nilV *IDValidator
	assert.False(t, nilV.HasLoadedPattern("goal"))
	assert.Equal(t, "", nilV.InferKindFast("GOAL-1"))
	assert.Equal(t, "", v.InferKindFast(""))
	assert.Equal(t, "goal", v.InferKindFast("zqk:kernel:goal:GOAL-1"))

	okPref, errPref := v.validateActualID("WRONG-1", v.patterns["custom_pref_only"])
	require.NoError(t, errPref)
	assert.False(t, okPref)

	okPat, errPat := v.validateActualID("PAT-42", v.patterns["custom_pat_only"])
	require.NoError(t, errPat)
	assert.True(t, okPat)

	okEmpty, errEmpty := v.validateActualID("ANYTHING", v.patterns["custom_empty"])
	require.NoError(t, errEmpty)
	assert.True(t, okEmpty)

	_, errBadPat := v.validateActualID("PAT-1", v.patterns["custom_bad_pat"])
	assert.Error(t, errBadPat)

	_, errBadAcc := v.validateAccountID("ACC-1", v.patterns[objects.KindAccount])
	assert.Error(t, errBadAcc)

	assert.Error(t, v.validateColonFormat("badlayer:sub:OBJ-1"))
	assert.NoError(t, v.validateColonFormat("nocolon"))

	// NamespaceRegistry boundary checks.
	assert.Empty(t, loadSpecNamespaceOverlays(""))
	assert.Empty(t, cloneStringMap(nil))

	specDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(specDir, "subdir"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(specDir, "ignore.txt"), []byte("hi"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(specDir, "bad.yaml"), []byte("namespace: [bad"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(specDir, "ns_field.yaml"), []byte("namespace: domain:custom\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(specDir, "field_def.yaml"), []byte("fields:\n  namespace_id:\n    validation:\n      default: integration:svc\n"), paths.FilePerm600))

	overlays := loadSpecNamespaceOverlays(specDir)
	assert.Equal(t, "domain:custom", overlays["ns_field"])
	assert.Equal(t, "integration:svc", overlays["field_def"])
	assert.Equal(t, "", namespaceFromSpecFile(filepath.Join(specDir, "missing.yaml"), "k"))

	nr := NewNamespaceRegistry(specDir)
	assert.Equal(t, "", nr.GetParentNamespace("single"))
	assert.Equal(t, "zqk:kernel", nr.GetParentNamespace("zqk:kernel:cli"))
	assert.True(t, nr.IsSubordinateOf("zqk:kernel:cli", "zqk:kernel"))
	assert.Equal(t, "domain:custom", nr.GetNamespaceForKind("ns_field"))
}

func newBoundaryTestAsyncValidator(t *testing.T, workers int) (*AsyncValidator, string) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Cleanup(func() { StopSharedValidationCacheForTest(tmpDir) })
	av := NewAsyncValidator(context.Background(), tmpDir, workers, time.Minute)
	t.Cleanup(func() {
		assert.NoError(t, av.Stop())
	})
	return av, tmpDir
}

func TestAsyncValidatorWorker_HelpersAndFallbacks(t *testing.T) {
	t.Parallel()

	av, tmpDir := newBoundaryTestAsyncValidator(t, 2)

	// readValidationInput negative seek offset error.
	segFile := filepath.Join(tmpDir, "seg.jsonl")
	require.NoError(t, fileutil.WriteFile(segFile, []byte(`{"created_at":"2026-01-01T00:00:00Z"}`+"\n"), paths.FilePerm600))
	_, seekErr := readValidationInput(segFile + "::-5")
	assert.Error(t, seekErr)

	// decodeStreamValidationTimestamps boundaries.
	badJSON := []byte("{invalid")
	assert.Equal(t, badJSON, decodeStreamValidationTimestamps(badJSON))
	strTS := []byte(`{"created_at":"2026-01-01T00:00:00Z"}`)
	assert.Equal(t, strTS, decodeStreamValidationTimestamps(strTS))

	// handleSemaphoreFull: both warn (non-draining queue) and debug (initial sample) paths.
	eventFired := 0
	av.eventCallback = func(string, string, string, map[string]any, string) { eventFired++ }
	av.lastSemaphoreFullQueueSize = 0
	av.handleSemaphoreFull(ValidationTask{ObjectID: "GOAL-1", ObjectKind: objects.KindGoal, Priority: 2})
	assert.Equal(t, 0, eventFired)
	av.lastSemaphoreFullQueueSize = 1
	av.handleSemaphoreFull(ValidationTask{ObjectID: "GOAL-2", ObjectKind: objects.KindGoal, Priority: 2})
	assert.Equal(t, 1, eventFired)

	// waitForTaskOrIdle: idle timeout shutdown path and shutdown channel path.
	taskIdle, stopIdle := av.waitForTaskOrIdle(1, time.Now().Add(-asyncValidatorIdleTimeout-time.Second), time.Now(), 1, 0)
	assert.Nil(t, taskIdle)
	assert.True(t, stopIdle)

	avClosed := NewAsyncValidator(context.Background(), tmpDir, 1, time.Minute)
	close(avClosed.shutdown)
	taskShut, stopShut := avClosed.waitForTaskOrIdle(2, time.Now(), time.Now(), 0, 0)
	assert.Nil(t, taskShut)
	assert.True(t, stopShut)
	avClosed.cancel()
}

func TestAsyncValidatorWorker_CASFallbackAndTimeoutResolution(t *testing.T) {
	t.Parallel()

	av, tmpDir := newBoundaryTestAsyncValidator(t, 2)

	// resolveMissingCASBlob: empty projectRoot & unknown kind.
	avNoRoot := &AsyncValidator{projectRoot: ""}
	_, okNoRoot := avNoRoot.resolveMissingCASBlob(&ValidationTask{ObjectKind: objects.KindGoal}, "x.yaml")
	assert.False(t, okNoRoot)
	_, okBadKind := av.resolveMissingCASBlob(&ValidationTask{ObjectKind: "unknown_kind_xyz"}, "x.yaml")
	assert.False(t, okBadKind)

	hashName := strings.Repeat("a", 64) + ".yaml"
	goalDir := datacell.CellCASPrimaryDir(tmpDir, objects.GetDirectoryFromKind(objects.KindGoal))
	require.NoError(t, fileutil.MkdirAll(goalDir, paths.DirPerm755))

	// Legacy location hit.
	legacyFile := filepath.Join(goalDir, hashName)
	require.NoError(t, fileutil.WriteFile(legacyFile, []byte("id: GOAL-LEGACY\n"), paths.FilePerm600))
	taskLegacy := ValidationTask{
		ObjectID:   "GOAL-LEGACY",
		ObjectKind: objects.KindGoal,
		FilePath:   filepath.Join(tmpDir, "missing", hashName),
	}
	data, readErr, err := av.readValidationInputWithCASFallback(&taskLegacy)
	require.NoError(t, err)
	require.NoError(t, readErr)
	assert.Contains(t, string(data), "GOAL-LEGACY")
	require.NoError(t, fileutil.Remove(legacyFile))

	// Bucketed location hit (plus non-dir file & non-bucket dir skipped).
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalDir, "stray.txt"), []byte("x"), paths.FilePerm600))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(goalDir, "not_a_bucket_dir"), paths.DirPerm755))
	bucketDir := filepath.Join(goalDir, "2026-12")
	require.NoError(t, fileutil.MkdirAll(bucketDir, paths.DirPerm755))
	bucketFile := filepath.Join(bucketDir, hashName)
	require.NoError(t, fileutil.WriteFile(bucketFile, []byte("id: GOAL-BUCKET\n"), paths.FilePerm600))

	taskBucket := ValidationTask{
		ObjectID:   "GOAL-BUCKET",
		ObjectKind: objects.KindGoal,
		FilePath:   filepath.Join(tmpDir, "missing", hashName),
	}
	dataBucket, okBucket := av.resolveMissingCASBlob(&taskBucket, hashName)
	assert.True(t, okBucket)
	assert.Contains(t, string(dataBucket), "GOAL-BUCKET")

	// resolveTimedOutValidation: reusable prior cached state vs full progress channel.
	av.stateCache.Set(&ValidationState{
		ObjectID:      "GOAL-REUSE",
		ObjectKind:    objects.KindGoal,
		LastValidated: time.Now(),
	})
	reused, rErr, rTimeout := av.resolveTimedOutValidation(ValidationTask{ObjectID: "GOAL-REUSE"}, time.Second, nil, errors.New("slow"))
	require.NoError(t, rErr)
	assert.False(t, rTimeout)
	require.NotNil(t, reused)

	avFull := NewAsyncValidator(context.Background(), tmpDir, 1, time.Minute, &AsyncValidatorConfig{ProgressChannelSize: 1})
	avFull.progressChan <- ValidationProgress{Status: "busy"}
	_, tErr, isTO := avFull.resolveTimedOutValidation(ValidationTask{ObjectID: "GOAL-FULL"}, time.Second, nil, errors.New("stuck"))
	assert.Error(t, tErr)
	assert.True(t, isTO)
	avFull.cancel()
}

func TestAsyncValidatorStopPipeline_AndCacheHelpers_Boundaries(t *testing.T) {
	t.Parallel()

	// Exercise noop metrics sink methods (0% coverage).
	var sink noopAsyncValidatorShutdownMetrics
	sink.RecordStage(context.Background(), "k", "s", time.Millisecond, nil)
	sink.RecordStageWithBuckets(context.Background(), "k", "s", time.Millisecond, nil, map[string]string{"a": "b"})

	tmpDir := t.TempDir()
	t.Cleanup(func() { StopSharedValidationCacheForTest(tmpDir) })

	av := NewAsyncValidator(context.Background(), tmpDir, 1, time.Minute)
	t.Cleanup(func() { av.cancel() })

	av.workerStates.Store(1, "busy")
	_, err := asyncValidatorStopStageLogShuttingDown(&pipeline.Context{}, &asyncValidatorStopPayload{
		av: av, workerTimeout: 5 * time.Millisecond,
	})
	require.NoError(t, err)

	// WaitWorkers timeout with populated workerStates.
	av.wg.Add(1)
	_, err = asyncValidatorStopStageWaitWorkers(&pipeline.Context{}, &asyncValidatorStopPayload{
		av: av, workerTimeout: 10 * time.Millisecond,
	})
	av.wg.Done()
	require.NoError(t, err)
	assert.True(t, av.workerStopTimedOut.Load())

	// WaitWorkers timeout with empty workerStates and activeWorkers > 0 (separate Bus/WG to avoid WaitGroup reuse).
	av2 := NewAsyncValidator(context.Background(), tmpDir, 1, time.Minute)
	t.Cleanup(func() { av2.cancel() })
	av2.activeWorkers.Store(1)
	av2.wg.Add(1)
	_, err = asyncValidatorStopStageWaitWorkers(&pipeline.Context{}, &asyncValidatorStopPayload{
		av: av2, workerTimeout: 10 * time.Millisecond,
	})
	av2.wg.Done()
	av2.activeWorkers.Store(0)
	require.NoError(t, err)
	assert.True(t, av2.workerStopTimedOut.Load())

	// PersistCache with stateCount > 0 capping saveTimeout + failing save path.
	badCacheDir := filepath.Join(tmpDir, "cache_as_dir")
	require.NoError(t, fileutil.MkdirAll(badCacheDir, paths.DirPerm755))
	av.stateCache = &ValidationStateCache{
		projectRoot: tmpDir,
		cacheFile:   badCacheDir,
		cache: map[string]*ValidationState{
			"GOAL-1": {ObjectID: "GOAL-1", ObjectKind: objects.KindGoal, LastValidated: time.Now()},
		},
	}
	_, err = asyncValidatorStopStagePersistCache(&pipeline.Context{}, &asyncValidatorStopPayload{
		av: av, cacheTimeout: 4 * time.Minute,
	})
	require.NoError(t, err)

	// AsyncValidator cache helper boundaries.
	assert.False(t, isReusablePriorValidationState(nil))
	assert.False(t, isReusablePriorValidationState(&ValidationState{
		Issues: []ValidationIssue{{Tier: 1}},
	}))
	assert.True(t, isReusablePriorValidationState(&ValidationState{
		Issues: []ValidationIssue{{Tier: 2}},
	}))

	hashDir := t.TempDir()
	objPath := filepath.Join(hashDir, "g.yaml")
	require.NoError(t, fileutil.WriteFile(objPath, []byte("id: GOAL-1\n"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(hashDir, ".goal.hashes"), []byte("{}"), paths.FilePerm600))
	assert.True(t, av.checkHashRegistryUpdated(objects.KindGoal, objPath, time.Now().Add(-time.Hour)))
	assert.False(t, av.checkHashRegistryUpdated("absent_kind", objPath, time.Now().Add(-time.Hour)))

	av.stateCache.Set(&ValidationState{
		ObjectID:      "GOAL-INTEG",
		ObjectKind:    objects.KindGoal,
		FilePath:      objPath,
		LastValidated: time.Now().Add(time.Minute),
		Issues:        []ValidationIssue{{Tier: 1, Category: "integrity"}},
	})
	assert.True(t, av.ShouldEnqueue("GOAL-INTEG", objects.KindGoal, objPath))
	av.stateCache.Set(&ValidationState{
		ObjectID:      "GOAL-REF",
		ObjectKind:    objects.KindGoal,
		FilePath:      objPath,
		LastValidated: time.Now().Add(time.Minute),
		Issues:        []ValidationIssue{{Tier: 1, Category: CategoryReference}},
	})
	assert.True(t, av.ShouldEnqueue("GOAL-REF", objects.KindGoal, objPath))
}

func TestStateCache_AndSharedCache_Boundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cache := NewValidationStateCache(tmpDir, 0)

	// commonPathPrefix edge cases.
	assert.Equal(t, "", commonPathPrefix([]string{"a/b.yaml", "noslash.yaml"}))
	assert.Equal(t, "a/", commonPathPrefix([]string{"a/x/1.yaml", "a/y/2.yaml"}))
	assert.Equal(t, "", commonPathPrefix([]string{"a/1.yaml", "b/2.yaml"}))

	// loadByKindRawLocked: prefix without trailing slash, invalid legacy JSON, empty/long IDs.
	rawByKind := map[string]json.RawMessage{
		objects.KindGoal:        json.RawMessage(`{"path_prefix":"dir/sub","entries":[{"id":"","path":"a.yaml"},{"id":"GOAL-1","path":"a.yaml"}]}`),
		objects.KindBacklogItem: json.RawMessage(`{"invalid_array":true}`),
	}
	cache.loadByKindRawLocked(rawByKind)
	_, okGoal := cache.Get("GOAL-1")
	assert.True(t, okGoal)

	// shouldSkipSaveLocked with empty byKind.
	assert.True(t, cache.shouldSkipSaveLocked(map[string]kindBucket{}))

	// loadFromDiskLocked & Save directory error paths.
	blockingFile := filepath.Join(tmpDir, "blocking_file")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), paths.FilePerm600))
	badDirCache := &ValidationStateCache{
		projectRoot: tmpDir,
		cacheFile:   filepath.Join(blockingFile, "sub", "cache.json"),
		cache: map[string]*ValidationState{
			"GOAL-1": {ObjectID: "GOAL-1", ObjectKind: objects.KindGoal, LastValidated: time.Now()},
		},
	}
	_, loadDirErr := badDirCache.loadFromDiskLocked()
	assert.Error(t, loadDirErr)
	assert.Error(t, badDirCache.Save())

	// loadFromDiskLocked read error when cacheFile is a directory.
	dirAsCacheFile := filepath.Join(tmpDir, "dir_cache_file")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirAsCacheFile, "child"), paths.DirPerm755))
	dirAsLockFile := dirAsCacheFile + paths.LockFileSuffix
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirAsLockFile, "child"), paths.DirPerm755))
	dirCache := &ValidationStateCache{
		projectRoot: tmpDir,
		cacheFile:   dirAsCacheFile,
		cache:       map[string]*ValidationState{},
	}
	_, readDirErr := dirCache.loadFromDiskLocked()
	assert.Error(t, readDirErr)
	dirCache.removeStaleCacheFiles()

	// Shared cache boundaries.
	assert.Nil(t, SharedValidationStateCache(""))
	assert.Nil(t, ApplySharedValidationCacheMaxAge("", time.Second))
	assert.NoError(t, EnsureValidationCacheReady(""))
	StopSharedValidationCacheForTest("")
	StopSharedValidationCacheForTest(filepath.Join(tmpDir, "never-registered"))

	sharedRoot := t.TempDir()
	t.Cleanup(func() { StopSharedValidationCacheForTest(sharedRoot) })
	assert.NoError(t, EnsureValidationCacheReady(sharedRoot))

	_, okNonSync := GetValidationStateForTest(context.Background(), sharedRoot, "GOAL-1")
	assert.False(t, okNonSync)
	syncCtx := pkgctx.WithCacheMode(context.Background(), pkgctx.CacheModeTestSync)
	_, okEmptyRoot := GetValidationStateForTest(syncCtx, "", "GOAL-1")
	assert.False(t, okEmptyRoot)

	InvalidateObjectsInGlobalValidationCacheWithContext(syncCtx, "", []string{"GOAL-1"})
	InvalidateObjectsInGlobalValidationCacheWithContext(syncCtx, sharedRoot, []string{"NOT-PRESENT"})

	UpdateObjectInGlobalValidationCacheWithContext(syncCtx, "", nil)
	UpdateObjectInGlobalValidationCacheWithContext(syncCtx, sharedRoot, &ValidationState{
		ObjectID: strings.Repeat("A", MaxObjectIDLength+1), ObjectKind: objects.KindGoal,
	})
	UpdateObjectInGlobalValidationCacheWithContext(syncCtx, sharedRoot, &ValidationState{
		ObjectID: "EVT-1", ObjectKind: objects.KindAuditEvent,
	})
}

func TestOutputQueue_HandlerAndWriterErrorBoundaries(t *testing.T) {
	t.Parallel()

	// WriterOutputHandler unbuffered & buffered write/flush/close paths.
	fw := &boundaryFlushingWriter{}
	hUnbuf := NewWriterOutputHandler(fw, false)
	require.NoError(t, hUnbuf.Write([]byte("a")))
	require.NoError(t, hUnbuf.Write("b"))
	require.NoError(t, hUnbuf.Write(42))
	require.NoError(t, hUnbuf.Flush())
	assert.True(t, fw.flushed)
	assert.Equal(t, "ab42", fw.buf.String())
	require.NoError(t, hUnbuf.Close())
	assert.True(t, fw.closed)

	// Standard streams must never be closed.
	hStdout := NewWriterOutputHandler(os.Stdout, false)
	assert.NoError(t, hStdout.Close())
	hBufStdout := NewWriterOutputHandler(os.Stdout, true)
	assert.NoError(t, hBufStdout.Close())

	// Buffered handler with failing underlying writer exercises Close flush error logging.
	failW := &boundaryFlushingWriter{writeErr: errors.New("write boom")}
	hBufFail := NewWriterOutputHandler(failW, true)
	require.NoError(t, hBufFail.Write([]byte("queued")))
	require.NoError(t, hBufFail.Write(99))
	assert.NoError(t, hBufFail.Close())

	// stringify all cases.
	assert.Equal(t, "str", stringify("str"))
	assert.Equal(t, "bytes", stringify([]byte("bytes")))
	assert.Equal(t, "123", stringify(123))

	// OutputWriter processBatch / flushAll / Stop error logging paths.
	q := NewOutputQueue(10)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	ow := NewOutputWriter(context.Background(), q, logger)
	ow.RegisterHandler("broken", &boundaryFailingOutputHandler{
		writeErr: errors.New("w-err"),
		flushErr: errors.New("f-err"),
		closeErr: errors.New("c-err"),
	})
	ow.processBatch([]OutputPacket{
		{ChannelID: "broken", Data: "payload", FlushHint: true},
		{ChannelID: "unregistered", Data: "ignored"},
	})
	ow.flushAll()
	assert.NoError(t, ow.Stop())

	// Buffered handler wrapping an existing syncBuffer + Close guarding buffered stdout.
	existingBuf := newSyncBuffer(&bytes.Buffer{})
	hWrapped := NewWriterOutputHandler(existingBuf, true)
	require.NoError(t, hWrapped.Write("x"))
	require.NoError(t, hWrapped.Flush())
	hBufStd := &WriterOutputHandler{buf: newSyncBuffer(os.Stdout)}
	assert.NoError(t, hBufStd.Close())
}

type boundaryGraphConn struct {
	provider.GraphConnection
	calls int
	nodes []*provider.Node
	errAt int
}

func (g *boundaryGraphConn) ListNodes(_ context.Context, _ provider.NodeFilter) ([]*provider.Node, error) {
	g.calls++
	if g.errAt == g.calls {
		return nil, errors.New("graph query failed")
	}
	if g.calls == 1 && len(g.nodes) > 0 && g.errAt == -1 {
		return nil, nil
	}
	return g.nodes, nil
}

type fieldUnsetMarker struct{}

func TestGoValidator_ValidateAndLifecycleBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	gv := NewGoValidator()

	// Invalid kind & invalid schema_version loadSpecForValidation error paths.
	_, errKind := gv.Validate(ctx, map[string]any{"id": "X-1"}, "definitely_nonexistent_kind_xyz", nil)
	assert.Error(t, errKind)
	_, errVer := gv.Validate(ctx, map[string]any{"id": "X-1", objects.FieldKeySchemaVersion: "99.99.99"}, "definitely_nonexistent_kind_xyz", nil)
	assert.Error(t, errVer)

	// ProgressCallback, OnValidationFailure, doc-prose title, checksum mismatch, extra ref constraint, cross-plane ref.
	var stages []string
	failureCalled := false
	opts := &ValidationOptions{
		ValidateLifecycle: true,
		ProgressCallback:  func(stage, _ string) { stages = append(stages, stage) },
		OnValidationFailure: func(_ map[string]any, _ string, _ []ValidationError) {
			failureCalled = true
		},
		IsDraftPlaneOnly: func(id string) bool { return id == "GOAL-DRAFT" },
	}
	obj := map[string]any{
		objects.FieldKeyID:           "GOAL-1",
		objects.FieldKeyKind:         objects.KindGoal,
		objects.FieldKeyStatus:       "active",
		objects.FieldKeyTitle:        "required at creation",
		objects.FieldKeyDescription:  "Valid description with plenty of characters here.",
		"sha256_checksum":            "0000deadbeef",
		"custom_extra_ref":           "",
		objects.FieldKeyGoalRefs:     []string{"GOAL-DRAFT"},
		objects.FieldKeyCommitHashes: []string{"abc123"},
	}
	res, err := gv.Validate(ctx, obj, objects.KindGoal, opts)
	require.NoError(t, err)
	assert.False(t, res.IsValid)
	assert.True(t, failureCalled)
	assert.GreaterOrEqual(t, len(stages), 2)

	// applySpecDefaults edge cases: nil spec, non-map field, doc-prose default.
	gv.applySpecDefaults(map[string]any{}, nil)
	target := map[string]any{}
	gv.applySpecDefaults(target, &objects.Spec{
		ResolvedFields: map[string]any{
			"bad_def": "not-a-map",
			"title": map[string]any{
				"validation": map[string]any{"required": true},
				"default":    "TBD",
			},
		},
	})
	assert.NotContains(t, target, "title")

	// validateLifecycleState with SkipStatusHoldPreconditions and nil lifecycleLoader helpers.
	gvNoLC := NewGoValidatorWithLoaders(nil, nil)
	assert.Empty(t, gvNoLC.appendUnmetLifecyclePreconditions(nil, objects.KindGoal, "originated", "active", obj, nil, false))
	assert.Empty(t, gvNoLC.appendUnmetLifecyclePostconditions(nil, objects.KindGoal, "originated", "active", obj, nil))
	lcErrs, lcWarns := gv.validateLifecycleState(ctx, objects.KindGoal, "active", "active", obj, &ValidationOptions{
		SkipStatusHoldPreconditions: true,
	})
	assert.Empty(t, lcErrs)
	assert.Empty(t, lcWarns)
	assert.False(t, lifecycleOverrideSkipsAutoOnlyEdge(ctx, "GOAL-1"))
}

func TestGoValidator_GraphAndEvidenceBoundaries(t *testing.T) {
	t.Parallel()

	gv := NewGoValidatorWithIDValidator(nil, nil, NewIDValidator(t.TempDir()))

	// detectCycle non-cyclic graph reaches fullyExplored return.
	foundCycle, hops := gv.detectCycle("A", "TARGET", map[string]bool{}, map[string]bool{}, &ValidationOptions{
		ObjectLookup: func(id string) (map[string]any, error) {
			if id == "A" {
				return map[string]any{"parent_ref": "B"}, nil
			}
			return map[string]any{"title": "leaf"}, nil
		},
	})
	assert.False(t, foundCycle)
	assert.Equal(t, 0, hops)

	// isRefActive when ObjectStatusLookup errors (test binary allows mock placeholders).
	assert.True(t, gv.isRefActive("GOAL-MISSING", map[string]any{}, &ValidationOptions{
		ObjectStatusLookup: func(string) (string, error) { return "", errors.New("not found") },
	}))

	// commitHashesGitMutationEvidenceErr grandfathered complete->complete.
	assert.NoError(t, gv.commitHashesGitMutationEvidenceErr(map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}, &ValidationOptions{CurrentState: objects.ObjectStatusComplete}))

	// resolveCommitEvidenceRepoRoot & codeLocationPathCandidates boundaries.
	tmpRoot := t.TempDir()
	nonGitSub := filepath.Join(tmpRoot, "nongit")
	require.NoError(t, fileutil.MkdirAll(nonGitSub, paths.DirPerm755))

	assert.Equal(t, tmpRoot, resolveCommitEvidenceRepoRoot(tmpRoot, nil))
	assert.Equal(t, nonGitSub, resolveCommitEvidenceRepoRoot(tmpRoot, map[string]any{
		objects.FieldKeyCodeLocation: "nongit",
	}))
	assert.Equal(t, tmpRoot, resolveCommitEvidenceRepoRoot(tmpRoot, map[string]any{
		objects.FieldKeyCodeLocation: []any{123, "missing-dir"},
	}))
	assert.Equal(t, []string{"sub"}, codeLocationPathCandidates("sub"))
	assert.Equal(t, []string{"sub"}, codeLocationPathCandidates([]any{42, "  ", "sub"}))

	// checkReadyBacklogReferencesPlan with injected idValidator.
	assert.True(t, gv.checkReadyBacklogReferencesPlan(map[string]any{
		objects.FieldKeyID: "PRI-1",
	}, &ValidationOptions{
		DependentsLookup: func(string) []string { return []string{"BLI-1"} },
		ObjectStatusLookup: func(string) (string, error) {
			return objects.ObjectStatusPlanned, nil
		},
	}))
}

func TestGoValidatorConstraints_BoundaryCases(t *testing.T) {
	t.Parallel()

	gv := NewGoValidator()
	res := &ValidationResult{IsValid: true}
	gv.validatePropertyShapes(&objects.Spec{
		ResolvedFields: map[string]any{
			"non_map": "skip-me",
		},
	}, map[string]any{}, objects.KindGoal, DefaultValidationOptions(), res)
	assert.Empty(t, res.Errors)

	// Invalid regex pattern produces warning, min_length produces error, status falls back to enum for unknown kind.
	errs, warns := gv.validatePropertyShape("status", "invalid_status", map[string]any{
		"validation": map[string]any{
			"pattern":    "[invalid-re",
			"enum":       []any{"open", "closed"},
			"min_length": 50,
		},
	}, true, map[string]any{}, DefaultValidationOptions(), "no_lifecycle_kind_xyz")
	assert.NotEmpty(t, warns)
	assert.GreaterOrEqual(t, len(errs), 2)

	// validateSemanticType list item failure.
	assert.Error(t, gv.validateSemanticType("ops", []any{123}, "comparison", "list"))

	// isReferenceFieldInfo & validateReferenceConstraintValue boundaries.
	assert.True(t, isReferenceFieldInfo("x", map[string]any{objects.FieldKeyType: "reference"}))
	assert.True(t, isReferenceFieldInfo("x", map[string]any{"traits": []any{"field_reference_group"}}))
	assert.True(t, isReferenceFieldInfo("parent_id", nil))
	assert.Nil(t, validateReferenceConstraintValue("parent_id", nil, nil))
	assert.NotNil(t, validateReferenceConstraintValue("parent_id", []any{nil}, nil))
	assert.NotNil(t, validateReferenceConstraintValue("parent_id", []any{"   "}, nil))

	// validateChecksum marshal error on NaN.
	chkErr := gv.validateChecksum(map[string]any{
		"sha256_checksum": "abc",
		"bad_num":         math.NaN(),
	})
	require.NotNil(t, chkErr)
	assert.Equal(t, "checksum", chkErr.Rule)

	// stripEmptyUnknownFieldResidue & isEmptyUnknownFieldResidue boundaries.
	obj := map[string]any{objects.FieldKeyEpicRefs: []string{}}
	stripEmptyUnknownFieldResidue(objects.KindGoal, obj, &objects.Spec{
		ResolvedFields: map[string]any{objects.FieldKeyEpicRefs: map[string]any{}},
	})
	assert.Contains(t, obj, objects.FieldKeyEpicRefs)
	assert.True(t, isEmptyUnknownFieldResidue(fieldUnsetMarker{}))
}

func TestInstanceValidator_BoundaryCases(t *testing.T) {
	t.Parallel()

	var nilIV *InstanceValidator
	assert.NotNil(t, nilIV.getGoValidator())

	iv := NewInstanceValidator(objects.GetGlobalSpecLoader())

	// validateInstanceLegacy with schema_version error path.
	_, errVer := iv.validateInstanceLegacy(map[string]any{
		objects.FieldKeySchemaVersion: "99.99.99",
	}, "definitely_nonexistent_kind_xyz", "")
	assert.Error(t, errVer)

	// validateFieldType missing type key.
	assert.Nil(t, iv.validateFieldType("note", "abc", map[string]any{}))

	// validateField semantic_type warning and reference constraint error.
	fErrsRef, fWarnsRef := iv.validateField("parent_ref", "", map[string]any{
		"validation": map[string]any{},
	}, true, map[string]any{}, objects.KindGoal)
	assert.NotEmpty(t, fErrsRef)
	assert.Empty(t, fWarnsRef)
	fErrsOp, fWarns := iv.validateField("op", "not_a_valid_operator", map[string]any{
		"semantic_type": "comparison",
		"validation":    map[string]any{},
	}, true, map[string]any{}, objects.KindGoal)
	assert.Empty(t, fErrsOp)
	assert.NotEmpty(t, fWarns)

	// validateFieldPattern for "id" field: oversized error, mismatch error, valid loaded kind.
	valRule := map[string]any{"pattern": `^GOAL-\d+$`}
	errLong, warnLong := iv.validateFieldPattern("id", strings.Repeat("G", MaxObjectIDLength+1), valRule, objects.KindGoal)
	assert.NotNil(t, errLong)
	assert.Nil(t, warnLong)

	errBadID, warnBadID := iv.validateFieldPattern("id", "INVALID-999", valRule, objects.KindGoal)
	assert.NotNil(t, errBadID)
	assert.Nil(t, warnBadID)

	errGoodID, warnGoodID := iv.validateFieldPattern("id", "GOAL-123", valRule, objects.KindGoal)
	assert.Nil(t, errGoodID)
	assert.Nil(t, warnGoodID)

	assert.True(t, isUnsetOptionalFieldValue(nil))
	assert.False(t, iv.checkPrecondition("completely_unrecognized_precondition_xyz", map[string]any{}))
}

func TestIDValidatorLoading_GraphAndDefaultBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	noKindSpec := filepath.Join(tmpDir, "empty_spec.yaml")
	require.NoError(t, fileutil.WriteFile(noKindSpec, []byte("description: no kind or ontology\n"), paths.FilePerm600))

	v := NewIDValidator(tmpDir)
	parsedNil, parseErr := v.parseSpecFile(noKindSpec)
	require.NoError(t, parseErr)
	assert.Nil(t, parsedNil)

	// loadPatternsFromGraphUnlocked: nil conn, first-query error, fallback query + error, and success with prefix inference.
	_, errNilConn := v.loadPatternsFromGraphUnlocked(context.Background(), nil)
	assert.Error(t, errNilConn)

	_, errFirst := v.loadPatternsFromGraphUnlocked(context.Background(), &boundaryGraphConn{errAt: 1})
	assert.Error(t, errFirst)

	_, errSecond := v.loadPatternsFromGraphUnlocked(context.Background(), &boundaryGraphConn{
		errAt: 2,
		nodes: nil,
	})
	assert.Error(t, errSecond)

	connOK := &boundaryGraphConn{
		errAt: -1,
		nodes: []*provider.Node{
			{
				ID:     "n1",
				Labels: []string{"ObjectSpec"},
				Properties: map[string]any{
					objects.FieldKeyOntology: "widget_custom_item",
				},
			},
		},
	}
	vGraph := NewIDValidatorWithGraph(tmpDir, connOK)
	require.NoError(t, vGraph.EnsurePatternForKind("widget_custom_item"))
	assert.Equal(t, []string{"WID-"}, vGraph.GetValidPrefixes("widget_custom_item"))

	// ensureDefaultPatternForKind create vs overwrite + ensureDefaultPatterns empty prefix skip.
	vCfg := NewIDValidatorWithConfigs(tmpDir, &IDPrefixesConfig{
		KindToPrefixes: map[string][]string{
			"empty_kind":  {},
			"custom_kind": {"CST-"},
		},
	}, nil)
	vCfg.ensureDefaultPatternForKind("custom_kind")
	assert.Equal(t, []string{"CST-"}, vCfg.patterns["custom_kind"].Prefixes)
	vCfg.ensureDefaultPatternForKind("custom_kind")
	vCfg.ensureDefaultPatterns()

	// loadAndMergePatterns error propagation.
	assert.Error(t, vCfg.loadAndMergePatterns(func() (map[string]*IDPatternConfig, error) {
		return nil, errors.New("load boom")
	}))

	// validateAccountID pattern match & InferKindFast / InferKindFromID fallbacks.
	vAcc := NewIDValidator(tmpDir)
	require.NoError(t, vAcc.LoadPatterns())
	vAcc.patterns[objects.KindAccount] = &IDPatternConfig{Kind: objects.KindAccount, Pattern: `^CUSTOM-ACC-\d+$`}
	okAcc, errAcc := vAcc.validateAccountID("CUSTOM-ACC-7", vAcc.patterns[objects.KindAccount])
	require.NoError(t, errAcc)
	assert.True(t, okAcc)

	vAcc.patterns["extra_only"] = &IDPatternConfig{Kind: "extra_only", Prefixes: []string{"EXTONLY-"}}
	assert.Equal(t, "extra_only", vAcc.InferKindFast("EXTONLY-1"))
	assert.Equal(t, "extra_only", vAcc.InferKindFromID("EXTONLY-1"))
	assert.Equal(t, objects.KindPolicy, vCfg.InferKindFromID("POL-999"))
}

func TestAsyncValidatorQueueHostloadAndPriorityQueue_Boundaries(t *testing.T) {
	t.Parallel()

	av, tmpDir := newBoundaryTestAsyncValidator(t, 1)

	assert.True(t, hasIntegrityIssues([]ValidationIssue{{Category: "integrity"}}))
	av.EnqueueBatch(nil)

	// tryUseCachedState: checksum mismatch vs checksum match with unmodified hash registry.
	objPath := filepath.Join(tmpDir, "goal.yaml")
	require.NoError(t, fileutil.WriteFile(objPath, []byte("id: GOAL-C1\n"), paths.FilePerm600))
	sum := av.computeChecksum(objPath)

	// Cache with old LastValidated so mtime check falls through to checksum branch.
	av.stateCache.Set(&ValidationState{
		ObjectID:      "GOAL-C1",
		ObjectKind:    objects.KindGoal,
		FilePath:      objPath,
		Checksum:      "wrong-checksum",
		LastValidated: time.Now().Add(-time.Hour),
	})
	assert.False(t, av.tryUseCachedState("GOAL-C1", objects.KindGoal, objPath))

	// Put matching checksum with future-ish LastValidated? No, use non-existent path so Stat fails and falls through to checksum!
	missingPath := filepath.Join(tmpDir, "missing_for_sum.yaml")
	av.stateCache.Set(&ValidationState{
		ObjectID:      "GOAL-C2",
		ObjectKind:    objects.KindGoal,
		FilePath:      missingPath,
		Checksum:      av.computeChecksum(missingPath),
		LastValidated: time.Now(),
	})
	assert.True(t, av.tryUseCachedState("GOAL-C2", objects.KindGoal, missingPath))
	assert.NotEmpty(t, sum)

	// wakeWorkerIfNeeded guards: empty queue, cancelled ctx, closed shutdown.
	av.wakeWorkerIfNeeded()
	avCtx := NewAsyncValidator(context.Background(), tmpDir, 1, time.Minute)
	avCtx.cancel()
	avCtx.wakeWorkerIfNeeded()

	// holdHostAwareValidationSlot: saturated semaphore returns immediately on ctx cancel or shutdown close.
	for i := 0; i < cap(avCtx.validationSemaphore); i++ {
		avCtx.validationSemaphore <- struct{}{}
	}
	heldCtx, toCtx := avCtx.holdHostAwareValidationSlot("GOAL-CTX")
	assert.False(t, heldCtx)
	assert.False(t, toCtx)

	avShut := NewAsyncValidator(context.Background(), tmpDir, 1, time.Minute)
	t.Cleanup(func() { avShut.cancel() })
	close(avShut.shutdown)
	avShut.wakeWorkerIfNeeded()
	for i := 0; i < cap(avShut.validationSemaphore); i++ {
		avShut.validationSemaphore <- struct{}{}
	}
	heldShut, toShut := avShut.holdHostAwareValidationSlot("GOAL-SHUT")
	assert.False(t, heldShut)
	assert.False(t, toShut)

	// PriorityQueue boundary cases.
	pq := NewPriorityQueue()
	assert.Nil(t, pq.Peek())
	assert.Nil(t, pq.GetByPriority(0))
	assert.Nil(t, pq.GetByPriority(99))
	pq.Enqueue(&ValidationTask{ObjectID: "GOAL-P0", ObjectKind: objects.KindGoal, Priority: 0, EnqueuedAt: time.Now()})
	pq.Enqueue(&ValidationTask{ObjectID: "GOAL-P9", ObjectKind: objects.KindGoal, Priority: 9, EnqueuedAt: time.Now()})
	snaps := pq.SnapshotObjectIDs()
	assert.Len(t, snaps, 2)
}

func TestExtendedValidationOntologyAndSharedCache_Boundaries(t *testing.T) {
	t.Parallel()

	// ExtendedValidation boundaries.
	var nilBus *ValidationEventBus
	nilBus.Publish(ValidationEvent{Type: ValidationEventStarted})

	pool := NewValidationPool(0)
	assert.Equal(t, 4, pool.ConcurrencyLimit())

	emptyReg := NewExtendedValidationRegistry()
	assert.Nil(t, emptyReg.Validate(context.Background(), map[string]any{"id": "G-1"}, objects.KindGoal, nil))

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	satPool := NewValidationPool(1)
	satPool.sem <- struct{}{}
	defer func() { <-satPool.sem }()
	execErrs := executeExtendedHandlers(canceledCtx, []ExtendedValidationHandler{
		NewUniversalQualityValidationHandler(),
		NewPersonaExtendedValidationHandler(),
	}, satPool, map[string]any{objects.FieldKeyKind: objects.KindGoal}, nil)
	assert.NotEmpty(t, execErrs)

	titleErrs := validateUniversalTitle(objects.KindGoal, map[string]any{objects.FieldKeyTitle: "placeholder"})
	require.Len(t, titleErrs, 1)
	compErrs := validateCriteriaCompleteness(map[string]any{
		objects.FieldKeyCompletenessValidation: []string{"   "},
	})
	assert.Empty(t, compErrs)
	assert.Equal(t, objects.KindPersona, (&PersonaExtendedValidationHandler{}).Kind())

	// OntologyRegistry boundaries.
	assert.NoError(t, validateStatementType(nil))
	assert.NoError(t, validateComparisonOperator(123))
	or := NewOntologyRegistry()
	assert.NoError(t, or.ValidateSemanticType(nil, "reference"))

	// Shared cache sync/async + EnsureValidationCacheReady with entries + StateCache shrink guard & lock dir error.
	sharedRoot := t.TempDir()
	t.Cleanup(func() { StopSharedValidationCacheForTest(sharedRoot) })
	syncCtx := pkgctx.WithCacheMode(context.Background(), pkgctx.CacheModeTestSync)
	UpdateObjectInGlobalValidationCacheWithContext(syncCtx, sharedRoot, &ValidationState{
		ObjectID: "GOAL-S1", ObjectKind: objects.KindGoal, LastValidated: time.Now(),
	})
	require.NoError(t, EnsureValidationCacheReady(sharedRoot))
	InvalidateObjectsInGlobalValidationCacheWithContext(syncCtx, sharedRoot, []string{"GOAL-S1"})

	// Async markDirty path on update.
	UpdateObjectInGlobalValidationCacheWithContext(context.Background(), sharedRoot, &ValidationState{
		ObjectID: "GOAL-S2", ObjectKind: objects.KindGoal, LastValidated: time.Now(),
	})

	// StateCache snapshot skips oversized ID and acquireSaveFileLock fails on directory lockFile.
	scDir := t.TempDir()
	sc := NewValidationStateCache(scDir, 0)
	sc.cache[strings.Repeat("Z", MaxObjectIDLength+1)] = &ValidationState{
		ObjectID: strings.Repeat("Z", MaxObjectIDLength+1), ObjectKind: objects.KindGoal,
	}
	byKind, snapErr := sc.snapshotByKindForSave()
	require.NoError(t, snapErr)
	assert.Empty(t, byKind)

	lockAsDir := filepath.Join(scDir, "lock_is_dir")
	require.NoError(t, fileutil.MkdirAll(lockAsDir, paths.DirPerm755))
	_, lockErr := sc.acquireSaveFileLock(lockAsDir)
	assert.Error(t, lockErr)

	// validateFromComposedDefinition transition intent + loadDynamicRulesForKind file filters.
	gv := NewGoValidator()
	composedErrs := validateFromComposedDefinition(context.Background(), objects.KindGoal, gv, map[string]any{
		objects.FieldKeyID:     "GOAL-TR",
		objects.FieldKeyStatus: "active",
	}, &ValidationOptions{CurrentState: "originated"})
	assert.NotNil(t, composedErrs)

	dynRoot := t.TempDir()
	rulesDir := filepath.Join(dynRoot, paths.ProcessDir, DirValidationRules)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(rulesDir, "nested"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(rulesDir, "ignore.txt"), []byte("x"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(rulesDir, "bad.yaml"), []byte("id: [bad"), paths.FilePerm600))
	rules, rErr := loadDynamicRulesForKind(dynRoot, objects.KindGoal, "active")
	require.NoError(t, rErr)
	assert.Empty(t, rules)
}

func TestIDValidatorConstructorsAndLifecycleManualCheck_Boundaries(t *testing.T) {
	t.Parallel()

	emptyPaths := &PathsConfig{Paths: map[string]string{}}
	v1 := NewIDValidatorWithConfigs("", nil, emptyPaths)
	assert.NotNil(t, v1)
	v2 := NewIDValidatorWithConfigs("", nil, nil)
	assert.NotNil(t, v2.getPathsConfig())
	v3 := NewIDValidatorWithGraphAndConfigs("", nil, nil, emptyPaths)
	assert.NotNil(t, v3)
	v4 := NewIDValidatorWithGraphAndConfigs("", nil, nil, nil)
	assert.NotNil(t, v4)

	vNilMap := &IDValidator{}
	vNilMap.InjectPatternForTest("demo", `^DEMO-\d+$`, "DEMO-")
	assert.True(t, vNilMap.HasLoadedPattern("demo"))

	// resolveUnnamespacedID & validateNamespaceFormat boundaries.
	kindResolved, idResolved := resolveUnnamespacedID("zqk:kernel:GOAL-77")
	assert.Equal(t, "", kindResolved)
	assert.NotEmpty(t, idResolved)
	assert.Error(t, vNilMap.validateNamespaceFormat(&ParsedNamespace{Layer: "badlayer"}))
	assert.Error(t, vNilMap.validateNamespaceFormat(&ParsedNamespace{NamespaceID: "INVALID!!"}))

	// validateLifecycleState criteria manual_check evidence error branch.
	gv := NewGoValidator()
	critObj := map[string]any{
		objects.FieldKeyID:     "CRIT-MAN-1",
		objects.FieldKeyKind:   objects.KindCriteria,
		objects.FieldKeyStatus: "validated",
		"verification_method":  "manual_check",
	}
	lcErrs, lcWarns := gv.validateLifecycleState(context.Background(), objects.KindCriteria, "validated", "active", critObj, &ValidationOptions{
		SkipStatusHoldPreconditions: true,
	})
	assert.NotEmpty(t, lcErrs)
	assert.Empty(t, lcWarns)

	// AsyncValidator.Start when cache.Load returns an error (cacheFile is a directory).
	av, tmpDir := newBoundaryTestAsyncValidator(t, 1)
	dirCache := filepath.Join(tmpDir, "cache_dir_err")
	require.NoError(t, fileutil.MkdirAll(dirCache, paths.DirPerm755))
	av.stateCache = &ValidationStateCache{
		projectRoot: tmpDir,
		cacheFile:   dirCache,
		cache:       map[string]*ValidationState{},
	}
	require.NoError(t, av.Start())
	require.NoError(t, av.Stop())

	// StateCache shrink guard skip branch (on-disk cache has more entries than in-memory save).
	shrinkDir := t.TempDir()
	diskCache := NewValidationStateCache(shrinkDir, 0)
	for i := 0; i < 12; i++ {
		id := "GOAL-SHRINK-" + string(rune('A'+i))
		diskCache.Set(&ValidationState{
			ObjectID:      id,
			ObjectKind:    objects.KindGoal,
			FilePath:      filepath.Join(shrinkDir, id+".yaml"),
			LastValidated: time.Now(),
		})
	}
	require.NoError(t, diskCache.Save())
	smallCache := NewValidationStateCache(shrinkDir, 0)
	smallCache.Set(&ValidationState{
		ObjectID:      "GOAL-SHRINK-ONLY1",
		ObjectKind:    objects.KindGoal,
		FilePath:      filepath.Join(shrinkDir, "only1.yaml"),
		LastValidated: time.Now(),
	})
	byKindSmall, errSnap := smallCache.snapshotByKindForSave()
	require.NoError(t, errSnap)
	assert.True(t, smallCache.shouldSkipSaveLocked(byKindSmall))
}
