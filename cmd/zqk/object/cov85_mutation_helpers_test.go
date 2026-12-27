package object

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const cov85Reason = "cov85 reason code with five words"

func TestCov85EnforceOverrideFriction_ReasonDryRunAndProc(t *testing.T) {
	t.Setenv(zqkenv.EnvCI().Name(), "true")
	st := &cov85ObjStorage{}
	cmd := newCov85BareCmd("json", []string{"dry-run"}, []string{"reason-code"})
	proc := attachCov85Proc(t, cmd, st, t.TempDir()).proc

	err := enforceOverrideFrictionFromFlags(cmd, nil, "BLI-1", objects.KindBacklogItem, "")
	require.ErrorContains(t, err, "--reason-code is required when using --override")

	setCov85Flags(t, cmd, "reason-code", cov85Reason, "dry-run", "true")
	require.ErrorContains(t, enforceOverrideFrictionFromFlags(cmd, proc, "BLI-1", objects.KindBacklogItem, ""), "blocked in CI")

	setCov85Flags(t, cmd, "dry-run", "false")
	require.NoError(t, enforceOverrideFrictionFromFlags(cmd, nil, "BLI-1", objects.KindBacklogItem, ""))
	require.ErrorContains(t, enforceOverrideFrictionFromFlags(cmd, proc, "BLI-1", objects.KindBacklogItem, ""), "blocked in CI")
	assert.Empty(t, st.created, "a refused override must not record process debt")
}

func TestCov85ConfigureRelaxedMode_InstallsCacheChecker(t *testing.T) {
	t.Cleanup(func() { storage.SetCacheChecker(nil) })
	storage.SetCacheChecker(nil)
	cmd := newCov85BareCmd("json", []string{"relaxed"}, nil)
	proc := attachCov85Proc(t, cmd, &cov85ObjStorage{}, t.TempDir()).proc

	configureRelaxedMode(nil, proc)
	configureRelaxedMode(cmd, proc)
	assert.Nil(t, storage.GetCacheChecker(), "relaxed=false must not install a checker")

	setCov85Flags(t, cmd, "relaxed", "true")
	configureRelaxedMode(cmd, proc)
	assert.NotNil(t, storage.GetCacheChecker())
}

func TestCov85ReadRequiredFileFlag(t *testing.T) {
	_, _, err := readRequiredFileFlag(newCov85BareCmd("json", nil, nil))
	require.Error(t, err, "missing --file flag definition")

	cmd := newCov85BareCmd("json", nil, []string{"file"})
	_, _, err = readRequiredFileFlag(cmd)
	require.ErrorContains(t, err, "--file is required")

	missing := filepath.Join(t.TempDir(), "absent.yaml")
	setCov85Flags(t, cmd, "file", missing)
	path, _, err := readRequiredFileFlag(cmd)
	require.ErrorContains(t, err, "failed to read file")
	assert.Equal(t, missing, path)

	present := filepath.Join(t.TempDir(), "spec.yaml")
	require.NoError(t, fileutil.WriteFile(present, []byte("title: x\n"), 0o600))
	setCov85Flags(t, cmd, "file", present)
	path, data, err := readRequiredFileFlag(cmd)
	require.NoError(t, err)
	assert.Equal(t, present, path)
	assert.Equal(t, "title: x\n", string(data))
}

func TestCov85ResolveSingleObjectIDAndDryRunErrors(t *testing.T) {
	cmd := newCov85BareCmd("json", []string{"relaxed"}, nil)
	proc := attachCov85Proc(t, cmd, &cov85ObjStorage{listErr: errCov85Obj}, t.TempDir()).proc

	_, err := resolveSingleObjectID(cmd, proc, []string{"no object answers to this phrase"})
	require.ErrorContains(t, err, "semantic routing failed")

	handled, err := handleDryRunAndRelaxed(cmd, proc, func() (bool, error) { return true, errCov85Obj })
	require.ErrorIs(t, err, errCov85Obj)
	assert.False(t, handled)
}

func TestCov85ResolveIDValidator_FallsBackToGlobal(t *testing.T) {
	assert.Same(t, validation.GetIDValidator(), resolveIDValidator(nil))

	cmd := newCov85BareCmd("json", nil, nil)
	proc := attachCov85Proc(t, cmd, &cov85ObjStorage{}, t.TempDir()).proc
	assert.Same(t, validation.GetIDValidator(), resolveIDValidator(proc), "non-file providers use the global validator")
	require.NoError(t, validateObjectIDIfProvided(proc, objects.KindBacklogItem, map[string]any{objects.FieldKeyTitle: "no id"}))
}
