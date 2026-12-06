package steer

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestSteer_ApplyStatusAndReset_TextJSONYAML(t *testing.T) {
	tmpRoot := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpRoot)
	t.Setenv("ZQK_TEST_ROOT", tmpRoot)

	// 1. Apply steering in text mode
	cmdApply := NewSteerCmd()
	var applyOut bytes.Buffer
	cmdApply.SetOut(&applyOut)
	cmdApply.SetErr(&applyOut)
	cmdApply.SetArgs([]string{"prioritize security"})
	if err := cmdApply.Execute(); err != nil {
		t.Fatalf("steer apply text failed: %v", err)
	}
	if !strings.Contains(applyOut.String(), "Steering Applied") {
		t.Fatalf("expected Steering Applied banner, got:\n%s", applyOut.String())
	}

	// 2. Show active steering state in text mode
	cmdStateText := NewSteerCmd()
	var stateTextOut bytes.Buffer
	cmdStateText.SetOut(&stateTextOut)
	cmdStateText.SetErr(&stateTextOut)
	cmdStateText.SetArgs([]string{})
	if err := cmdStateText.Execute(); err != nil {
		t.Fatalf("steer active state text failed: %v", err)
	}
	if !strings.Contains(stateTextOut.String(), "Active Steering State") {
		t.Fatalf("expected Active Steering State, got:\n%s", stateTextOut.String())
	}

	// 3. Show active steering state in YAML mode
	cmdStateYAML := NewSteerCmd()
	var stateYAMLOut bytes.Buffer
	cmdStateYAML.SetOut(&stateYAMLOut)
	cmdStateYAML.SetErr(&stateYAMLOut)
	cmdStateYAML.SetArgs([]string{"--format", "yaml"})
	if err := cmdStateYAML.Execute(); err != nil {
		t.Fatalf("steer active state yaml failed: %v", err)
	}
	var stateParsed map[string]any
	if err := yaml.Unmarshal(stateYAMLOut.Bytes(), &stateParsed); err != nil {
		t.Fatalf("steer active state yaml invalid: %v\nraw:\n%s", err, stateYAMLOut.String())
	}

	// 4. Reset steering in JSON mode
	cmdResetJSON := NewSteerCmd()
	var resetJSONOut bytes.Buffer
	cmdResetJSON.SetOut(&resetJSONOut)
	cmdResetJSON.SetErr(&resetJSONOut)
	cmdResetJSON.SetArgs([]string{"reset", "--format", "json"})
	if err := cmdResetJSON.Execute(); err != nil {
		t.Fatalf("steer reset json failed: %v", err)
	}
	var resetJSON map[string]any
	if err := json.Unmarshal(resetJSONOut.Bytes(), &resetJSON); err != nil {
		t.Fatalf("steer reset json invalid: %v\nraw:\n%s", err, resetJSONOut.String())
	}

	// 5. Reset steering in YAML mode
	cmdResetYAML := NewSteerCmd()
	var resetYAMLOut bytes.Buffer
	cmdResetYAML.SetOut(&resetYAMLOut)
	cmdResetYAML.SetErr(&resetYAMLOut)
	cmdResetYAML.SetArgs([]string{"reset", "--format", "yaml"})
	if err := cmdResetYAML.Execute(); err != nil {
		t.Fatalf("steer reset yaml failed: %v", err)
	}
	var resetYAML map[string]any
	if err := yaml.Unmarshal(resetYAMLOut.Bytes(), &resetYAML); err != nil {
		t.Fatalf("steer reset yaml invalid: %v\nraw:\n%s", err, resetYAMLOut.String())
	}

	// 6. Reset steering in text mode
	cmdResetText := NewSteerCmd()
	var resetTextOut bytes.Buffer
	cmdResetText.SetOut(&resetTextOut)
	cmdResetText.SetErr(&resetTextOut)
	cmdResetText.SetArgs([]string{"reset"})
	if err := cmdResetText.Execute(); err != nil {
		t.Fatalf("steer reset text failed: %v", err)
	}
	if !strings.Contains(resetTextOut.String(), "Successfully reset") {
		t.Fatalf("expected Successfully reset message, got:\n%s", resetTextOut.String())
	}
}
