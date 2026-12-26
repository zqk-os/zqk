package docman

import (
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type errOutputWriter struct {
	err error
}

func (w errOutputWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type noopStorageProvider struct {
	storage.ObjectStorageProvider
}

func TestBoundary_ReadOptionalFlags_MissingFlagsReturnZeroValues(t *testing.T) {
	t.Parallel()

	bareCmd := &cobra.Command{Use: "bare"}
	var flags clipkg.FlagBag

	assert.False(t, readOptionalBoolFlag(&flags, bareCmd, "nonexistent-bool"))
	assert.Equal(t, emptyValue, readOptionalStringFlag(&flags, bareCmd, "nonexistent-str"))
	assert.NoError(t, flags.Err())
}

func TestBoundary_ResolveDocmanContext_ExistingProviderAndInitError(t *testing.T) {
	tmpDir, _ := createElevationTestWorkspace(t)

	// 1. Existing storage provider already in command context is reused directly.
	stubProvider := &noopStorageProvider{}
	cmdWithProvider := NewRegisterCmd()
	cmdWithProvider.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), stubProvider))

	cmdCtx, profile, projectRoot, sp, err := resolveDocmanContext(cmdWithProvider)
	require.NoError(t, err)
	assert.NotNil(t, cmdCtx)
	assert.Equal(t, string(pkgctx.ProfileHuman), profile)
	assert.Equal(t, tmpDir, projectRoot)
	assert.Same(t, stubProvider, sp)

	// 2. Canceled context without an injected provider fails closed in storage cache GetOrCreate.
	canceledCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	cancel()
	cmdCanceled := NewRegisterCmd()
	cmdCanceled.SetContext(canceledCtx)

	_, _, _, spErr, err := resolveDocmanContext(cmdCanceled)
	require.Error(t, err)
	assert.Nil(t, spErr)
	assert.Contains(t, err.Error(), "failed to initialize storage factory")
}

func TestBoundary_RunRegister_FlagErrors(t *testing.T) {
	t.Parallel()

	env := &docmanEnv{
		ctx:     context.Background(),
		profile: string(pkgctx.ProfileHuman),
		logger:  logging.GetLoggerFromProfile(string(pkgctx.ProfileHuman)),
	}

	// 1. Optional flag with mismatched type surfaces via FlagBag.Err().
	badFlagCmd := &cobra.Command{Use: "bad-register-flag"}
	badFlagCmd.Flags().Int("dry-run", 1, "mismatched flag type")
	err := runRegister(badFlagCmd, env)
	require.Error(t, err)

	// 2. Missing/invalid path flag returns wrapped path flag error.
	badPathCmd := &cobra.Command{Use: "bad-register-path"}
	badPathCmd.Flags().Int("path", 1, "mismatched path flag type")
	err = runRegister(badPathCmd, env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get path flag")
}

func TestBoundary_RunRegister_InterruptedPartialSummaryWriteError(t *testing.T) {
	tmpDir, _ := createElevationTestWorkspace(t)

	writeElevationTestFile(t, tmpDir, "docs/boundary/a.md", "# Boundary A\nFirst doc.")
	writeElevationTestFile(t, tmpDir, "docs/boundary/b.md", "# Boundary B\nSecond doc.")

	factory, err := storage.NewStorageFactory(context.Background(), tmpDir)
	require.NoError(t, err)
	baseStorage := factory.GetStorageForKind(objects.KindDocEntry)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wrappedStorage := &interceptStorageProvider{
		ObjectStorageProvider: baseStorage,
		onCreate: func() {
			cancel()
		},
	}

	failW := errOutputWriter{err: errors.New("simulated output write failure")}
	ctx = pkgctx.WithCommandOutputWriter(ctx, failW)

	cmd := NewRegisterCmd()
	cmd.SetContext(ctx)
	cmd.SetOut(failW)
	cmd.SetErr(failW)

	env := &docmanEnv{
		ctx:             ctx,
		profile:         string(pkgctx.ProfileHuman),
		projectRoot:     tmpDir,
		storageProvider: wrappedStorage,
		logger:          logging.GetLoggerFromProfile(string(pkgctx.ProfileHuman)),
		subtrees:        []string{"docs/boundary"},
		shippedOnly:     false,
	}

	runErr := runRegister(cmd, env)
	require.Error(t, runErr)
	assert.Contains(t, runErr.Error(), "failed to register documentation (created 1, skipped 0)")
}

func TestBoundary_ParseVerifyOptions_FlagErrorsAndRenderWriteError(t *testing.T) {
	t.Parallel()

	env := &docmanEnv{
		ctx:     context.Background(),
		profile: string(pkgctx.ProfileHuman),
		logger:  logging.GetLoggerFromProfile(string(pkgctx.ProfileHuman)),
	}

	// 1. Valid ids flag + invalid path flag type.
	badPathCmd := &cobra.Command{Use: "bad-verify-path"}
	badPathCmd.Flags().StringSlice("ids", nil, "ids")
	badPathCmd.Flags().Int(flagDocmanVerifyPath, 7, "invalid path flag type")
	_, _, err := parseVerifyOptions(badPathCmd, env)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get path flag")

	// 2. Valid ids & path flags + invalid optional bool flag type surfaces via flags.Err().
	badOptCmd := &cobra.Command{Use: "bad-verify-opt"}
	badOptCmd.Flags().StringSlice("ids", nil, "ids")
	badOptCmd.Flags().StringArray(flagDocmanVerifyPath, nil, "path")
	badOptCmd.Flags().Int("strict", 1, "invalid strict flag type")
	_, _, err = parseVerifyOptions(badOptCmd, env)
	require.Error(t, err)

	// 3. renderVerifyOutput propagates cli.WriteOutput error.
	writeErr := errors.New("simulated verify write error")
	failW := errOutputWriter{err: writeErr}
	outCmd := NewVerifyCmd()
	outCmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), failW))
	outCmd.SetOut(failW)

	err = renderVerifyOutput(outCmd, "table", docman.VerifyOptions{}, &docman.VerificationResult{
		TotalChecked: 1,
		Passed:       1,
	})
	require.ErrorIs(t, err, writeErr)
}
