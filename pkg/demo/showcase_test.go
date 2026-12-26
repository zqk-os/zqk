package demo

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runShowcaseTest(t *testing.T, opts DemoOptions) (*DemoReport, string) {
	t.Helper()
	var buf bytes.Buffer
	opts.Writer = &buf
	report, err := NewShowcase(opts).Run()
	require.NoError(t, err)
	require.NotNil(t, report)
	return report, buf.String()
}

func TestShowcase_AllScenesInstant(t *testing.T) {
	report, output := runShowcaseTest(t, DemoOptions{
		Step:           StepAll,
		Speed:          SpeedInstant,
		NonInteractive: true,
		Reader:         strings.NewReader("\n"),
	})

	assert.True(t, report.Success)
	assert.Len(t, report.Scenes, 4)

	assert.Contains(t, output, SceneNameAST)
	assert.Contains(t, output, SceneNameVDS)
	assert.Contains(t, output, SceneNameSwarm)
	assert.Contains(t, output, SceneNameStar)
	assert.Contains(t, output, GitHubRepoURL)
	assert.Contains(t, output, GitHubForkURL)
	assert.Contains(t, output, DocumentationURL)
}

func TestShowcase_IndividualScenes(t *testing.T) {
	steps := []string{StepAST, StepVDS, StepSwarm, StepStar}

	for _, step := range steps {
		t.Run(step, func(t *testing.T) {
			report, _ := runShowcaseTest(t, DemoOptions{
				Step:           step,
				Speed:          SpeedInstant,
				NonInteractive: true,
			})
			assert.True(t, report.Success)
			assert.Len(t, report.Scenes, 1)
		})
	}
}

func TestShowcase_InteractiveStarPrompt(t *testing.T) {
	report, output := runShowcaseTest(t, DemoOptions{
		Step:           StepStar,
		Speed:          SpeedInstant,
		NonInteractive: false,
		Reader:         strings.NewReader("star\n"),
	})

	assert.True(t, report.Success)
	assert.True(t, report.Starred)
	assert.Contains(t, output, "Thank you for starring ZQK")
}
