package mcp

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func findRegisteredTool(t *testing.T, server *Server, name string) Tool {
	t.Helper()
	for _, tool := range server.ListTools() {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %q not registered", name)
	return Tool{}
}

func TestRegisterReportTools(t *testing.T) {
	// Initialize a dummy server
	server := NewServer()
	RegisterReportTools(server)

	tools := server.ListTools()
	toolNames := make([]string, len(tools))
	for i, tool := range tools {
		toolNames[i] = tool.Name
	}

	// Verify our 6 tools are registered
	assert.Contains(t, toolNames, GetToolName("report_pcs"))
	assert.Contains(t, toolNames, GetToolName("report_edd"))
	assert.Contains(t, toolNames, GetToolName("report_blockers"))
	assert.Contains(t, toolNames, GetToolName("report_maturation"))
	assert.Contains(t, toolNames, GetToolName("report_vitality"))
	assert.Contains(t, toolNames, GetToolName("report_qa_success"))

	// Verify handler exists for pcs — do not invoke it here. Handlers shell out via
	// findExecutableBinary; historically a bad resolution to this test binary
	// (mcp.test) fork-bombed the host when the handler was called under go test.
	for _, tool := range tools {
		if tool.Name == GetToolName("report_pcs") {
			require.NotNil(t, tool.Handler)
		}
	}
}

func TestNewReportHandlers(t *testing.T) {
	server := NewServer()
	server.SetProjectRoot(t.TempDir())
	RegisterReportTools(server)

	tools := server.ListTools()

	for _, tool := range tools {
		if tool.Name == GetToolName("report_maturation") {
			require.NotNil(t, tool.Handler)
			res, err := tool.Handler(context.Background(), map[string]any{})
			require.NoError(t, err)
			require.NotNil(t, res)
			m := res.(map[string]any)
			assert.Equal(t, "maturation", m["report_type"])
		}
		if tool.Name == GetToolName("report_vitality") {
			require.NotNil(t, tool.Handler)
			res, err := tool.Handler(context.Background(), map[string]any{})
			require.NoError(t, err)
			require.NotNil(t, res)
			m := res.(map[string]any)
			assert.Equal(t, "vitality", m["report_type"])
		}
		if tool.Name == GetToolName("report_qa_success") {
			require.NotNil(t, tool.Handler)
			res, err := tool.Handler(context.Background(), map[string]any{})
			require.NoError(t, err)
			require.NotNil(t, res)
			m := res.(map[string]any)
			assert.Equal(t, "qa_success", m["report_type"])
		}
	}
}

func TestReportTools_FreshEmptyWorkspaceReportsHonestZerosAndLiveRuntime(t *testing.T) {
	tmpRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpRoot, paths.ProcessDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpRoot, paths.ProjectDataDir, paths.ObjectDraftsDir), paths.DirPerm755))

	server := NewServer()
	server.SetProjectRoot(tmpRoot)
	RegisterReportTools(server)

	t.Run("maturation_empty_workspace", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_maturation"))
		callerArgs := map[string]any{}
		res, err := tool.Handler(context.Background(), callerArgs)
		require.NoError(t, err)
		assert.Empty(t, callerArgs, "caller args map must not be mutated")

		m := res.(map[string]any)
		data := m["data"].(map[string]any)
		assert.Equal(t, 0, data["objects_matured"])
		assert.Equal(t, 0, data["objects_draft"])
		assert.Equal(t, 0, data["objects_pending"])
	})

	t.Run("qa_success_empty_workspace", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_qa_success"))
		callerArgs := map[string]any{}
		res, err := tool.Handler(context.Background(), callerArgs)
		require.NoError(t, err)
		assert.Empty(t, callerArgs, "caller args map must not be mutated")

		m := res.(map[string]any)
		data := m["data"].(map[string]any)
		assert.Equal(t, 0, data["tests_passed"])
		assert.Equal(t, 0, data["tests_failed"])
		assert.Equal(t, 0, data["tests_skipped"])
		assert.Equal(t, 0.0, data["coverage_pct"])
	})

	t.Run("vitality_live_runtime_initialized_workspace", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_vitality"))
		callerArgs := map[string]any{}
		res, err := tool.Handler(context.Background(), callerArgs)
		require.NoError(t, err)
		assert.Empty(t, callerArgs, "caller args map must not be mutated")

		m := res.(map[string]any)
		data := m["data"].(map[string]any)
		assert.Equal(t, "healthy", data["circuit_health"])
		assert.Equal(t, vitalityHealthyBaseScore, data["health_score"])
		assert.Greater(t, data["memory_usage_mb"].(float64), 0.0)
		goroutines := data["goroutine_count"].(int)
		assert.GreaterOrEqual(t, goroutines, 1)
		// Sanity check that goroutine_count tracks the live Go runtime rather than a stale constant.
		assert.InDelta(t, runtime.NumGoroutine(), goroutines, 50)
	})
}

func TestReportTools_UninitializedWorkspaceVitality(t *testing.T) {
	tmpRoot := t.TempDir() // No .zqk directory created.
	server := NewServer()
	server.SetProjectRoot(tmpRoot)
	RegisterReportTools(server)

	tool := findRegisteredTool(t, server, GetToolName("report_vitality"))
	res, err := tool.Handler(context.Background(), nil)
	require.NoError(t, err)

	m := res.(map[string]any)
	data := m["data"].(map[string]any)
	assert.Equal(t, vitalityCircuitUninitialized, data["circuit_health"])
	assert.Equal(t, vitalityUninitializedBaseScore, data["health_score"])
}

func TestReportTools_PopulatedWorkspaceCounts(t *testing.T) {
	tmpRoot := t.TempDir()

	// Draft plane objects (2 draft files)
	draftDir := filepath.Join(tmpRoot, paths.ProjectDataDir, paths.ObjectDraftsDir, "goal", "ab")
	require.NoError(t, fileutil.MkdirAll(draftDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(draftDir, "GOAL-1.yaml"), []byte("id: GOAL-1\nstatus: draft\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(draftDir, "GOAL-2.yaml"), []byte("id: GOAL-2\nstatus: conceptual\n")))

	// CAS objects under .zqk/process/
	goalsDir := filepath.Join(tmpRoot, paths.ProcessGoalsDir)
	bliDir := filepath.Join(tmpRoot, paths.ProcessBacklogDir)
	trDir := filepath.Join(tmpRoot, paths.ProcessDir, "test_results")
	require.NoError(t, fileutil.MkdirAll(goalsDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(bliDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(trDir, paths.DirPerm755))

	// 2 matured goals
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(goalsDir, "g1.yaml"), []byte("id: G1\nstatus: active\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(goalsDir, "g2.yaml"), []byte("id: G2\nstatus: complete\n")))
	// 1 conceptual CAS object (counts as draft) + 2 pending CAS objects
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(bliDir, "b1.yaml"), []byte("id: B1\nstatus: conceptual\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(bliDir, "b2.yaml"), []byte("id: B2\nstatus: in_progress\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(bliDir, "b3.yaml"), []byte("id: B3\nstatus: planned\n")))
	// 2 test_result objects (also CAS YAML: tr1 status=verified -> matured, tr2 status=failed -> pending)
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(trDir, "tr1.yaml"),
		[]byte("id: TR1\nkind: test_result\nstatus: verified\ntests_passed: 18\ntests_failed: 2\ntests_skipped: 1\ncoverage_pct: 82.5\n"),
	))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(trDir, "tr2.yaml"),
		[]byte("id: TR2\nkind: test_result\nstatus: failed\npassed: 7\nfailed: 0\nskipped: 0\ncoverage_pct: 91.5\n"),
	))

	server := NewServer()
	server.SetProjectRoot(tmpRoot)
	RegisterReportTools(server)

	t.Run("maturation_reflects_workspace", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_maturation"))
		res, err := tool.Handler(context.Background(), map[string]any{})
		require.NoError(t, err)

		data := res.(map[string]any)["data"].(map[string]any)
		// Matured: g1 (active) + g2 (complete) + tr1 (verified) = 3
		// Draft: GOAL-1 + GOAL-2 (draft plane) + b1 (conceptual) = 3
		// Pending: b2 (in_progress) + b3 (planned) + tr2 (failed) = 3
		assert.Equal(t, 3, data["objects_matured"])
		assert.Equal(t, 3, data["objects_draft"])
		assert.Equal(t, 3, data["objects_pending"])
	})

	t.Run("qa_success_reflects_test_results", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_qa_success"))
		res, err := tool.Handler(context.Background(), map[string]any{})
		require.NoError(t, err)

		m := res.(map[string]any)
		data := m["data"].(map[string]any)
		assert.Equal(t, 25, data["tests_passed"])
		assert.Equal(t, 2, data["tests_failed"])
		assert.Equal(t, 1, data["tests_skipped"])
		assert.Equal(t, 87.0, data["coverage_pct"])
		assert.Equal(t, "failed", m["status"])
	})
}

func TestReportTools_QASuccessFallsBackToTestCases(t *testing.T) {
	tmpRoot := t.TempDir()
	tcDir := filepath.Join(tmpRoot, paths.ProcessTestCasesDir)
	require.NoError(t, fileutil.MkdirAll(tcDir, paths.DirPerm755))

	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(tcDir, "tc1.yaml"), []byte("id: TST-1\nkind: test_case\nstatus: complete\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(tcDir, "tc2.yaml"), []byte("id: TST-2\nkind: test_case\nstatus: verified\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(tcDir, "tc3.yaml"), []byte("id: TST-3\nkind: test_case\nstatus: skipped\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(tcDir, "tc4.yaml"), []byte("id: TST-4\nkind: test_case\nstatus: planned\n")))

	server := NewServer()
	server.SetProjectRoot(tmpRoot)
	RegisterReportTools(server)

	tool := findRegisteredTool(t, server, GetToolName("report_qa_success"))
	res, err := tool.Handler(context.Background(), map[string]any{})
	require.NoError(t, err)

	data := res.(map[string]any)["data"].(map[string]any)
	assert.Equal(t, 2, data["tests_passed"])
	assert.Equal(t, 0, data["tests_failed"])
	assert.Equal(t, 1, data["tests_skipped"])
	assert.Equal(t, 0.0, data["coverage_pct"])
}

func TestReportTools_CallerOverridesTakePrecedence(t *testing.T) {
	tmpRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpRoot, paths.ProcessDir), paths.DirPerm755))

	server := NewServer()
	server.SetProjectRoot(tmpRoot)
	RegisterReportTools(server)

	t.Run("maturation_override", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_maturation"))
		args := map[string]any{"objects_matured": 11, "objects_draft": 4}
		res, err := tool.Handler(context.Background(), args)
		require.NoError(t, err)
		assert.Len(t, args, 2, "caller args map must not be mutated")

		data := res.(map[string]any)["data"].(map[string]any)
		assert.Equal(t, 11, data["objects_matured"])
		assert.Equal(t, 4, data["objects_draft"])
		assert.Equal(t, 0, data["objects_pending"])
	})

	t.Run("vitality_override", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_vitality"))
		args := map[string]any{"health_score": 77, "circuit_health": "degraded"}
		res, err := tool.Handler(context.Background(), args)
		require.NoError(t, err)
		assert.Len(t, args, 2, "caller args map must not be mutated")

		data := res.(map[string]any)["data"].(map[string]any)
		assert.Equal(t, 77, data["health_score"])
		assert.Equal(t, "degraded", data["circuit_health"])
		assert.Greater(t, data["memory_usage_mb"].(float64), 0.0)
	})

	t.Run("qa_success_override", func(t *testing.T) {
		tool := findRegisteredTool(t, server, GetToolName("report_qa_success"))
		args := map[string]any{"tests_passed": 99, "coverage_pct": 88.5}
		res, err := tool.Handler(context.Background(), args)
		require.NoError(t, err)
		assert.Len(t, args, 2, "caller args map must not be mutated")

		data := res.(map[string]any)["data"].(map[string]any)
		assert.Equal(t, 99, data["tests_passed"])
		assert.Equal(t, 0, data["tests_failed"])
		assert.Equal(t, 0, data["tests_skipped"])
		assert.Equal(t, 88.5, data["coverage_pct"])
	})
}
