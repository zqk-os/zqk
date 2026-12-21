package system

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/tde"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func inboxCommand(root string, format cli.OutputFormat, input string) (*cobra.Command, *bytes.Buffer) {
	cmd := NewInterruptInboxCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(input))
	cliCtx := cli.ContextForProjectRoot(root)
	cliCtx.Format = format
	cli.SetContext(cmd, cliCtx)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	return cmd, &out
}

func stageInboxEnvelope(t *testing.T, root string, env tde.Envelope) {
	t.Helper()
	wal, err := tde.NewStagingWAL(root)
	if err != nil {
		t.Fatalf("open staging WAL: %v", err)
	}
	defer wal.Close()
	if err := wal.Stage(env); err != nil {
		t.Fatalf("stage %s: %v", env.ID, err)
	}
}

func TestInterruptInboxReleaseCoverage_ListsReviewsAndRejectsEnvelopes(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.interrupt.inbox",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	cmd, out := inboxCommand(project.Root, cli.FormatTable, "")
	if err := runInterruptInbox(cmd, nil); err != nil {
		t.Fatalf("empty inbox: %v", err)
	}
	if !strings.Contains(out.String(), "Inbox is empty. No staged TDE envelopes.") {
		t.Errorf("empty inbox output = %q", out.String())
	}

	now := time.Now().UTC()
	stageInboxEnvelope(t, project.Root, tde.Envelope{
		ID: "ENV-INBOX-001", Kind: "backlog_item", TargetID: "BLI-INBOX-001", Operation: "update",
		PayloadB64: base64.StdEncoding.EncodeToString([]byte("title: reviewed")),
		ExecuteAt:  now.Add(time.Hour), CreatedAt: now,
	})
	stageInboxEnvelope(t, project.Root, tde.Envelope{
		ID: "ENV-INBOX-002", Kind: "backlog_item", TargetID: "BLI-INBOX-002", Operation: "update",
		PayloadB64: "%%%not-base64",
		ExecuteAt:  now.Add(2 * time.Hour), CreatedAt: now,
		DependsOn: []string{"ENV-INBOX-001"},
	})

	cmd, out = inboxCommand(project.Root, cli.FormatJSON, "")
	if err := runInterruptInbox(cmd, nil); err != nil {
		t.Fatalf("json inbox: %v", err)
	}
	if !strings.Contains(out.String(), "ENV-INBOX-001") || !strings.Contains(out.String(), "ENV-INBOX-002") {
		t.Errorf("json inbox output:\n%s", out.String())
	}

	// Invalid selection, dependent envelope, review and go back, approve unsupported operation, reject, exit.
	input := "abc\n2\n1\nb\n1\na\n1\nr\n0\n"
	cmd, out = inboxCommand(project.Root, cli.FormatTable, input)
	if err := runInterruptInbox(cmd, nil); err != nil {
		t.Fatalf("interactive inbox: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"Universal Interrupt Inbox",
		"Pending Envelopes:",
		"ENV-INBOX-001",
		"Invalid selection.",
		"Cannot review envelope yet. Pending dependencies: [ENV-INBOX-001]",
		"--- Envelope Review ---",
		"Payload (decoded):\ntitle: reviewed",
		"Returning to inbox.",
		"Approving and executing envelope...",
		"Rejecting envelope...",
		"Envelope ENV-INBOX-001 revoked.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("inbox output missing %q:\n%s", want, text)
		}
	}
	active, err := tde.LoadActive(project.Root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := active["ENV-INBOX-001"]; ok {
		t.Error("rejected envelope should no longer be active")
	}

	cmd, out = inboxCommand(project.Root, cli.FormatTable, "q\n")
	if err := runInterruptInbox(cmd, nil); err != nil {
		t.Fatalf("quit inbox: %v", err)
	}
	if !strings.Contains(out.String(), "ENV-INBOX-002") {
		t.Errorf("remaining envelope not listed:\n%s", out.String())
	}

	cmd, _ = inboxCommand(project.Root, cli.FormatTable, "")
	if err := runInterruptInbox(cmd, nil); err != nil {
		t.Fatalf("EOF inbox: %v", err)
	}

	var review bytes.Buffer
	env := tde.Envelope{ID: "ENV-INBOX-003", Kind: "goal", TargetID: "GOAL-1", Operation: "create", PayloadB64: "%%%"}
	if err := reviewEnvelope(project.Root, bufio.NewReader(strings.NewReader("q\n")), &review, env); err != context.Canceled {
		t.Errorf("quit review = %v", err)
	}
	if !strings.Contains(review.String(), "Execute At: Immediate") || !strings.Contains(review.String(), "Payload (base64): %%%") {
		t.Errorf("review output:\n%s", review.String())
	}
	if err := reviewEnvelope(project.Root, bufio.NewReader(strings.NewReader("")), &review, env); err != context.Canceled {
		t.Errorf("EOF review = %v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cmd, out = inboxCommand(project.Root, cli.FormatTable, "1\n")
	cmd.SetContext(cancelled)
	if err := runInterruptInbox(cmd, nil); err == nil {
		t.Error("cancelled inbox should return the context error")
	}
	if !strings.Contains(out.String(), "Exiting (interrupted).") {
		t.Errorf("cancelled output:\n%s", out.String())
	}
}
