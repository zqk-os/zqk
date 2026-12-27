package mutation_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestZQLExecutor_CreateGate_GH3533(t *testing.T) {
	errShortTitle := errors.New("title is too short")
	gate := func(_ context.Context, kind string, fields map[string]any) error {
		if len(objects.GetString(fields, objects.FieldKeyTitle)) < 5 {
			return errShortTitle
		}
		return nil
	}
	const seededID = "GOAL-1798323766000000000-a3533c01"
	cases := []struct {
		name      string
		script    string
		dryRun    bool
		wantErr   bool
		wantCount int
	}{
		{name: "commit_rejects_gated_create", script: "BEGIN; UPSERT goal { title: 'x' }; COMMIT;", wantErr: true},
		{name: "dry_run_rejects_gated_create", script: "BEGIN; UPSERT goal { title: 'x' }; COMMIT;", dryRun: true, wantErr: true},
		{name: "commit_accepts_valid_create", script: "BEGIN; UPSERT goal { title: 'Valid goal title' }; COMMIT;", wantCount: 2},
		{name: "update_is_not_gated", script: "BEGIN; UPSERT goal { id: '" + seededID + "', title: 'x' }; COMMIT;", wantCount: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := mutation.NewTransactionEngine()
			engine.Seed(seededID, map[string]any{"id": seededID, "kind": "goal", "title": "Seeded goal"})
			executor := mutation.NewZQLExecutor(engine).WithCreateGate(gate)
			program, err := mutation.ParseZQL(tc.script)
			require.NoError(t, err)
			if tc.dryRun {
				program.ApplyDryRunIsolation()
			}
			receipt, err := executor.Execute(context.Background(), program)
			if tc.wantErr {
				require.ErrorIs(t, err, mutation.ErrValidationFailed)
				require.ErrorContains(t, err, errShortTitle.Error())
				require.False(t, receipt.Committed)
				require.Equal(t, 1, engine.Count(context.Background()), "rejected create must not be applied")
				return
			}
			require.NoError(t, err)
			require.True(t, receipt.Committed)
			require.Equal(t, tc.wantCount, engine.Count(context.Background()))
		})
	}
}
