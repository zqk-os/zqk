package errorsuggest

import (
	"errors"
	"strings"
	"testing"
)

func TestSuggest_notFound(t *testing.T) {
	err := errors.New("object BLI-999 not found")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Message != err.Error() {
		t.Errorf("Message: got %q", s.Message)
	}
	if s.Hint == emptyValue {
		t.Error("expected non-empty hint for not found")
	}
	if !strings.Contains(s.Hint, "list") {
		t.Errorf("hint should mention list: %q", s.Hint)
	}
}

func TestSuggest_notFoundBeginner(t *testing.T) {
	err := errors.New("no such file")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceBeginner}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("expected hint")
	}
	if !strings.Contains(s.Hint, "list") {
		t.Errorf("hint should mention list: %q", s.Hint)
	}
}

func TestSuggest_validation(t *testing.T) {
	err := errors.New("validation failed: invalid field X")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("expected hint for validation")
	}
	if !strings.Contains(s.Hint, "dry-run") {
		t.Errorf("hint should mention dry-run: %q", s.Hint)
	}
}

func TestSuggest_validationPromote(t *testing.T) {
	err := errors.New("validation failed: goal_refs required")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard, CommandPath: "zqk object promote"}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Fatal("expected hint for promote validation")
	}
	if strings.Contains(s.Hint, "--dry-run") || strings.Contains(s.Hint, "--relaxed") {
		t.Errorf("promote hint must not mention non-existent flags: %q", s.Hint)
	}
	if !strings.Contains(s.Hint, "update") {
		t.Errorf("promote hint should mention update: %q", s.Hint)
	}
}

func TestSuggest_validationPromoteCrossPlane(t *testing.T) {
	cases := []struct {
		name  string
		err   string
		level ExperienceLevel
	}{
		{
			name:  "raw_rule_standard",
			err:   "mission_refs [no_draft_plane_refs_from_cas]: CAS object VIS-1 (vision) cannot reference draft-plane object MIS-1 (cross-plane reference prohibited)",
			level: ExperienceStandard,
		},
		{
			name:  "validation_prefix_expert",
			err:   "validation failed: CAS object VIS-1 (vision) cannot reference draft-plane object MIS-1 (cross-plane reference prohibited)",
			level: ExperienceExpert,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Suggest(errors.New(tc.err), Options{Verbose: false, ExperienceLevel: tc.level, CommandPath: "zqk object promote"})
			if !strings.Contains(s.Hint, "--cascade") || !strings.Contains(s.Hint, "ref remove") {
				t.Fatalf("expected cross-plane promote hint to mention --cascade and ref remove, got %q", s.Hint)
			}
			if strings.Contains(s.Hint, "object update") {
				t.Fatalf("cross-plane promote hint must not tell users to run object update, got %q", s.Hint)
			}
		})
	}
}

func TestSuggest_permission(t *testing.T) {
	err := errors.New("permission denied")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("expected hint for permission")
	}
}

func TestSuggest_unknownFlagFieldSuggestsFields(t *testing.T) {
	err := errors.New("unknown flag: --field")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard, CommandPath: "zqk object list"}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Fatal("expected hint for unknown flag")
	}
	if !strings.Contains(s.Hint, "--fields") {
		t.Errorf("hint should suggest --fields: %q", s.Hint)
	}
	if !strings.Contains(strings.ToLower(s.Hint), "did you mean") {
		t.Errorf("hint should say did you mean: %q", s.Hint)
	}
}

func TestSuggest_unknownCommand(t *testing.T) {
	err := errors.New("unknown command: obect")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("expected hint for unknown command")
	}
	if !strings.Contains(s.Hint, "help") {
		t.Errorf("hint should mention help: %q", s.Hint)
	}
}

func TestSuggest_required(t *testing.T) {
	err := errors.New("required flag --id not set")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("expected hint for required")
	}
}

func TestSuggest_expertTruncates(t *testing.T) {
	err := errors.New("object not found")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceExpert}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("expected hint")
	}
	if len(s.Hint) > 83 {
		t.Errorf("expert hint should be truncated: len=%d", len(s.Hint))
	}
}

func TestSuggest_verboseAddsHint(t *testing.T) {
	err := errors.New("not found")
	opts := Options{Verbose: true, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("verbose should still produce hint")
	}
}

func TestSuggest_genericNoHint(t *testing.T) {
	err := errors.New("something went wrong")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Hint != emptyValue {
		t.Errorf("generic error should have no hint by default, got %q", s.Hint)
	}
}

func TestSuggest_genericVerboseHint(t *testing.T) {
	err := errors.New("something went wrong")
	opts := Options{Verbose: true, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if s.Hint == emptyValue {
		t.Error("verbose generic error should get hint")
	}
	if !strings.Contains(s.Hint, "verbose") {
		t.Errorf("hint should mention verbose: %q", s.Hint)
	}
}

func TestExperienceFromProfile(t *testing.T) {
	tests := []struct {
		profile string
		want    ExperienceLevel
	}{
		{"human", ExperienceStandard},
		{"", ExperienceStandard},
		{"ai-agent", ExperienceExpert},
		{"mcp", ExperienceExpert},
		{"system", ExperienceExpert},
		{"debug", ExperienceExpert},
		{"quiet", ExperienceExpert},
		{"Human", ExperienceStandard},
	}
	for _, tt := range tests {
		got := ExperienceFromProfile(tt.profile)
		if got != tt.want {
			t.Errorf("ExperienceFromProfile(%q) = %q, want %q", tt.profile, got, tt.want)
		}
	}
}

func TestFormat(t *testing.T) {
	err := errors.New("object not found")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	out := Format(err, opts)
	if out == emptyValue {
		t.Error("Format should not return empty")
	}
	if !strings.Contains(out, "not found") {
		t.Errorf("output should contain error message: %q", out)
	}
	if !strings.Contains(out, "list") {
		t.Errorf("output should contain hint: %q", out)
	}
}

func TestSuggest_nil(t *testing.T) {
	s := Suggest(nil, Options{})
	if s.Message != emptyValue || s.Hint != emptyValue {
		t.Errorf("Suggest(nil) should return zero value: %+v", s)
	}
}

func TestSuggest_ProjectRootNotFound(t *testing.T) {
	err := errors.New("project root not found: no .zqk workspace found")
	opts := Options{Verbose: false, ExperienceLevel: ExperienceStandard}
	s := Suggest(err, opts)
	if !strings.Contains(s.Hint, "init") {
		t.Errorf("expected hint to mention init: %q", s.Hint)
	}
}

func TestSetDefault(t *testing.T) {
	orig := Default()
	defer SetDefault(orig)

	mock := &defaultService{}
	SetDefault(mock)
	if Default() != mock {
		t.Errorf("expected custom default service")
	}

	SetDefault(nil)
	if Default() == nil {
		t.Errorf("expected non-nil default service after reset")
	}
}

func TestFormat_NilAndHints(t *testing.T) {
	if Format(nil, Options{}) != "" {
		t.Errorf("expected empty string for nil error")
	}

	errWithHint := errors.New("object BLI-999 not found")
	formatted := Format(errWithHint, Options{ExperienceLevel: ExperienceStandard})
	if !strings.Contains(formatted, "not found") || !strings.Contains(formatted, "list") {
		t.Errorf("unexpected formatted output: %s", formatted)
	}

	errNoHint := errors.New("some completely unknown random failure")
	formattedNoHint := Format(errNoHint, Options{ExperienceLevel: ExperienceExpert})
	if formattedNoHint != errNoHint.Error() {
		t.Errorf("expected exact error message when no hint: %q", formattedNoHint)
	}
}

func TestExperienceFromProfile_EdgeCases(t *testing.T) {
	if lvl := ExperienceFromProfile("quiet"); lvl != ExperienceExpert {
		t.Errorf("expected ExperienceExpert for quiet, got %v", lvl)
	}
	if lvl := ExperienceFromProfile("debug"); lvl != ExperienceExpert {
		t.Errorf("expected ExperienceExpert for debug, got %v", lvl)
	}
	if lvl := ExperienceFromProfile("some-random-profile"); lvl != ExperienceStandard {
		t.Errorf("expected ExperienceStandard for unknown, got %v", lvl)
	}
}

func TestSuggest_ExpertModeHints(t *testing.T) {
	opts := Options{ExperienceLevel: ExperienceExpert}

	// project root not found in expert mode
	sRoot := Suggest(errors.New("project root not found"), opts)
	if sRoot.Hint == "" {
		t.Errorf("expected concise hint for project root in expert mode")
	}

	// permission denied in expert mode
	sPerm := Suggest(errors.New("permission denied for resource"), opts)
	if sPerm.Hint == "" {
		t.Errorf("expected concise hint for permission in expert mode")
	}

	// required field in expert mode
	sReq := Suggest(errors.New("field 'title' is required"), opts)
	if sReq.Hint == "" {
		t.Errorf("expected concise hint for required field in expert mode")
	}
}

func TestSuggest_ValidationDoesNotRecommendRelaxedWhenUnresolvable(t *testing.T) {
	cases := []struct {
		name string
		err  string
		opts Options
	}{
		{
			name: "missing required field",
			err:  "validation failed: Field owner_ref is required",
			opts: Options{ExperienceLevel: ExperienceStandard, CommandPath: "zqk object update"},
		},
		{
			name: "invalid owner_ref prefix",
			err:  "validation failed: owner_ref \"PER-COMMUNITY-TPM\" is not a valid account ID (must start with ACC-)",
			opts: Options{ExperienceLevel: ExperienceBeginner, CommandPath: "zqk object create"},
		},
		{
			name: "object ref add command",
			err:  "validation failed: Field entry_point is required",
			opts: Options{ExperienceLevel: ExperienceStandard, CommandPath: "zqk object ref add"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Suggest(errors.New(tc.err), tc.opts)
			if strings.Contains(s.Hint, "--relaxed") {
				t.Errorf("hint must not recommend --relaxed for %s, got: %q", tc.name, s.Hint)
			}
		})
	}
}
