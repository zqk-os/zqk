package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func executeWhoami(t *testing.T, format string) (string, error) {
	t.Helper()
	cmd := NewAuthWhoamiCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	args := []string{}
	if format != "" {
		args = append(args, "--format", format)
	}
	cmd.SetArgs(args)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(t.Context(), &out))
	err := cmd.Execute()
	return out.String(), err
}

func TestReleaseCoverageAuthWhoamiOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Chdir(root)

	text, err := executeWhoami(t, "text")
	if err != nil {
		t.Fatalf("whoami text: %v\n%s", err, text)
	}
	if !strings.Contains(text, "account_id:") || !strings.Contains(text, "is_agent_session:") {
		t.Fatalf("whoami text output = %q", text)
	}

	jsonOut, err := executeWhoami(t, "json")
	if err != nil {
		t.Fatalf("whoami json: %v\n%s", err, jsonOut)
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &record); err != nil {
		t.Fatalf("whoami json is invalid: %v\n%s", err, jsonOut)
	}
	if _, ok := record["account_id"]; !ok {
		t.Fatalf("whoami json missing account_id: %s", jsonOut)
	}

	yamlOut, err := executeWhoami(t, "yaml")
	if err != nil {
		t.Fatalf("whoami yaml: %v\n%s", err, yamlOut)
	}
	if !strings.Contains(yamlOut, "account_id:") {
		t.Fatalf("whoami yaml output = %q", yamlOut)
	}

	jsonlOut, err := executeWhoami(t, "jsonl")
	if err != nil {
		t.Fatalf("whoami jsonl: %v\n%s", err, jsonlOut)
	}
	if !strings.Contains(jsonlOut, "account_id") {
		t.Fatalf("whoami jsonl output = %q", jsonlOut)
	}

	persona := NewAuthPersonaCmd()
	if persona.Use != "persona <PER-id>" {
		t.Fatalf("persona Use = %q", persona.Use)
	}
	if err := runAuthPersona(persona, []string{"   "}); err == nil || !strings.Contains(err.Error(), "persona ID is required") {
		t.Fatalf("blank persona error = %v", err)
	}
	if err := runAuthPersona(persona, []string{"PER-MISSING"}); err == nil {
		t.Fatal("persona change without an active session or persona should fail")
	}

	guest := securityContextForWhoamiAccount(root, "")
	if guest == nil {
		t.Fatal("empty account returned nil security context")
	}
	system := securityContextForWhoamiAccount(root, "ACC-SYSTEM")
	if system == nil || system.AccountID != "ACC-SYSTEM" {
		t.Fatalf("system account context = %+v", system)
	}
	unknown := securityContextForWhoamiAccount(root, "ACC-UNKNOWN-RELEASE")
	if unknown == nil || unknown.AccountID != "ACC-UNKNOWN-RELEASE" {
		t.Fatalf("unknown account context = %+v", unknown)
	}

	whoamiCmd := &cobra.Command{Use: "whoami"}
	if NewAuthCmd() == nil || whoamiCmd == nil {
		t.Fatal("auth command construction failed")
	}
}
