package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

type releaseListStorage struct {
	storagepkg.NoopObjectStorage
	listed    []map[string]any
	listErr   error
	nilResult bool
	updates   map[string]map[string]any
	updateErr error
}

func (s *releaseListStorage) List(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.nilResult {
		return nil, nil
	}
	return &storagepkg.QueryResult{Objects: s.listed}, nil
}

func (s *releaseListStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	if s.updates == nil {
		s.updates = make(map[string]map[string]any)
	}
	s.updates[id] = updates
	return nil
}

func TestReleaseCoverageParseCadence(t *testing.T) {
	cases := []struct {
		in      string
		want    time.Duration
		wantErr string
	}{
		{"P1D", 24 * time.Hour, ""},
		{"P2W", 14 * 24 * time.Hour, ""},
		{"PT2H30M15S", 2*time.Hour + 30*time.Minute + 15*time.Second, ""},
		{"P1DT1H", 25 * time.Hour, ""},
		{"90m", 90 * time.Minute, ""},
		{"0 * * * *", 24 * time.Hour, ""},
		{"P", 0, "could not parse ISO duration"},
		{"not-a-cadence", 0, "invalid cadence format"},
	}
	for _, tc := range cases {
		got, err := parseCadence(tc.in)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("parseCadence(%q) error = %v, want %q", tc.in, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseCadence(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseCadence(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	if _, err := parseISODuration("1D"); err == nil || !strings.Contains(err.Error(), "must start with P") {
		t.Errorf("parseISODuration without P error = %v", err)
	}
}

func TestReleaseCoverageContextRefreshSchedules(t *testing.T) {
	ctx := context.Background()
	job := &ScheduledJob{ID: "SCH-context-refresh"}
	root := t.TempDir()

	if err := RunContextRefreshViaPipeline(ctx, nil, job); err == nil || !strings.Contains(err.Error(), "handler and job required") {
		t.Fatalf("nil handler error = %v", err)
	}

	failing := &releaseListStorage{listErr: errors.New("list failed")}
	h := NewContextRefreshHandler(failing, root).(*ContextRefreshHandler)
	if err := h.Execute(ctx, job); err == nil || !strings.Contains(err.Error(), "failed to list context_refresh_schedule") {
		t.Fatalf("list failure error = %v", err)
	}

	nilResult := NewContextRefreshHandler(&releaseListStorage{nilResult: true}, root)
	if err := nilResult.Execute(ctx, job); err != nil {
		t.Fatalf("nil list result: %v", err)
	}
	empty := NewContextRefreshHandler(&releaseListStorage{}, root)
	if err := empty.Execute(ctx, job); err != nil {
		t.Fatalf("empty list: %v", err)
	}

	recent := time.Now().UTC().Format(time.RFC3339)
	store := &releaseListStorage{listed: []map[string]any{
		{objects.FieldKeyKind: objects.KindContextRefreshSchedule},
		{objects.FieldKeyID: "CRS-draft", "status": "draft", "cadence": "1h"},
		{objects.FieldKeyID: "CRS-no-cadence", "status": objects.ObjectStatusApproved},
		{objects.FieldKeyID: "CRS-bad-cadence", "status": objects.ObjectStatusApproved, "cadence": "not-a-cadence"},
		{objects.FieldKeyID: "CRS-recent", "status": objects.ObjectStatusInProgress, "cadence": "24h", "last_refresh": recent},
		{objects.FieldKeyID: "CRS-due", "status": objects.ObjectStatusApproved, "cadence": "P1D", "target": ".ide/current_context.md", "last_refresh": "invalid"},
		{objects.FieldKeyID: "CRS-second", "status": objects.ObjectStatusInProgress, "cadence": "0 * * * *"},
	}}
	handler := NewContextRefreshHandler(store, root)
	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("context refresh: %v", err)
	}
	for _, id := range []string{"CRS-due", "CRS-second"} {
		update, ok := store.updates[id]
		if !ok {
			t.Errorf("%s was not updated", id)
			continue
		}
		if _, err := time.Parse(time.RFC3339, update[objects.FieldKeyLastRefresh].(string)); err != nil {
			t.Errorf("%s last_refresh = %v", id, update[objects.FieldKeyLastRefresh])
		}
		if _, err := time.Parse(time.RFC3339, update[objects.FieldKeyNextRefresh].(string)); err != nil {
			t.Errorf("%s next_refresh = %v", id, update[objects.FieldKeyNextRefresh])
		}
	}
	for _, id := range []string{"CRS-draft", "CRS-no-cadence", "CRS-bad-cadence", "CRS-recent"} {
		if _, ok := store.updates[id]; ok {
			t.Errorf("%s should not have been refreshed", id)
		}
	}

	updateFailure := &releaseListStorage{
		listed:    []map[string]any{{objects.FieldKeyID: "CRS-due", "status": objects.ObjectStatusApproved, "cadence": "1h"}},
		updateErr: errors.New("update failed"),
	}
	if err := NewContextRefreshHandler(updateFailure, root).Execute(ctx, job); err != nil {
		t.Fatalf("update failure is logged and skipped, got %v", err)
	}
	if len(updateFailure.updates) != 0 {
		t.Fatalf("failed update recorded changes: %v", updateFailure.updates)
	}

	noRootStore := &releaseListStorage{listed: []map[string]any{{objects.FieldKeyID: "CRS-due", "status": objects.ObjectStatusApproved, "cadence": "1h"}}}
	noRoot := &ContextRefreshHandler{storage: noRootStore}
	if err := noRoot.executeContextRefreshCore(ctx, job); err != nil {
		t.Fatalf("missing root refresh: %v", err)
	}
	if _, ok := noRootStore.updates["CRS-due"]; ok {
		t.Fatal("schedule without project root should not update last_refresh")
	}
	if err := noRoot.executeRefresh(ctx, "CRS-due", ""); err == nil || !strings.Contains(err.Error(), "project root not available") {
		t.Fatalf("executeRefresh missing root error = %v", err)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	if err := (&ContextRefreshHandler{storage: &releaseListStorage{updateErr: errors.New("denied")}}).updateSchedule(ctx, secCtx, "CRS-due", map[string]any{}); err == nil || !strings.Contains(err.Error(), "failed to update schedule") {
		t.Fatalf("updateSchedule error = %v", err)
	}
}
