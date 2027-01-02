package cli

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestResolveContextProjectRoot_PrecedenceAndFallback(t *testing.T) {
	// 1. Explicit project root in command context wins (and trims whitespace).
	cmdWithCtx := &cobra.Command{Use: "ctx-root"}
	SetContext(cmdWithCtx, ContextForProjectRoot("  /tmp/explicit-root  "))
	got, err := ResolveContextProjectRoot(cmdWithCtx)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/explicit-root", got)

	// 2. Empty context falls back to ResolveProjectRoot(".") via env override.
	envRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Key, envRoot)
	cmdNoCtx := &cobra.Command{Use: "env-root"}
	SetContext(cmdNoCtx, nil)
	gotEnv, err := ResolveContextProjectRoot(cmdNoCtx)
	require.NoError(t, err)
	assert.Equal(t, envRoot, gotEnv)

	// 3. No context, no env override, and cwd outside any project returns error.
	t.Setenv(zqkenv.ProjectRoot().Key, "")
	t.Setenv(zqkenv.TestRoot().Key, "")
	isolated := t.TempDir()
	t.Chdir(isolated)
	_, err = ResolveContextProjectRoot(cmdNoCtx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func setupNonProjectParentWithChild(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv(zqkenv.ProjectRoot().Key, "")
	t.Setenv(zqkenv.TestRoot().Key, "")

	parent := t.TempDir()
	child := filepath.Join(parent, "one")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(child, paths.ProjectDataDir), 0o755))
	t.Chdir(parent)
	return parent, child
}

func TestRequireInitializedProjectRoot_RefusesNonProjectDir(t *testing.T) {
	parent, child := setupNonProjectParentWithChild(t)

	cmd := &cobra.Command{Use: "probe"}
	SetContext(cmd, ContextForProjectRoot("."))
	_, err := RequireInitializedProjectRoot(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kernel not initialized")
	assert.False(t, fileutil.Exists(filepath.Join(parent, paths.ProjectDataDir)), "must not create .zqk in non-project parent")

	// Explicit uninitialized context root also refuses.
	SetContext(cmd, ContextForProjectRoot(parent))
	_, err = RequireInitializedProjectRoot(cmd)
	require.Error(t, err)

	// Child project succeeds when cwd is inside child.
	t.Chdir(child)
	SetContext(cmd, nil)
	got, err := RequireInitializedProjectRoot(cmd)
	require.NoError(t, err)
	wantChild, err := filepath.EvalSymlinks(child)
	require.NoError(t, err)
	gotEval, err := filepath.EvalSymlinks(got)
	require.NoError(t, err)
	assert.Equal(t, wantChild, gotEval)
}

func TestWithInitializedProcessor_RefusesNonProjectDir(t *testing.T) {
	parent, _ := setupNonProjectParentWithChild(t)

	called := false
	wrapped := WithInitializedProcessor(func(*cobra.Command, []string, *Processor) error {
		called = true
		return nil
	})

	cmd := &cobra.Command{Use: "probe"}
	SetContext(cmd, ContextForProjectRoot("."))
	err := wrapped(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kernel not initialized")
	assert.False(t, called, "handler must not execute without initialized project root")
	assert.False(t, fileutil.Exists(filepath.Join(parent, paths.ProjectDataDir)), "must not create .zqk in non-project parent")
}

func TestProcessorWithProjectRoot_AllPaths(t *testing.T) {
	// 1. Missing CLI context causes processor initialization failure.
	cmdMissing := &cobra.Command{Use: "missing-ctx"}
	SetContext(cmdMissing, nil)
	proc, root, err := ProcessorWithProjectRoot(cmdMissing, func(*cobra.Command) (string, error) {
		return "/unused", nil
	})
	require.Error(t, err)
	assert.Nil(t, proc)
	assert.Empty(t, root)
	assert.Contains(t, err.Error(), "initialize processor")

	// 2. Explicit project root on processor bypasses fallback.
	stub := &stubSessionStorage{}
	explicitRoot := t.TempDir()
	cmdExplicit := &cobra.Command{Use: "explicit-root"}
	cmdExplicit.SetContext(WithStorageProvider(pkgctx.NewSystemContext(), stub))
	SetContext(cmdExplicit, ContextForProjectRoot(explicitRoot))

	fallbackCalled := false
	proc, root, err = ProcessorWithProjectRoot(cmdExplicit, func(*cobra.Command) (string, error) {
		fallbackCalled = true
		return "/should-not-run", nil
	})
	require.NoError(t, err)
	require.NotNil(t, proc)
	assert.False(t, fallbackCalled)
	wantAbs, absErr := filepath.Abs(explicitRoot)
	require.NoError(t, absErr)
	assert.Equal(t, wantAbs, root)

	// 3. Empty CLI ProjectRoot outside any project still initializes via fallback "." root.
	t.Setenv(zqkenv.ProjectRoot().Key, "")
	t.Setenv(zqkenv.TestRoot().Key, "")
	t.Chdir(t.TempDir())

	cmdEmptyRoot := &cobra.Command{Use: "empty-root"}
	cmdEmptyRoot.SetContext(WithStorageProvider(pkgctx.NewSystemContext(), stub))
	SetContext(cmdEmptyRoot, &Context{Context: &clictx.Context{}, Format: FormatTable})

	proc, root, err = ProcessorWithProjectRoot(cmdEmptyRoot, func(*cobra.Command) (string, error) {
		return "/fallback-root", nil
	})
	require.NoError(t, err)
	require.NotNil(t, proc)
	assert.NotEmpty(t, root)
}

func TestJSONOutputAndProjectRoot(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{Use: "json-out"}
	cmd.Flags().Bool("json", false, "")
	require.NoError(t, cmd.Flags().Set("json", "true"))

	jsonOut, root, err := JSONOutputAndProjectRoot(cmd, func(*cobra.Command) (string, error) {
		return "/proj", nil
	})
	require.NoError(t, err)
	assert.True(t, jsonOut)
	assert.Equal(t, "/proj", root)

	wantErr := errors.New("root lookup failed")
	jsonOut, root, err = JSONOutputAndProjectRoot(cmd, func(*cobra.Command) (string, error) {
		return "", wantErr
	})
	require.ErrorIs(t, err, wantErr)
	assert.True(t, jsonOut)
	assert.Empty(t, root)

	flagErr := errors.New("bad flag")
	resolved := false
	jsonOut, root, err = JSONOutputAndProjectRootAfterFlags(cmd, flagErr, func(*cobra.Command) (string, error) {
		resolved = true
		return "/proj", nil
	})
	require.ErrorIs(t, err, flagErr)
	assert.False(t, jsonOut)
	assert.Empty(t, root)
	assert.False(t, resolved)

	jsonOut, root, err = JSONOutputAndProjectRootAfterFlags(cmd, nil, func(*cobra.Command) (string, error) {
		return "/proj", nil
	})
	require.NoError(t, err)
	assert.True(t, jsonOut)
	assert.Equal(t, "/proj", root)
}

func TestParseAndWithExpiresInDuration(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		input   string
		want    time.Duration
		wantErr bool
	}{
		{name: "empty", input: "", want: 0},
		{name: "whitespace", input: "   ", want: 0},
		{name: "valid_hours_and_minutes", input: " 2h30m ", want: 2*time.Hour + 30*time.Minute},
		{name: "invalid_zero", input: "0s", wantErr: true},
		{name: "invalid_negative", input: "-15m", wantErr: true},
		{name: "invalid_syntax", input: "tomorrow", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseExpiresInDuration(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "invalid --expires-in duration")
				assert.Zero(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	var received time.Duration
	err := WithExpiresInDuration("45m", func(d time.Duration) error {
		received = d
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 45*time.Minute, received)

	callbackRan := false
	err = WithExpiresInDuration("-1s", func(time.Duration) error {
		callbackRan = true
		return nil
	})
	require.Error(t, err)
	assert.False(t, callbackRan)

	cbErr := errors.New("callback boom")
	err = WithExpiresInDuration("10s", func(time.Duration) error {
		return cbErr
	})
	require.ErrorIs(t, err, cbErr)
}

func TestAttestationFlags_CommandContext_AndRequireNoSessionOrStorage(t *testing.T) {
	t.Parallel()

	// AttestationSelectionFlags when flags exist.
	cmd := &cobra.Command{Use: "attest"}
	cmd.Flags().Bool("staged", false, "")
	cmd.Flags().String("range", "", "")
	cmd.Flags().String("attestation", "", "")
	require.NoError(t, cmd.Flags().Set("staged", "true"))
	require.NoError(t, cmd.Flags().Set("range", "HEAD~2..HEAD"))
	require.NoError(t, cmd.Flags().Set("attestation", "ATT-123"))

	staged, commitRange, attestID := AttestationSelectionFlags(cmd)
	assert.True(t, staged)
	assert.Equal(t, "HEAD~2..HEAD", commitRange)
	assert.Equal(t, "ATT-123", attestID)

	// AttestationSelectionFlags when flags are absent returns zero values.
	bare := &cobra.Command{Use: "bare"}
	staged, commitRange, attestID = AttestationSelectionFlags(bare)
	assert.False(t, staged)
	assert.Empty(t, commitRange)
	assert.Empty(t, attestID)

	// CommandContext returns Background when nil, and preserves attached context.
	bg := CommandContext(bare)
	require.NotNil(t, bg)
	type ctxKey struct{}
	custom := context.WithValue(context.Background(), ctxKey{}, "present")
	bare.SetContext(custom)
	assert.Equal(t, "present", CommandContext(bare).Value(ctxKey{}))

	// RequireNoSessionOrStorage clears both requirements.
	reqCmd := &cobra.Command{Use: "standalone"}
	RequireNoSessionOrStorage(reqCmd)
	req := GetCommandRequirements(reqCmd, nil)
	assert.False(t, req.RequiresSession)
	assert.False(t, req.RequiresStorage)
}

func TestCheckedFlags_AndSkillSealVersionAndIssuer(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{Use: "seal"}
	cmd.Flags().Bool("strict", false, "")
	cmd.Flags().String("version", "", "")
	cmd.Flags().String("issuer", "", "")
	require.NoError(t, cmd.Flags().Set("strict", "true"))
	require.NoError(t, cmd.Flags().Set("version", "1.2.3"))
	require.NoError(t, cmd.Flags().Set("issuer", "zqk-ci"))

	strict, err := CheckedBoolFlag(cmd, "strict")
	require.NoError(t, err)
	assert.True(t, strict)

	_, err = CheckedBoolFlag(cmd, "missing-bool")
	require.Error(t, err)

	ver, err := CheckedStringFlag(cmd, "version")
	require.NoError(t, err)
	assert.Equal(t, "1.2.3", ver)

	_, err = CheckedStringFlag(cmd, "missing-str")
	require.Error(t, err)

	version, issuer, err := SkillSealVersionAndIssuer(cmd)
	require.NoError(t, err)
	assert.Equal(t, "1.2.3", version)
	assert.Equal(t, "zqk-ci", issuer)

	// Missing --version returns error.
	noVerCmd := &cobra.Command{Use: "no-ver"}
	_, _, err = SkillSealVersionAndIssuer(noVerCmd)
	require.Error(t, err)

	// Present --version but missing --issuer returns error.
	noIssuerCmd := &cobra.Command{Use: "no-issuer"}
	noIssuerCmd.Flags().String("version", "1.0.0", "")
	_, _, err = SkillSealVersionAndIssuer(noIssuerCmd)
	require.Error(t, err)
}

func TestOptionalBoolFlag_AllPaths(t *testing.T) {
	t.Parallel()

	assert.False(t, OptionalBoolFlag(nil, "verbose"))

	cmd := &cobra.Command{Use: "opt-bool"}
	assert.False(t, OptionalBoolFlag(cmd, "missing"))

	cmd.Flags().String("mode", "fast", "")
	assert.False(t, OptionalBoolFlag(cmd, "mode"))

	cmd.Flags().Bool("verbose", false, "")
	assert.False(t, OptionalBoolFlag(cmd, "verbose"))

	require.NoError(t, cmd.Flags().Set("verbose", "true"))
	assert.True(t, OptionalBoolFlag(cmd, "verbose"))
}

func TestRequireContextAndLogger(t *testing.T) {
	cmdMissing := &cobra.Command{Use: "missing-ctx"}
	SetContext(cmdMissing, nil)
	ctx, logger, err := RequireContextAndLogger(cmdMissing)
	require.Error(t, err)
	assert.Nil(t, ctx)
	assert.Nil(t, logger)
	assert.Contains(t, err.Error(), "failed to get context")

	cmdPresent := &cobra.Command{Use: "present-ctx"}
	SetContext(cmdPresent, ContextForProjectRoot("/tmp/proj"))
	ctx, logger, err = RequireContextAndLogger(cmdPresent)
	require.NoError(t, err)
	require.NotNil(t, ctx)
	require.NotNil(t, logger)
}
