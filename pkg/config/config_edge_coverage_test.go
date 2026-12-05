package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProperty_OrDefaultAndRequired_AllTypes(t *testing.T) {
	t.Run("bool env true and false", func(t *testing.T) {
		p := Property[bool]{Name: "TestSec.FlagBool"}
		key := envKey(p.Name)
		t.Setenv(key, "true")
		assert.True(t, p.OrDefault(false))

		t.Setenv(key, "1")
		assert.True(t, p.OrDefault(false))

		t.Setenv(key, "false")
		assert.False(t, p.OrDefault(true))
	})

	t.Run("int and float64 env parsing", func(t *testing.T) {
		pi := Property[int]{Name: "TestSec.Count"}
		t.Setenv(envKey(pi.Name), "42")
		assert.Equal(t, 42, pi.OrDefault(7))

		pf := Property[float64]{Name: "TestSec.Ratio"}
		t.Setenv(envKey(pf.Name), "3.25")
		assert.InDelta(t, 3.25, pf.OrDefault(1.0), 0.001)
	})

	t.Run("Required reads env, value, or panics", func(t *testing.T) {
		ps := Property[string]{Name: "TestSec.ReqStr"}
		key := envKey(ps.Name)
		t.Setenv(key, "from-env")
		assert.Equal(t, "from-env", ps.Required())

		t.Setenv(key, "")
		val := "from-value"
		psWithVal := Property[string]{Name: "TestSec.ReqStr", Value: &val}
		assert.Equal(t, "from-value", psWithVal.Required())

		assert.Panics(t, func() {
			_ = Property[string]{Name: "TestSec.MissingReq"}.Required()
		})
	})

	t.Run("LLMTimeout accessor returns property", func(t *testing.T) {
		t.Setenv("ZQK_LLM_TIMEOUT", "45s")
		assert.Equal(t, "45s", LLMTimeout().OrDefault("30s"))
	})
}

func TestSchedulerLogsLoader_EdgeCases(t *testing.T) {
	t.Run("empty config path returns default", func(t *testing.T) {
		loader := &SchedulerLogsLoader{configPath: ""}
		cfg, err := loader.Load()
		require.NoError(t, err)
		assert.Equal(t, defaultMaxJobLogLines, cfg.JobLogs.MaxLines)
	})

	t.Run("missing file returns default", func(t *testing.T) {
		root := t.TempDir()
		assert.Equal(t, defaultMaxJobLogLines, GetMaxJobLogLines(root))
	})

	t.Run("valid yaml sets custom max lines", func(t *testing.T) {
		root := t.TempDir()
		cfgDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
		require.NoError(t, fileutil.MkdirAll(cfgDir, 0755))
		cfgPath := filepath.Join(cfgDir, "scheduler_logs_config.yaml")
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte("job_logs:\n  max_lines: 1200\n"), 0600))
		assert.Equal(t, 1200, GetMaxJobLogLines(root))
	})

	t.Run("non-positive max lines falls back to default", func(t *testing.T) {
		root := t.TempDir()
		cfgDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
		require.NoError(t, fileutil.MkdirAll(cfgDir, 0755))
		cfgPath := filepath.Join(cfgDir, "scheduler_logs_config.yaml")
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte("job_logs:\n  max_lines: 0\n"), 0600))
		assert.Equal(t, defaultMaxJobLogLines, GetMaxJobLogLines(root))
	})

	t.Run("invalid yaml returns parse error and GetMaxJobLogLines falls back", func(t *testing.T) {
		root := t.TempDir()
		cfgDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
		require.NoError(t, fileutil.MkdirAll(cfgDir, 0755))
		cfgPath := filepath.Join(cfgDir, "scheduler_logs_config.yaml")
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte("job_logs:\n  max_lines: [bad\n"), 0600))

		_, err := NewSchedulerLogsLoader(root).Load()
		require.Error(t, err)
		assert.Equal(t, defaultMaxJobLogLines, GetMaxJobLogLines(root))
	})
}
