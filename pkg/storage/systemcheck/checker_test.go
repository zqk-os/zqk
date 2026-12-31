package systemcheck

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeCheckerCASFixture(t *testing.T, dir, hexSuffix, body string) {
	t.Helper()
	name := strings.Repeat("cafe", 15) + hexSuffix + ".yaml"
	err := fileutil.WriteFile(filepath.Join(dir, name), []byte(body), paths.FilePerm644)
	if err != nil {
		t.Fatalf("write fixture %s: %v", name, err)
	}
}

func TestDefaultChecker_RunHandCASAndDupIDs(t *testing.T) {
	cases := []struct {
		name           string
		setup          func(t *testing.T) string
		canceled       bool
		wantErr        bool
		wantViolations int
		wantDuplicates int
		wantOrphans    int
	}{
		{
			name: "clean_directory_no_violations",
			setup: func(t *testing.T) string {
				dir := t.TempDir()
				writeCheckerCASFixture(t, dir, "0001", "id: OBJ-1\nkind: test_kind\n")
				return dir
			},
		},
		{
			name: "detects_duplicates_and_orphans",
			setup: func(t *testing.T) string {
				dir := t.TempDir()
				writeCheckerCASFixture(t, dir, "0002", "id: OBJ-DUP\nkind: test_kind\n")
				writeCheckerCASFixture(t, dir, "0003", "id: OBJ-DUP\nkind: test_kind\n")
				writeCheckerCASFixture(t, dir, "0004", "kind: test_kind\n")
				return dir
			},
			wantViolations: 2,
			wantDuplicates: 1,
			wantOrphans:    1,
		},
		{
			name:     "canceled_context_returns_error",
			setup:    func(t *testing.T) string { return t.TempDir() },
			canceled: true,
			wantErr:  true,
		},
	}

	var checker Checker = DefaultChecker{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.canceled {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			res, err := checker.RunHandCASAndDupIDs(ctx, tc.setup(t), "test_kind")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if !tc.wantErr && (res.Violations != tc.wantViolations || len(res.Duplicates) != tc.wantDuplicates || len(res.OrphanPaths) != tc.wantOrphans) {
				t.Fatalf("got (v=%d, d=%d, o=%d), want (%d, %d, %d)", res.Violations, len(res.Duplicates), len(res.OrphanPaths), tc.wantViolations, tc.wantDuplicates, tc.wantOrphans)
			}
		})
	}
}
