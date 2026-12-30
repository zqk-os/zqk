package system

import (
	"encoding/json"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"path/filepath"
	"strings"
	"testing"
)

// Plan 361 coverage group 01 (BLI-1798472377543950000-00a73168):
// behaviour tests for the pure seat-account helpers in
// cmd/zqk/system/agent_onboard_accounts.go.

const (
	testSeatsStateFile = "agent_seats.json"
	testSeatAlpha      = "alpha"
	testSeatBeta       = "beta"
	testSeatSlug       = "community-engineer"
	testPaddedSlugIn   = "  Padded  Name  "
	testPaddedSlugOut  = "padded-name"

	errStatePathBase       = "agentSeatsStatePath() = %q, want base %q"
	errStatePathRoot       = "agentSeatsStatePath() = %q, want it under proj"
	errParseSeatsLen       = "parseOnboardSeatsFlag(%q) = %v, want %v"
	errParseSeatsElem      = "parseOnboardSeatsFlag(%q)[%d] = %q, want %q"
	errSanitizeSlug        = "sanitizeSeatSlug(%q) = %q, want %q"
	errSeatIDSlug          = "seatAccountIDForSlug(%q) = %q, want it to contain the slug"
	errSeatUsernameSlug    = "seatUsernameForSlug(%q) = %q, want it to contain the slug"
	errSeatEmailSlug       = "seatAccountEmailForSlug(%q) = %q, want slug and @ in the address"
	errSeatIdentityStable  = "seat identity helpers are not deterministic"
	errWriteStarMismatch   = "rolePermissionsHaveWriteStar(%v) = %v, want %v"
	errMarshalFirstReport  = "marshal first report: %v"
	errMarshalSecondReport = "marshal second report: %v"
	errReportNondeterminic = "perSeatAccountsReportForSeats not deterministic:\nfirst:  %s\nsecond: %s"
	errWriteSeatsState     = "writeAgentSeatsState: %v"
	errLoadSeatsState      = "loadAgentSeatsState: %v"
	errRoundTripBindings   = "round-tripped bindings = %+v, want %+v"
	errLoadMissingFile     = "loadAgentSeatsState on missing file: %v"
	errLoadMissingEmpty    = "loadAgentSeatsState on missing file = %+v, want zero bindings"
	errSeedCorruptFile     = "seed corrupt file: %v"
	errLoadCorruptNoError  = "loadAgentSeatsState on corrupt file: want error, got nil"
)

// requiref fails the test with a formatted message, keeping test bodies
// free of duplicated literals.
func requiref(t *testing.T, cond bool, format string, args ...any) {
	t.Helper()
	if !cond {
		t.Errorf(format, args...)
	}
}

func TestAgentSeatsStatePathJoinsProjectRoot(t *testing.T) {
	got := agentSeatsStatePath("/tmp/proj")
	requiref(t, filepath.Base(got) == testSeatsStateFile, errStatePathBase, got, testSeatsStateFile)
	requiref(t, strings.Contains(got, "proj"), errStatePathRoot, got)
}

func TestParseOnboardSeatsFlag(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{in: "", want: nil},
		{in: testSeatAlpha, want: []string{testSeatAlpha}},
		{in: testSeatAlpha + ", " + testSeatBeta + ",gamma ", want: []string{testSeatAlpha, testSeatBeta, "gamma"}},
		{in: testSeatAlpha + ",,  ," + testSeatBeta, want: []string{testSeatAlpha, testSeatBeta}},
	}
	for _, tc := range cases {
		got := parseOnboardSeatsFlag(tc.in)
		requiref(t, len(got) == len(tc.want), errParseSeatsLen, tc.in, got, tc.want)
		for i := range got {
			if i < len(tc.want) {
				requiref(t, got[i] == tc.want[i], errParseSeatsElem, tc.in, i, got[i], tc.want[i])
			}
		}
	}
}

func TestSanitizeSeatSlug(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Alpha", testSeatAlpha},
		{"Beta Seat", testSeatBeta + "-seat"},
		{testPaddedSlugIn, testPaddedSlugOut},
		{"weird!@#chars", "weird-chars"},
		{"---", ""},
	}
	for _, tc := range cases {
		requiref(t, sanitizeSeatSlug(tc.in) == tc.want, errSanitizeSlug, tc.in, sanitizeSeatSlug(tc.in), tc.want)
	}
}

func TestSeatIDUsernameEmailForSlug(t *testing.T) {
	id := seatAccountIDForSlug(testSeatSlug)
	requiref(t, strings.Contains(strings.ToLower(id), testSeatSlug), errSeatIDSlug, testSeatSlug, id)
	user := seatUsernameForSlug(testSeatSlug)
	requiref(t, user != "" && strings.Contains(strings.ToLower(user), testSeatSlug), errSeatUsernameSlug, testSeatSlug, user)
	email := seatAccountEmailForSlug(testSeatSlug)
	requiref(t, strings.Contains(email, testSeatSlug) && strings.Contains(email, "@"), errSeatEmailSlug, testSeatSlug, email)
	// Deterministic: repeated calls produce identical identities.
	requiref(t, seatAccountIDForSlug(testSeatSlug) == id &&
		seatUsernameForSlug(testSeatSlug) == user &&
		seatAccountEmailForSlug(testSeatSlug) == email, errSeatIdentityStable)
}

func TestRolePermissionsHaveWriteStar(t *testing.T) {
	cases := []struct {
		in   []string
		want bool
	}{
		{in: nil, want: false},
		{in: []string{}, want: false},
		{in: []string{"object:read", "object:list"}, want: false},
		{in: []string{"object:read", "*"}, want: true},
	}
	for _, tc := range cases {
		got := rolePermissionsHaveWriteStar(tc.in)
		requiref(t, got == tc.want, errWriteStarMismatch, tc.in, got, tc.want)
	}
}

func TestPerSeatAccountsReportForSeatsIsDeterministic(t *testing.T) {
	seats := []string{testSeatAlpha, testSeatBeta}
	a, err := json.Marshal(perSeatAccountsReportForSeats(seats))
	requiref(t, err == nil, errMarshalFirstReport, err)
	b, err := json.Marshal(perSeatAccountsReportForSeats(seats))
	requiref(t, err == nil, errMarshalSecondReport, err)
	requiref(t, string(a) == string(b), errReportNondeterminic, a, b)
}

func TestLoadAgentSeatsStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, testSeatsStateFile)
	bindings := []AgentSeatBinding{
		{Seat: testSeatAlpha, Username: "agent-" + testSeatAlpha},
		{Seat: testSeatBeta, Username: "agent-" + testSeatBeta},
	}
	err := writeAgentSeatsState(path, "ACC-SEAT-1", bindings)
	requiref(t, err == nil, errWriteSeatsState, err)

	loaded, err := loadAgentSeatsState(path)
	requiref(t, err == nil, errLoadSeatsState, err)
	requiref(t, len(loaded.Bindings) == 2 &&
		loaded.Bindings[0].Seat == testSeatAlpha &&
		loaded.Bindings[1].Username == "agent-"+testSeatBeta, errRoundTripBindings, loaded.Bindings, bindings)

	// Missing file yields the zero state, not an error.
	empty, err := loadAgentSeatsState(filepath.Join(dir, "missing.json"))
	requiref(t, err == nil, errLoadMissingFile, err)
	requiref(t, len(empty.Bindings) == 0, errLoadMissingEmpty, empty)

	// Corrupt file surfaces an error rather than silently succeeding.
	badPath := filepath.Join(dir, "corrupt.json")
	writeErr := fileutil.WriteFile(badPath, []byte("{not json"), 0o600)
	requiref(t, writeErr == nil, errSeedCorruptFile, writeErr)
	_, err = loadAgentSeatsState(badPath)
	requiref(t, err != nil, errLoadCorruptNoError)
}
