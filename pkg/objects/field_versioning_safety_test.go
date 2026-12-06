package objects

import "testing"

func TestSetFieldVersionInfoNilSafe(t *testing.T) {
	def := map[string]any{"type": "string"}
	SetFieldVersionInfo(def, nil)
	SetFieldVersionInfo(nil, &FieldVersionInfo{State: FieldStateActive})
	if _, exists := def[fieldVerKeyVersionInfo]; exists {
		t.Fatalf("expected no version_info written when versionInfo is nil")
	}
}

func TestDetectBreakingChangeWhenOldHasNoValidationBlock(t *testing.T) {
	oldDef := map[string]any{FieldKeyType: "string"}
	newDef := map[string]any{
		FieldKeyType: "string",
		fieldSpecKeyValidation: map[string]any{
			fieldSpecKeyRequired: true,
		},
	}

	breaking, reasons := DetectBreakingChange(oldDef, newDef)
	if !breaking || len(reasons) == 0 {
		t.Fatalf("expected breaking change when adding required:true to field without prior validation block")
	}
}

func TestFieldVersionSemVerIncrementMultiDigit(t *testing.T) {
	majorCases := []struct {
		in   string
		want string
	}{
		{"", InitialFieldVersion},
		{"1.2.3", "2.0.0"},
		{"9.0.0", "10.0.0"},
		{"10.4.2", "11.0.0"},
		{"v2.5.1-beta.1", "3.0.0"},
	}
	for _, tc := range majorCases {
		if got := incrementMajorVersion(tc.in); got != tc.want {
			t.Fatalf("incrementMajorVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	minorCases := []struct {
		in   string
		want string
	}{
		{"", InitialFieldVersion},
		{"1.0.0", "1.1.0"},
		{"1.9.3", "1.10.0"},
		{"1.10.0", "1.11.0"},
		{"v2.9.1+build.5", "2.10.0"},
	}
	for _, tc := range minorCases {
		if got := incrementMinorVersion(tc.in); got != tc.want {
			t.Fatalf("incrementMinorVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	def := map[string]any{
		fieldVerKeyVersionInfo: map[string]any{
			FieldKeyVersion: "9.0.0",
		},
	}
	MarkFieldModified(def, "agent", true, "breaking", "")
	if got := GetFieldVersionInfo(def).Version; got != "10.0.0" {
		t.Fatalf("expected MarkFieldModified major bump from 9.0.0 to 10.0.0, got %q", got)
	}
}
