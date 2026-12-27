package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// freshProjectLanePersonas mirrors the community personas `zqk init` seeds into a new project.
var freshProjectLanePersonas = map[string]string{
	"PER-COMMUNITY-SYSTEM-ARCHITECT":  "system_architect",
	"PER-COMMUNITY-SOFTWARE-ENGINEER": "software_engineer",
	"PER-COMMUNITY-QA-AUDITOR":        "qa_auditor",
}

type rosterStorageCtx = storage.StorageContext

type rosterListStub struct {
	storage.ObjectStorageProvider
	personas []map[string]any
	getObj   map[string]any
	err      error
}

func (s *rosterListStub) List(context.Context, *storage.SecurityContext, *rosterStorageCtx, storage.ListFilter) (*storage.QueryResult, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &storage.QueryResult{Objects: s.personas}, nil
}

func (s *rosterListStub) Read(context.Context, *storage.SecurityContext, string) (map[string]any, error) {
	return s.getObj, s.err
}

// agentTestPersonaRoles lists the persona roles agent command tests may reference by ID.
var agentTestPersonaRoles = map[string]string{
	"PER-COMMUNITY-SYSTEM-ARCHITECT":  "system_architect",
	"PER-COMMUNITY-SOFTWARE-ENGINEER": "software_engineer",
	"PER-COMMUNITY-QA-AUDITOR":        "qa_auditor",
	"PER-COMMUNITY-TPM":               "technical_program_manager",
	"PER-COMMUNITY-CODE-CRAFTSMAN":    "code_craftsman",
	"PER-SYSTEM-CODE-REVIEWER":        "code_reviewer",
	"PER-SYSTEM-SECURITY-LINTER":      "security_linter",
	"PER-TECHNICAL-WRITER":            "technical_writer",
	"PER-TESTER":                      "tester",
}

// seedAgentTestPersonas seeds the named personas so prepare-context accepts them.
func seedAgentTestPersonas(t *testing.T, provider storage.ObjectStorageProvider, ids ...string) {
	t.Helper()
	roles := make(map[string]string, len(ids))
	for _, id := range ids {
		role, ok := agentTestPersonaRoles[id]
		require.True(t, ok, "no test role registered for %s", id)
		roles[id] = role
	}
	seedTestPersonas(t, provider, roles)
}

func seedTestPersonas(t *testing.T, provider storage.ObjectStorageProvider, roles map[string]string) {
	t.Helper()
	for id, role := range roles {
		require.NoError(t, provider.Create(context.Background(), pkgctx.NewSystemSecurityContext(), map[string]any{
			objects.FieldKeyID:          id,
			objects.FieldKeyKind:        objects.KindPersona,
			objects.FieldKeyTitle:       id,
			objects.FieldKeyName:        id,
			objects.FieldKeyRole:        role,
			objects.FieldKeyStatus:      objects.ObjectStatusApproved,
			objects.FieldKeyDescription: "Seeded persona for agent command tests",
		}), "seed persona %s", id)
	}
}

func bootFanOutWorkers(t *testing.T, out string) ([]map[string]any, []string) {
	t.Helper()
	var resp struct {
		Warnings []string `json:"warnings"`
		Manifest struct {
			Workers []map[string]any `json:"workers"`
		} `json:"fan_out_manifest"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &resp), "boot json: %s", out)
	return resp.Manifest.Workers, resp.Warnings
}

func TestBootFanOut_LanePersonasComeFromProject_GH3575(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	seedTestPersonas(t, provider, freshProjectLanePersonas)

	out, err := executeAgentCommand(t, tempDir, provider, "boot", "--format", "json")
	require.NoError(t, err, "boot failed: %s", out)

	assert.NotContains(t, out, "PER-COMMUNITY-ARCHITECT\"", "fan-out must not name a persona the project lacks")
	assert.NotContains(t, out, "PER-COMMUNITY-QA-ENGINEER", "fan-out must not name a persona the project lacks")

	workers, _ := bootFanOutWorkers(t, out)
	require.Len(t, workers, len(bootFanOutLanes))
	personaByRole := map[string]string{}
	for _, w := range workers {
		personaByRole[w["role"].(string)] = w["persona_ref"].(string)
		assert.Contains(t, w["prepare_context_cmd"], "--persona-ref "+w["persona_ref"].(string))
	}
	assert.Equal(t, map[string]string{
		bootLaneArchitect: "PER-COMMUNITY-SYSTEM-ARCHITECT",
		bootLaneCraftsman: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		bootLaneScout:     "PER-COMMUNITY-QA-AUDITOR",
	}, personaByRole)
}

func TestBootFanOut_NoMatchingPersonaOmitsPersonaRef_GH3575(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	out, err := executeAgentCommand(t, tempDir, provider, "boot", "--format", "json")
	require.NoError(t, err, "boot failed: %s", out)

	workers, warnings := bootFanOutWorkers(t, out)
	require.Len(t, workers, len(bootFanOutLanes))
	for _, w := range workers {
		assert.Empty(t, w["persona_ref"], "lane %v", w["role"])
		assert.NotContains(t, w["prepare_context_cmd"], "--persona-ref")
	}
	joined := ""
	for _, w := range warnings {
		joined += w + "\n"
	}
	for _, lane := range bootFanOutLanes {
		assert.Contains(t, joined, "no project persona matches the "+lane.role+" fan-out lane")
	}
}

func TestBootFanOut_ScoutFallsBackToCraftsmanPersona_GH3575(t *testing.T) {
	var warnings []string
	sp := &rosterListStub{personas: []map[string]any{
		{objects.FieldKeyID: "PER-COMMUNITY-SOFTWARE-ENGINEER", objects.FieldKeyKind: objects.KindPersona, objects.FieldKeyRole: "software_engineer"},
	}}
	roster := loadBootPersonaRoster(context.Background(), sp, &warnings)
	require.True(t, roster.loaded)
	for _, lane := range bootFanOutLanes {
		assert.Equal(t, "PER-COMMUNITY-SOFTWARE-ENGINEER", roster.lanePersona(lane.role), "lane %s", lane.role)
	}
	assert.Empty(t, warnings)

	failing := &rosterListStub{err: errors.New("list boom")}
	unloaded := loadBootPersonaRoster(context.Background(), failing, &warnings)
	assert.False(t, unloaded.loaded)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "persona roster unavailable")
}

func TestClassifyWorkerForBLI_ReroutesMissingPersona_GH3575(t *testing.T) {
	roster := bootPersonaRoster{
		loaded: true,
		ids:    map[string]struct{}{"PER-COMMUNITY-SYSTEM-ARCHITECT": {}, "PER-COMMUNITY-SOFTWARE-ENGINEER": {}},
		lanes: map[string]string{
			bootLaneArchitect: "PER-COMMUNITY-SYSTEM-ARCHITECT",
			bootLaneCraftsman: "PER-COMMUNITY-SOFTWARE-ENGINEER",
			bootLaneScout:     "PER-COMMUNITY-SOFTWARE-ENGINEER",
		},
	}
	var warnings []string
	role, persona, tier := classifyWorkerForBLI(BootOpenBLI{
		ID:          "BLI-MISSING-PERSONA",
		Title:       "Architect the ADR",
		Description: "Design boundary",
		PersonaRef:  "PER-COMMUNITY-ARCHITECT",
	}, roster, &warnings)
	assert.Equal(t, "PER-COMMUNITY-SYSTEM-ARCHITECT", persona)
	assert.Equal(t, bootLaneArchitect, role)
	assert.Equal(t, router.TierHeavy, tier)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "PER-COMMUNITY-ARCHITECT")

	warnings = nil
	role, persona, tier = classifyWorkerForBLI(BootOpenBLI{
		ID:         "BLI-PRESENT-PERSONA",
		Title:      "Implement handler",
		PersonaRef: "PER-COMMUNITY-SOFTWARE-ENGINEER",
	}, roster, &warnings)
	assert.Equal(t, "PER-COMMUNITY-SOFTWARE-ENGINEER", persona)
	assert.Equal(t, bootLaneCraftsman, role)
	assert.Equal(t, router.TierStandard, tier)
	assert.Empty(t, warnings)
}

func TestPersonaRefFailsClosed_GH3575(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	cases := []struct {
		name string
		args []string
	}{
		{"prepare_context_missing_persona", []string{"prepare-context", "--persona-ref", "PER-DOES-NOT-EXIST", "--description", "x", "--format", "json"}},
		{"boot_explicit_missing_persona", []string{"boot", "--persona-ref", "PER-DOES-NOT-EXIST", "--format", "json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := executeAgentCommand(t, tempDir, provider, tc.args...)
			require.Error(t, err, "missing persona must fail closed: %s", out)
			assert.True(t, errors.Is(err, ErrPersonaNotFound), "want ErrPersonaNotFound, got %v", err)
			var typed *PersonaNotFoundError
			require.True(t, errors.As(err, &typed))
			assert.Equal(t, "PER-DOES-NOT-EXIST", typed.PersonaRef)
		})
	}

	t.Run("prepare_context_existing_persona_succeeds", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider,
			"prepare-context", "--persona-ref", objects.ConstPersonaDefaultOperator, "--description", "x", "--format", "json")
		require.NoError(t, err, "existing persona must succeed: %s", out)
	})

	t.Run("prepare_context_wrong_kind_fails_closed", func(t *testing.T) {
		_, err := requireExistingPersona(context.Background(), pkgctx.NewSystemSecurityContext(),
			&rosterListStub{getObj: map[string]any{objects.FieldKeyID: "PER-X", objects.FieldKeyKind: objects.KindBacklogItem}}, "PER-X")
		require.ErrorIs(t, err, ErrPersonaNotFound)
	})

	t.Run("non_kernel_ref_is_not_checked", func(t *testing.T) {
		obj, err := requireExistingPersona(context.Background(), pkgctx.NewSystemSecurityContext(), &rosterListStub{}, "software_engineer")
		require.NoError(t, err)
		assert.Nil(t, obj)
	})
}

func TestBootPersonas_GH3575_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{
		"boot.go", "boot_personas.go", "prepare_context.go", "prepared_context.go",
		"boot_test.go", "boot_personas_3575_test.go", "prepare_context_test.go", "model_tier_routing_2836_test.go",
	} {
		violations, err := auditor.AuditFile(file)
		require.NoError(t, err, "AuditFile(%s)", file)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
