package keystore

import "testing"

func TestValidateIssueAccountID_RejectsTraversal(t *testing.T) {
	t.Parallel()
	valid := []string{"ACC-123", "ACC-1785920548450214003-23d25bd5"}
	for _, id := range valid {
		if err := validateIssueAccountID(id); err != nil {
			t.Errorf("validateIssueAccountID(%q) unexpected error: %v", id, err)
		}
	}

	invalid := []string{"", "USER-123", "ACC-../../etc/passwd", "ACC-a/b", `ACC-a\b`, "ACC-.."}
	for _, id := range invalid {
		if err := validateIssueAccountID(id); err == nil {
			t.Errorf("validateIssueAccountID(%q) expected error, got nil", id)
		}
	}
}

func TestValidateExpiresAt_RFC3339Validation(t *testing.T) {
	t.Parallel()
	if err := validateExpiresAt(""); err != nil {
		t.Fatalf("empty expires-at should be allowed, got: %v", err)
	}
	if err := validateExpiresAt("2030-01-01T00:00:00Z"); err != nil {
		t.Fatalf("valid RFC3339 should be allowed, got: %v", err)
	}
	if err := validateExpiresAt("not-a-timestamp"); err == nil {
		t.Fatalf("expected error for malformed expires-at")
	}
}

func TestKeystoreHelpers_NilGuards(t *testing.T) {
	t.Parallel()
	if _, err := determineAccountID(nil, nil); err == nil {
		t.Fatalf("expected error for nil flags in determineAccountID")
	}
	if _, err := determineAccountID(&CreateFlags{}, nil); err == nil {
		t.Fatalf("expected error for nil secCtx in determineAccountID")
	}
	if _, _, err := checkPermissions(nil, "ACC-1", false); err == nil {
		t.Fatalf("expected error for nil secCtx in checkPermissions")
	}
	if _, err := buildAllUpdates(nil, "api_key"); err == nil {
		t.Fatalf("expected error for nil flags in buildAllUpdates")
	}
}
