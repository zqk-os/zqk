package object

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const gh3567DemoteReason = "Reopening for GH-3567 glyph pin"

// requireGH3567OutputLine fails unless out contains want as one complete line,
// byte for byte including its trailing newline.
func requireGH3567OutputLine(t *testing.T, out, want string) {
	t.Helper()
	for _, line := range strings.SplitAfter(out, "\n") {
		if line == want {
			return
		}
	}
	t.Fatalf("output has no line %q (% x); got:\n%s", want, []byte(want), out)
}

// The demote progress lines are part of the CLI output contract; each branch
// that prints a status glyph is pinned to its exact legacy bytes.
func TestObjectDemote_GH3567StatusLinesAreByteIdentical(t *testing.T) {
	cases := []struct {
		name string
		seed func(*testing.T, storage.ObjectStorageProvider)
		args []string
		want string
	}{
		{
			name: "already at target",
			seed: pr3582SeedImplementedPersona,
			args: []string{"demote", pr3582PersonaID, "--to", objects.ObjectStatusImplemented},
			want: "\u2713 " + pr3582PersonaID + " is already at 'implemented'\n",
		},
		{
			name: "explicit target walks every hop",
			seed: pr3582SeedImplementedPersona,
			args: []string{"demote", pr3582PersonaID, "--to", objects.ObjectStatusProposed},
			want: "\u2713 Demoted " + pr3582PersonaID + " from 'implemented' to 'proposed'\n",
		},
		{
			name: "default one-step probe",
			seed: pr3582SeedImplementedPersona,
			args: []string{"demote", pr3582PersonaID},
			want: "\u2713 Demoted " + pr3582PersonaID + " from 'implemented' to 'approved'\n",
		},
		{
			name: "audited terminal recovery",
			seed: func(t *testing.T, provider storage.ObjectStorageProvider) {
				seedCompleteRequirementForDemoteTest(t, provider, pr3582TerminalID)
			},
			args: []string{"demote", pr3582TerminalID, "--to", objects.ObjectStatusActive, "--reason", gh3567DemoteReason},
			want: "\u2713 Demoted " + pr3582TerminalID + " from terminal 'complete' to 'active' (reason: " + gh3567DemoteReason + ")\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tempDir, provider := setupRequirementsTestStorage(t)
			tc.seed(t, provider)
			out, err := executeObjectCommand(t, tempDir, provider, tc.args...)
			require.NoError(t, err, out)
			requireGH3567OutputLine(t, out, tc.want)
		})
	}
}
