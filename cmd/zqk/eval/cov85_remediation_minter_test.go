package eval

import (
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	pkgeval "github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// cov85MinterStorage is an in-memory provider recording what MintRemediation passes to Create and Read.
type cov85MinterStorage struct {
	storage.ObjectStorageProvider
	assignID   string
	createErr  error
	readErr    error
	readNil    bool
	objs       map[string]map[string]any
	createCtx  context.Context
	createSec  *pkgctx.SecurityContext
	readIDs    []string
	createdObj map[string]any
}

func (s *cov85MinterStorage) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	s.createCtx, s.createSec, s.createdObj = ctx, sec, obj
	if s.createErr != nil {
		return s.createErr
	}
	if s.assignID != "" {
		obj[objects.FieldKeyID] = s.assignID
		if s.objs == nil {
			s.objs = map[string]map[string]any{}
		}
		s.objs[s.assignID] = obj
	}
	return nil
}

func (s *cov85MinterStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	s.readIDs = append(s.readIDs, id)
	if s.readErr != nil {
		return nil, s.readErr
	}
	if s.readNil {
		return nil, nil
	}
	return s.objs[id], nil
}

func cov85MinterCmd(st storage.ObjectStorageProvider) *cobra.Command {
	cmd := &cobra.Command{Use: "eval"}
	cmd.SetContext(cliapp.WithStorageProvider(context.Background(), st))
	return cmd
}

func cov85MinterInputs() (*pkgeval.EvalTemplate, *pkgeval.EvalResult) {
	return &pkgeval.EvalTemplate{TemplateID: "EVT-COV85"}, &pkgeval.EvalResult{Target: "pkg/cov85", CompositeScore: 0.25}
}

func TestCov85MintRemediation_PersistsAndReadsBack(t *testing.T) {
	t.Parallel()
	st := &cov85MinterStorage{assignID: "TDE-COV85-1"}
	tmpl, res := cov85MinterInputs()

	id, err := newKernelRemediationMinter(cov85MinterCmd(st), "").MintRemediation(context.Background(), tmpl, res)
	require.NoError(t, err)
	assert.Equal(t, "TDE-COV85-1", id)
	assert.Equal(t, []string{"TDE-COV85-1"}, st.readIDs)
	assert.Equal(t, objects.KindTechnicalDebt, st.createdObj[objects.FieldKeyKind])
	assert.True(t, pkgctx.GetPromoteOnCreate(st.createCtx))
	assert.True(t, storage.IsCLIOperation(st.createCtx, nil))
	require.NotNil(t, st.createSec)
	assert.Equal(t, pkgctx.SystemAccountID, st.createSec.AccountID)
}

func TestCov85MintRemediation_UsesCallerSecurityContext(t *testing.T) {
	t.Parallel()
	st := &cov85MinterStorage{assignID: "TDE-COV85-2"}
	caller := pkgctx.NewSecurityContext("ACC-COV85", []string{"engineer"}, []string{"read"})
	ctx := pkgctx.WithSecurityContext(context.Background(), caller)
	tmpl, res := cov85MinterInputs()

	_, err := newKernelRemediationMinter(cov85MinterCmd(st), "").MintRemediation(ctx, tmpl, res)
	require.NoError(t, err)
	assert.Same(t, caller, st.createSec)
}

func TestCov85MintRemediation_NoStorage(t *testing.T) {
	t.Parallel()
	tmpl, res := cov85MinterInputs()
	cmd := &cobra.Command{Use: "eval"}
	cmd.SetContext(context.Background())

	id, err := newKernelRemediationMinter(cmd, "").MintRemediation(context.Background(), tmpl, res)
	require.ErrorIs(t, err, pkgeval.ErrRemediationNotRecorded)
	require.ErrorIs(t, err, cliapp.ErrStorageNotInContext)
	assert.Contains(t, err.Error(), "open kernel storage")
	assert.Empty(t, id)
}

func TestCov85MintRemediation_StorageFailures(t *testing.T) {
	t.Parallel()
	errBoom := errors.New("cov85 storage boom")
	cases := []struct {
		name    string
		st      *cov85MinterStorage
		wantMsg string
		wantErr error
	}{
		{"create fails", &cov85MinterStorage{createErr: errBoom}, "create technical_debt", errBoom},
		{"no id assigned", &cov85MinterStorage{}, "storage assigned no technical_debt id", nil},
		{"read back fails", &cov85MinterStorage{assignID: "TDE-COV85-R", readErr: errBoom}, "TDE-COV85-R not readable after create", errBoom},
		{"read back missing", &cov85MinterStorage{assignID: "TDE-COV85-N", readNil: true}, "TDE-COV85-N not found after create", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpl, res := cov85MinterInputs()
			id, err := newKernelRemediationMinter(cov85MinterCmd(tc.st), "").MintRemediation(context.Background(), tmpl, res)
			require.ErrorIs(t, err, pkgeval.ErrRemediationNotRecorded)
			assert.Contains(t, err.Error(), tc.wantMsg)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			}
			assert.Empty(t, id)
		})
	}
}
