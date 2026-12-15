package system

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestNormalizeLegacyModelTier(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		input         any
		wantCanonical string
		wantChanged   bool
		wantOK        bool
	}{
		// Legacy mappings
		{name: "tier_1_complex -> heavy", input: "tier_1_complex", wantCanonical: "heavy", wantChanged: true, wantOK: true},
		{name: "tier_2_simple -> standard", input: "tier_2_simple", wantCanonical: "standard", wantChanged: true, wantOK: true},
		{name: "tier_1_routine -> standard", input: "tier_1_routine", wantCanonical: "standard", wantChanged: true, wantOK: true},
		{name: "tier_3_light -> fast", input: "tier_3_light", wantCanonical: "fast", wantChanged: true, wantOK: true},
		{name: "tier_3_simple -> fast", input: "tier_3_simple", wantCanonical: "fast", wantChanged: true, wantOK: true},
		{name: "case/whitespace legacy", input: " TIER_1_COMPLEX ", wantCanonical: "heavy", wantChanged: true, wantOK: true},

		// Already-canonical values -> idempotent no-op
		{name: "canonical fast", input: "fast", wantCanonical: "fast", wantChanged: false, wantOK: true},
		{name: "canonical standard", input: "standard", wantCanonical: "standard", wantChanged: false, wantOK: true},
		{name: "canonical heavy", input: "heavy", wantCanonical: "heavy", wantChanged: false, wantOK: true},
		{name: "canonical local", input: "local", wantCanonical: "local", wantChanged: false, wantOK: true},
		{name: "canonical inherit", input: "inherit", wantCanonical: "inherit", wantChanged: false, wantOK: true},

		// Unknown/invalid values -> MUST NOT be auto-fixed
		{name: "unknown quantum", input: "quantum", wantCanonical: "", wantChanged: false, wantOK: false},
		{name: "unknown ultra", input: "ultra", wantCanonical: "", wantChanged: false, wantOK: false},
		{name: "empty string", input: "", wantCanonical: "", wantChanged: false, wantOK: false},
		{name: "non-string int", input: 42, wantCanonical: "", wantChanged: false, wantOK: false},
		{name: "nil value", input: nil, wantCanonical: "", wantChanged: false, wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotCanonical, gotChanged, gotOK := normalizeLegacyModelTier(tc.input)
			if gotCanonical != tc.wantCanonical || gotChanged != tc.wantChanged || gotOK != tc.wantOK {
				t.Fatalf("normalizeLegacyModelTier(%#v) = (%q, %v, %v), want (%q, %v, %v)",
					tc.input, gotCanonical, gotChanged, gotOK, tc.wantCanonical, tc.wantChanged, tc.wantOK)
			}
			wantAutoFixable := tc.wantOK && tc.wantChanged
			if got := canAutoFixModelTier(map[string]any{objects.FieldKeyModelTier: tc.input}); got != wantAutoFixable {
				t.Fatalf("canAutoFixModelTier(%#v) = %v, want %v", tc.input, got, wantAutoFixable)
			}
		})
	}
}

func TestConvertValidationResultsToIssues_ModelTierAutoFixableGate(t *testing.T) {
	t.Parallel()

	valResult := &validation.ValidationResult{
		Errors: []validation.ValidationError{
			{
				Field:   objects.FieldKeyModelTier,
				Message: "Field model_tier must be one of: fast, standard, heavy, local, inherit",
				Rule:    "enum",
			},
		},
	}

	legacyIssues := convertValidationResultsToIssues(
		valResult,
		nil,
		"BLI-LEGACY-1",
		objects.KindBacklogItem,
		map[string]any{objects.FieldKeyModelTier: "tier_1_complex"},
		"",
		nil,
	)
	if len(legacyIssues) != 1 {
		t.Fatalf("expected 1 issue for legacy tier, got %d", len(legacyIssues))
	}
	if !legacyIssues[0].AutoFixable {
		t.Fatalf("expected legacy model_tier issue to have AutoFixable=true")
	}
	if !IsIssueFixableForBatch(legacyIssues[0]) {
		t.Fatalf("expected legacy model_tier issue to be batch-fixable")
	}

	unknownIssues := convertValidationResultsToIssues(
		valResult,
		nil,
		"BLI-UNKNOWN-1",
		objects.KindBacklogItem,
		map[string]any{objects.FieldKeyModelTier: "quantum"},
		"",
		nil,
	)
	if len(unknownIssues) != 1 {
		t.Fatalf("expected 1 issue for unknown tier, got %d", len(unknownIssues))
	}
	if unknownIssues[0].AutoFixable {
		t.Fatalf("expected unknown model_tier 'quantum' issue to have AutoFixable=false")
	}
	if IsIssueFixableForBatch(unknownIssues[0]) {
		t.Fatalf("expected unknown model_tier 'quantum' issue NOT to be batch-fixable")
	}
}

func setupModelTierAutoFixTestEnv(t *testing.T) (string, *storage.FileObjectStorage, *cli.Context) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.model_tier_autofix",
		SeedSchemaPlane: true,
	})
	testRoot := proj.Root
	if _, err := setupSystemTestEnvironmentRoot(t, testRoot); err != nil {
		t.Fatalf("setupSystemTestEnvironmentRoot: %v", err)
	}

	caspkg.SetListingIndexWriteQueueFactoryToPerProjectRoot()
	t.Cleanup(func() {
		_ = storage.FlushAllListingIndexesForProjectRoot(testRoot)
		storage.FlushGlobalAuditBufferForProjectRoot(testRoot)
		caspkg.SetListingIndexWriteQueueFactoryToPerProjectRoot()
	})

	fileStorage, err := storage.NewFileObjectStorageForTest(testRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, testRoot, fileStorage)

	blockingConfig := storage.GetGlobalBlockingCheckConfig()
	if blockingConfig != nil && blockingConfig.SystemLevelBlocking != nil {
		oldEnabled := blockingConfig.SystemLevelBlocking.Enabled
		blockingConfig.SystemLevelBlocking.Enabled = false
		t.Cleanup(func() {
			blockingConfig.SystemLevelBlocking.Enabled = oldEnabled
		})
	}

	cliCtx := cli.ContextForProjectAndProfile(testRoot, "test")

	// Seed PER-ENGINEER persona so agent_task assignee_persona_ref resolves cleanly.
	persona := map[string]any{
		objects.FieldKeyID:            "PER-ENGINEER",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "Engineer Persona for model_tier auto-fix tests",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeyDescription:   "Test persona used by agent_task fixtures.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedAt:     "2026-01-02T00:00:00Z",
		objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyUpdatedAt:     "2026-01-02T00:00:00Z",
		objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyNamespaceID:   paths.KernelNamespaceID,
	}
	storage.CreateCASVisible(t, fileStorage, pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), persona, "originated")

	return testRoot, fileStorage, cliCtx
}

func buildValidObjectForModelTierTest(kind, id, modelTier string) map[string]any {
	base := map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          kind,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCreatedAt:     "2026-01-02T00:00:00Z",
		objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyUpdatedAt:     "2026-01-02T00:00:00Z",
		objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyOriginProject: validation.DefaultOriginProject,
		objects.FieldKeyOriginSystem:  validation.DefaultOriginSystem,
		objects.FieldKeyNamespaceID:   paths.KernelNamespaceID,
		objects.FieldKeyModelTier:     modelTier,
	}
	switch kind {
	case objects.KindBacklogItem:
		base[objects.FieldKeyTitle] = "Backlog item for legacy model_tier auto-fix verification"
		base[objects.FieldKeyStatus] = objects.ObjectStatusExploring
		base[objects.FieldKeyDescription] = "Substantive backlog item description for model_tier auto-fix test."
		base[objects.FieldKeyPriorityTier] = "P2"
	case objects.KindAgentTask:
		base[objects.FieldKeyTitle] = "Agent task for legacy model_tier auto-fix verification"
		base[objects.FieldKeyStatus] = "originated"
		base[objects.FieldKeyDescription] = "Substantive agent task description for model_tier auto-fix test."
		base["assignee_persona_ref"] = "PER-ENGINEER"
	case objects.KindProviderProfile:
		base[objects.FieldKeyTitle] = "Provider profile for legacy model_tier auto-fix verification"
		base[objects.FieldKeyStatus] = "originated"
		base[objects.FieldKeyDescription] = "Substantive provider profile description for model_tier auto-fix test."
		base["base_url"] = "http://127.0.0.1:8080/v1"
		base["context_window_limit"] = "128000"
		base["endpoint_type"] = "openai_compatible"
		base["max_tool_schema_bytes"] = "32768"
		base["model_id"] = "gpt-5"
	}
	return base
}

// seedPreExistingModelTierObject creates an object through storage with a canonical
// tier so CAS/index/hash wiring is realistic, then rewrites only the on-disk YAML
// model_tier value to simulate a pre-#2846 persisted object when desiredTier is non-canonical.
func seedPreExistingModelTierObject(
	t *testing.T,
	fileStorage *storage.FileObjectStorage,
	kind, id, desiredTier string,
) string {
	t.Helper()
	stdCtx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	seedTier := desiredTier
	if _, ok := router.ParseModelTier(desiredTier); !ok {
		seedTier = string(router.TierStandard)
	}
	obj := buildValidObjectForModelTierTest(kind, id, seedTier)
	status, _ := obj[objects.FieldKeyStatus].(string)
	storage.CreateCASVisible(t, fileStorage, stdCtx, secCtx, obj, status)

	filePath, err := fileStorage.GetFilePathForObject(id, kind)
	if err != nil {
		t.Fatalf("GetFilePathForObject(%s, %s): %v", id, kind, err)
	}

	if desiredTier != seedTier {
		raw, err := fileutil.ReadFile(filePath)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", filePath, err)
		}
		replaced := strings.Replace(string(raw), "model_tier: "+seedTier, "model_tier: "+desiredTier, 1)
		if replaced == string(raw) {
			t.Fatalf("failed to inject legacy model_tier %q into %s", desiredTier, filePath)
		}
		if err := fileutil.WriteFile(filePath, []byte(replaced), paths.FilePerm644); err != nil { //nolint:gosec // Test fixture file
			t.Fatalf("WriteFile(%s): %v", filePath, err)
		}
	}

	return filePath
}

func makeAutoFixCmd(fileStorage *storage.FileObjectStorage) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), fileStorage))
	cmd.Flags().Bool("auto-fix", true, "")
	cmd.Flags().Bool("force", false, "")
	return cmd
}

func TestModelTierAutoFix_LegacyValuesNormalizedAcrossKinds(t *testing.T) {
	_, fileStorage, cliCtx := setupModelTierAutoFixTestEnv(t)
	stdCtx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	yamlParser := parser.NewYAMLParser()

	cases := []struct {
		name       string
		kind       string
		id         string
		legacyTier string
		wantTier   string
	}{
		{name: "backlog_item tier_1_complex -> heavy", kind: objects.KindBacklogItem, id: "BLI-MT-1", legacyTier: "tier_1_complex", wantTier: "heavy"},
		{name: "backlog_item tier_2_simple -> standard", kind: objects.KindBacklogItem, id: "BLI-MT-2", legacyTier: "tier_2_simple", wantTier: "standard"},
		{name: "backlog_item tier_1_routine -> standard", kind: objects.KindBacklogItem, id: "BLI-MT-3", legacyTier: "tier_1_routine", wantTier: "standard"},
		{name: "backlog_item tier_3_light -> fast", kind: objects.KindBacklogItem, id: "BLI-MT-4", legacyTier: "tier_3_light", wantTier: "fast"},
		{name: "backlog_item tier_3_simple -> fast", kind: objects.KindBacklogItem, id: "BLI-MT-5", legacyTier: "tier_3_simple", wantTier: "fast"},
		{name: "agent_task tier_1_complex -> heavy", kind: objects.KindAgentTask, id: "ATK-MT-1", legacyTier: "tier_1_complex", wantTier: "heavy"},
		{name: "agent_task tier_2_simple -> standard", kind: objects.KindAgentTask, id: "ATK-MT-2", legacyTier: "tier_2_simple", wantTier: "standard"},
		{name: "agent_task tier_3_light -> fast", kind: objects.KindAgentTask, id: "ATK-MT-3", legacyTier: "tier_3_light", wantTier: "fast"},
		{name: "provider_profile tier_1_complex -> heavy", kind: objects.KindProviderProfile, id: "PPRV-MT-1", legacyTier: "tier_1_complex", wantTier: "heavy"},
		{name: "provider_profile tier_1_routine -> standard", kind: objects.KindProviderProfile, id: "PPRV-MT-2", legacyTier: "tier_1_routine", wantTier: "standard"},
		{name: "provider_profile tier_3_simple -> fast", kind: objects.KindProviderProfile, id: "PPRV-MT-3", legacyTier: "tier_3_simple", wantTier: "fast"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filePath := seedPreExistingModelTierObject(t, fileStorage, tc.kind, tc.id, tc.legacyTier)

			parsedObj, err := yamlParser.ParseFile(filePath)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", filePath, err)
			}

			// 1. Validate before auto-fix: must flag model_tier as auto_fixable instance_validation issue.
			issuesBefore := checkInstanceValidation(cliCtx, stdCtx, parsedObj, tc.kind)
			foundModelTierIssue := false
			for _, iss := range issuesBefore {
				if iss.Category == "instance_validation" && strings.HasPrefix(iss.Message, objects.FieldKeyModelTier+":") {
					foundModelTierIssue = true
					if !iss.AutoFixable {
						t.Errorf("expected model_tier issue for %q to be AutoFixable=true", tc.legacyTier)
					}
				}
			}
			if !foundModelTierIssue {
				t.Fatalf("expected instance_validation issue for legacy model_tier %q, got issues: %+v", tc.legacyTier, issuesBefore)
			}

			// 2. Run --auto-fix through the standard autoFixIssues + storage mutation path.
			cmd := makeAutoFixCmd(fileStorage)
			fixed := autoFixIssues(cliCtx, cmd, parsedObj, filePath, tc.kind, issuesBefore, nil, nil, NewObjectIDCache(), fileStorage)
			if len(fixed) == 0 {
				t.Fatalf("expected autoFixIssues to apply normalization for %s (%s -> %s), got 0 fixes", tc.id, tc.legacyTier, tc.wantTier)
			}

			// 3. Read back through storage provider (verifying persistence + CAS/index consistency).
			reloaded, err := fileStorage.Read(stdCtx, secCtx, tc.id)
			if err != nil {
				t.Fatalf("fileStorage.Read(%s) after auto-fix: %v", tc.id, err)
			}
			if got := reloaded[objects.FieldKeyModelTier]; got != tc.wantTier {
				t.Fatalf("persisted model_tier = %#v, want %q", got, tc.wantTier)
			}

			// 4. Re-validate persisted object: 0 warnings / 0 errors.
			newPath, err := fileStorage.GetFilePathForObject(tc.id, tc.kind)
			if err != nil {
				t.Fatalf("GetFilePathForObject(%s) after auto-fix: %v", tc.id, err)
			}
			reparsed, err := yamlParser.ParseFile(newPath)
			if err != nil {
				t.Fatalf("ParseFile(%s) after auto-fix: %v", newPath, err)
			}
			issuesAfter := checkInstanceValidation(cliCtx, stdCtx, reparsed, tc.kind)
			if len(issuesAfter) != 0 {
				t.Fatalf("expected 0 validation issues after auto-fix for %s, got: %+v", tc.id, issuesAfter)
			}
		})
	}
}

func TestModelTierAutoFix_UnknownValuesNotModifiedAndStillFlagged(t *testing.T) {
	_, fileStorage, cliCtx := setupModelTierAutoFixTestEnv(t)
	stdCtx := pkgctx.NewSystemContext()
	yamlParser := parser.NewYAMLParser()

	cases := []struct {
		name       string
		kind       string
		id         string
		invalidVal string
	}{
		{name: "backlog_item quantum", kind: objects.KindBacklogItem, id: "BLI-MT-UNK-1", invalidVal: "quantum"},
		{name: "agent_task ultra", kind: objects.KindAgentTask, id: "ATK-MT-UNK-1", invalidVal: "ultra"},
		{name: "provider_profile quantum", kind: objects.KindProviderProfile, id: "PPRV-MT-UNK-1", invalidVal: "quantum"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filePath := seedPreExistingModelTierObject(t, fileStorage, tc.kind, tc.id, tc.invalidVal)

			parsedObj, err := yamlParser.ParseFile(filePath)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", filePath, err)
			}

			issuesBefore := checkInstanceValidation(cliCtx, stdCtx, parsedObj, tc.kind)
			foundIssue := false
			for _, iss := range issuesBefore {
				if iss.Category == "instance_validation" && strings.HasPrefix(iss.Message, objects.FieldKeyModelTier+":") {
					foundIssue = true
					if iss.AutoFixable {
						t.Errorf("unknown model_tier %q must NOT be marked AutoFixable", tc.invalidVal)
					}
				}
			}
			if !foundIssue {
				t.Fatalf("expected instance_validation issue for unknown model_tier %q, got %+v", tc.invalidVal, issuesBefore)
			}

			cmd := makeAutoFixCmd(fileStorage)
			fixed := autoFixIssues(cliCtx, cmd, parsedObj, filePath, tc.kind, issuesBefore, nil, nil, NewObjectIDCache(), fileStorage)
			if len(fixed) != 0 {
				t.Fatalf("expected 0 fixes for unknown model_tier %q, got %+v", tc.invalidVal, fixed)
			}

			// Verify on-disk object was NOT modified and validation STILL flags it.
			reparsed, err := yamlParser.ParseFile(filePath)
			if err != nil {
				t.Fatalf("ParseFile(%s): %v", filePath, err)
			}
			if got := reparsed.Properties[objects.FieldKeyModelTier]; got != tc.invalidVal {
				t.Fatalf("unknown model_tier was mutated on disk: got %#v, want %q", got, tc.invalidVal)
			}
			issuesAfter := checkInstanceValidation(cliCtx, stdCtx, reparsed, tc.kind)
			stillFlagged := false
			for _, iss := range issuesAfter {
				if iss.Category == "instance_validation" && strings.HasPrefix(iss.Message, objects.FieldKeyModelTier+":") {
					stillFlagged = true
				}
			}
			if !stillFlagged {
				t.Fatalf("expected unknown model_tier %q to remain flagged after --auto-fix, got %+v", tc.invalidVal, issuesAfter)
			}
		})
	}
}

func TestModelTierAutoFix_CanonicalValuesUntouchedNoOp(t *testing.T) {
	_, fileStorage, cliCtx := setupModelTierAutoFixTestEnv(t)
	stdCtx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	yamlParser := parser.NewYAMLParser()

	kinds := []struct {
		kind   string
		prefix string
	}{
		{kind: objects.KindBacklogItem, prefix: "BLI-MT-CAN"},
		{kind: objects.KindAgentTask, prefix: "ATK-MT-CAN"},
		{kind: objects.KindProviderProfile, prefix: "PPRV-MT-CAN"},
	}

	logger := logging.GetLoggerFromProfile("test")
	fixer := NewSpecBasedAutoFixer(cliCtx, logger)

	for _, k := range kinds {
		for _, tier := range router.CanonicalModelTiers {
			id := k.prefix + "-" + strings.ToUpper(tier)
			t.Run(k.kind+"/"+tier, func(t *testing.T) {
				filePath := seedPreExistingModelTierObject(t, fileStorage, k.kind, id, tier)

				parsedObj, err := yamlParser.ParseFile(filePath)
				if err != nil {
					t.Fatalf("ParseFile(%s): %v", filePath, err)
				}

				issues := checkInstanceValidation(cliCtx, stdCtx, parsedObj, k.kind)
				if len(issues) != 0 {
					t.Fatalf("expected 0 validation issues for canonical tier %q on %s, got %+v", tier, k.kind, issues)
				}

				// Even if FixInstanceValidationIssueWithStorage is invoked with a synthetic enum issue,
				// canonical values must be an idempotent no-op.
				fixCtx := &AutoFixContext{
					Ctx:      cliCtx,
					Obj:      parsedObj,
					FilePath: filePath,
					Kind:     k.kind,
					Logger:   logger,
					AutoFix:  true,
				}
				synthetic := Issue{
					Tier:        2,
					Category:    "instance_validation",
					Message:     "model_tier: Field model_tier must be one of: fast, standard, heavy, local, inherit",
					AutoFixable: true,
				}
				if ok, msg, _ := fixer.FixInstanceValidationIssueWithStorage(fixCtx, synthetic, fileStorage); ok || msg != "" {
					t.Fatalf("expected no-op for canonical tier %q, got ok=%v msg=%q", tier, ok, msg)
				}

				reloaded, err := fileStorage.Read(stdCtx, secCtx, id)
				if err != nil {
					t.Fatalf("fileStorage.Read(%s): %v", id, err)
				}
				if got := reloaded[objects.FieldKeyModelTier]; got != tier {
					t.Fatalf("canonical model_tier changed: got %#v, want %q", got, tier)
				}
			})
		}
	}
}
