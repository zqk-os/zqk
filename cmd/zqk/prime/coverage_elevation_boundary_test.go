package prime

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	primepkg "github.com/zqk-os/zqk/pkg/prime"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingPrimeWriter struct{}

func (failingPrimeWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("simulated prime output write failure")
}

func runBufferedPrimeCmd(args ...string) (string, error) {
	cmd := NewPrimeCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return outBuf.String(), err
}

func TestCoverageElevation_PrimeFlagBagError(t *testing.T) {
	t.Parallel()

	bareCmd := &cobra.Command{Use: "prime"}
	err := runPrimeExecution(bareCmd, nil)
	require.Error(t, err)
}

func TestCoverageElevation_PrimeResolveProjectRootFromSubdir(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	repoRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(repoRoot, paths.ProjectDataDir), paths.DirPerm755))
	subDir := filepath.Join(repoRoot, "pkg", "nested")
	require.NoError(t, fileutil.MkdirAll(subDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(subDir, "sample.go"), []byte("package nested\nfunc Ping() {}\n"), paths.FilePerm644))

	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, fileutil.Chdir(origDir)) })

	require.NoError(t, fileutil.Chdir(subDir))

	output, err := runBufferedPrimeCmd("--verify=false")
	require.NoError(t, err)
	assert.Contains(t, output, "ZQK Brownfield Fast-Prime Engine")
	assert.Contains(t, output, "Files Scanned:      1")
}

func TestCoverageElevation_PrimeGetwdAndMarshalErrorSeams(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	origGetwd := primeGetwd
	origMarshalJSON := primeMarshalJSON
	origMarshalYAML := primeMarshalYAML
	t.Cleanup(func() {
		primeGetwd = origGetwd
		primeMarshalJSON = origMarshalJSON
		primeMarshalYAML = origMarshalYAML
	})

	primeGetwd = func() (string, error) {
		return "", errors.New("simulated getwd failure")
	}
	_, err := runBufferedPrimeCmd("--verify=false")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to determine working directory")
	primeGetwd = origGetwd

	repoRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoRoot, "main.go"), []byte("package main\nfunc main() {}\n"), paths.FilePerm644))

	primeMarshalJSON = func(_ any, _, _ string) ([]byte, error) {
		return nil, errors.New("simulated json marshal failure")
	}
	_, err = runBufferedPrimeCmd(repoRoot, "--format", "json", "--verify=false")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "simulated json marshal failure")
	primeMarshalJSON = origMarshalJSON

	primeMarshalYAML = func(_ any) ([]byte, error) {
		return nil, errors.New("simulated yaml marshal failure")
	}
	_, err = runBufferedPrimeCmd(repoRoot, "--format", "yaml", "--verify=false")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "simulated yaml marshal failure")
}

func TestCoverageElevation_RelativeCachePathFallbackAndBannerWarn(t *testing.T) {
	t.Parallel()

	absTarget := filepath.Join(t.TempDir(), "cache.idx")
	assert.Equal(t, absTarget, relativeCachePath("relative/root", absTarget))

	var outBuf bytes.Buffer
	bannerCmd := &cobra.Command{Use: "prime"}
	bannerCmd.SetOut(&outBuf)

	renderPrimeBanner(bannerCmd, &primepkg.PrimeResult{
		ProjectRoot:       "relative/root",
		FilesScanned:      3,
		LinesIndexed:      42,
		TrigramIndexPath:  absTarget,
		ASTIndexPath:      absTarget,
		DurationFormatted: "6.2s",
		TargetDurationMet: false,
	})

	output := outBuf.String()
	assert.Contains(t, output, "[WARN: exceeded 5s]")
	assert.Contains(t, output, absTarget)
}

func TestCoverageElevation_PrimeOutputWriterErrors(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoRoot, "main.go"), []byte("package main\nfunc main() {}\n"), paths.FilePerm644))

	for _, format := range []string{"json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			cmd := NewPrimeCmd()
			cmd.SetOut(failingPrimeWriter{})
			cmd.SetErr(failingPrimeWriter{})
			cmd.SetArgs([]string{repoRoot, "--format", format, "--verify=false"})

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "simulated prime output write failure")
		})
	}
}
