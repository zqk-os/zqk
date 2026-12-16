// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package community_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type compositeActionSpec struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Inputs      map[string]struct {
		Description string `yaml:"description"`
		Required    bool   `yaml:"required"`
		Default     string `yaml:"default"`
	} `yaml:"inputs"`
	Outputs map[string]struct {
		Description string `yaml:"description"`
		Value       string `yaml:"value"`
	} `yaml:"outputs"`
	Runs struct {
		Using string `yaml:"using"`
		Steps []struct {
			Name            string            `yaml:"name"`
			ID              string            `yaml:"id"`
			Shell           string            `yaml:"shell"`
			Uses            string            `yaml:"uses"`
			Run             string            `yaml:"run"`
			ContinueOnError bool              `yaml:"continue-on-error"`
			Env             map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"runs"`
}

func TestGitHubActionDoneGate_StaticContractAndFailClosed(t *testing.T) {
	t.Parallel()

	repoRoot := findRepoRoot(t)
	raw := readRepoFile(t, repoRoot, ".github", "actions", "zqk-done-gate", "action.yml")

	var spec compositeActionSpec
	require.NoError(t, yaml.Unmarshal([]byte(raw), &spec), "action.yml must be valid YAML")

	assert.NotEmpty(t, spec.Name, "action must define name")
	assert.NotEmpty(t, spec.Description, "action must define description")
	assert.Equal(t, "composite", spec.Runs.Using, "action must use composite runner")
	require.NotEmpty(t, spec.Runs.Steps, "composite action must define steps")

	requiredInputs := map[string]string{
		"zqk-version":       "latest",
		"run-vds":           "true",
		"run-dod":           "true",
		"run-vet":           "true",
		"working-directory": ".",
		"post-summary":      "true",
	}
	for inputName, wantDefault := range requiredInputs {
		in, ok := spec.Inputs[inputName]
		require.True(t, ok, "missing required input %q", inputName)
		assert.NotEmpty(t, in.Description, "input %q must document description", inputName)
		assert.Equal(t, wantDefault, in.Default, "input %q default mismatch", inputName)
	}

	requiredOutputs := []string{
		"vds-status",
		"dod-status",
		"vet-status",
		"roi-summary-path",
	}
	for _, outputName := range requiredOutputs {
		out, ok := spec.Outputs[outputName]
		require.True(t, ok, "missing required output %q", outputName)
		assert.NotEmpty(t, out.Description, "output %q must document description", outputName)
		assert.Contains(t, out.Value, "steps.run-gates.outputs."+outputName, "output %q must wire to run-gates step output", outputName)
	}

	var combinedRun strings.Builder
	for _, step := range spec.Runs.Steps {
		assert.Empty(t, step.Uses, "composite action step %q must stay self-contained without unpinned external uses", step.Name)
		assert.False(t, step.ContinueOnError, "composite action step %q must not bypass fail-closed execution with continue-on-error", step.Name)
		assert.Equal(t, "bash", step.Shell, "composite action step %q must declare shell: bash", step.Name)
		combinedRun.WriteString(step.Run)
		combinedRun.WriteString("\n")
	}

	script := combinedRun.String()
	assert.Contains(t, script, "workflow vds evaluate", "action must invoke VDS done-gate evaluation")
	assert.Contains(t, script, "test dashboard --check-dod", "action must invoke test dashboard --check-dod")
	assert.Contains(t, script, "--suite hygiene,tree_police", "action must invoke zqk-vet static verification")
	assert.Contains(t, script, "reports roi --format markdown", "action must generate executive ROI markdown summary")
	assert.Contains(t, script, "GITHUB_STEP_SUMMARY", "action must publish structured report to GITHUB_STEP_SUMMARY")
	assert.Contains(t, script, "GITHUB_OUTPUT", "action must emit gate statuses to GITHUB_OUTPUT")
	assert.Contains(t, script, "exit 1", "action must fail closed with non-zero exit code on gate failure")
}
