package keystore

import (
	"bytes"
	"strings"
	"testing"
)

func TestDetermineAccountID_NilGuards(t *testing.T) {
	if _, err := determineAccountID(nil, nil); err == nil {
		t.Fatal("expected error for nil flags and security context")
	}
	if _, err := determineAccountID(&CreateFlags{AccountID: "ACC-1"}, nil); err == nil {
		t.Fatal("expected error for nil security context")
	}
}

func TestIssueCmd_RejectsTraversalAccountIDBlankTitleAndBadExpiresAt(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"traversal_dotdot", []string{"--account-id", "ACC-../../evil", "--title", "seat"}, "path separators, traversal"},
		{"traversal_slash", []string{"--account-id", "ACC-foo/bar", "--title", "seat"}, "path separators, traversal"},
		{"traversal_backslash", []string{"--account-id", `ACC-foo\bar`, "--title", "seat"}, "path separators, traversal"},
		{"blank_title", []string{"--account-id", "ACC-123", "--title", "   "}, "title cannot be blank"},
		{"bad_expires_at", []string{"--account-id", "ACC-123", "--title", "seat", "--expires-at", "not-a-timestamp"}, "invalid --expires-at"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewIssueCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %q", tc.want, err.Error())
			}
		})
	}
}
