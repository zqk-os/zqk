package releasegate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	resolveTagStepID     = "resolve"
	cutTagStepName       = "Cut Annotated Release Tag on Main"
	rerunLatestInputName = "rerun_latest"
	latestTestTag        = "v0.15.4"
	previousTestTag      = "v0.15.3"
)

type releaseRerunStepDoc struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	If   string            `yaml:"if"`
	Env  map[string]string `yaml:"env"`
	Run  string            `yaml:"run"`
}

type releaseRerunWorkflowDoc struct {
	On struct {
		WorkflowDispatch struct {
			Inputs map[string]struct {
				Type    string `yaml:"type"`
				Default any    `yaml:"default"`
			} `yaml:"inputs"`
		} `yaml:"workflow_dispatch"`
	} `yaml:"on"`
	Jobs map[string]struct {
		If      string                `yaml:"if"`
		Needs   any                   `yaml:"needs"`
		Outputs map[string]string     `yaml:"outputs"`
		Steps   []releaseRerunStepDoc `yaml:"steps"`
	} `yaml:"jobs"`
}

func loadReleaseRerunWorkflow(t *testing.T) releaseRerunWorkflowDoc {
	t.Helper()
	var wf releaseRerunWorkflowDoc
	_ = loadReleaseWorkflowYAML(t, findModuleRoot(t), &wf)
	return wf
}

func findReleaseRerunStep(t *testing.T, steps []releaseRerunStepDoc, match func(releaseRerunStepDoc) bool) releaseRerunStepDoc {
	t.Helper()
	for _, step := range steps {
		if match(step) {
			return step
		}
	}
	t.Fatal("release.yml prepare job is missing an expected step")
	return releaseRerunStepDoc{}
}

func TestReleaseWorkflow_RerunLatestGating(t *testing.T) {
	t.Parallel()
	wf := loadReleaseRerunWorkflow(t)

	input, ok := wf.On.WorkflowDispatch.Inputs[rerunLatestInputName]
	require.True(t, ok, "release.yml must declare workflow_dispatch input %s", rerunLatestInputName)
	assert.Equal(t, "boolean", input.Type)
	assert.Equal(t, false, input.Default, "rerun_latest must default to false so normal dispatches still refuse existing tags")

	prepare := wf.Jobs["prepare"]
	assert.Equal(t, "${{ steps.resolve.outputs.rerun }}", prepare.Outputs["rerun"])
	assert.Equal(t, "${{ steps.resolve.outputs.publish_assets }}", prepare.Outputs["publish_assets"])
	cutTag := findReleaseRerunStep(t, prepare.Steps, func(s releaseRerunStepDoc) bool { return s.Name == cutTagStepName })
	assert.Contains(t, cutTag.If, "steps.resolve.outputs.rerun != 'true'", "re-runs must never cut a tag")

	for _, job := range []string{"goreleaser", "publish-containers"} {
		assert.Contains(t, wf.Jobs[job].If, "needs.prepare.outputs.publish_assets == 'true'", "%s must be skipped when re-running a published release so its assets are not rewritten", job)
	}

	docs := wf.Jobs["docs-portal"]
	assert.Equal(t, "prepare", docs.Needs, "docs-portal must depend only on prepare so a re-run reaches it while goreleaser is skipped")
	assert.NotContains(t, docs.If, "rerun", "docs-portal must run on re-runs")
	assert.Contains(t, fmt.Sprint(wf.Jobs["goreleaser"].Needs), "docs-portal", "release assets must publish only after the docs portal deploys")
}

type resolveScriptFixture struct {
	repoDir    string
	binDir     string
	outputPath string
}

func runFixtureGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, context.Background(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

func newResolveScriptFixture(t *testing.T, tags ...string) resolveScriptFixture {
	t.Helper()
	root := t.TempDir()
	fix := resolveScriptFixture{
		repoDir:    filepath.Join(root, "repo"),
		binDir:     filepath.Join(root, "bin"),
		outputPath: filepath.Join(root, "github_output"),
	}
	require.NoError(t, fileutil.EnsureDir(fix.repoDir))
	require.NoError(t, fileutil.EnsureDir(fix.binDir))

	runFixtureGit(t, fix.repoDir, "init", "-q", "-b", "main")
	runFixtureGit(t, fix.repoDir, "config", "user.email", "test@example.com")
	runFixtureGit(t, fix.repoDir, "config", "user.name", "test")
	for _, tag := range tags {
		runFixtureGit(t, fix.repoDir, "commit", "-q", "--allow-empty", "-m", "release "+tag)
		runFixtureGit(t, fix.repoDir, "tag", tag)
	}
	runFixtureGit(t, fix.repoDir, "commit", "-q", "--allow-empty", "-m", "unreleased work")

	ghStub := "#!/usr/bin/env bash\n" +
		"if [ \"$1 $2\" = \"release view\" ]; then\n" +
		"  for t in ${GH_STUB_RELEASES:-}; do [ \"$t\" = \"$3\" ] && exit 0; done\n" +
		"  echo \"release not found\" >&2; exit 1\n" +
		"fi\n" +
		"exit 2\n"
	require.NoError(t, fileutil.WriteDurableExecutableFile(filepath.Join(fix.binDir, "gh"), []byte(ghStub)))
	return fix
}

func (f resolveScriptFixture) run(t *testing.T, script string, env map[string]string) (string, map[string]string, error) {
	t.Helper()
	base := map[string]string{
		"EVENT_NAME":         "workflow_dispatch",
		"REF":                "refs/heads/main",
		"REF_NAME":           "main",
		"INPUT_BUMP":         "patch",
		"INPUT_VERSION":      "",
		"INPUT_DRY_RUN":      "false",
		"INPUT_RERUN_LATEST": "false",
		"REPO":               "zqk-os/zqk",
		"GH_STUB_RELEASES":   latestTestTag + " " + previousTestTag,
		"GITHUB_OUTPUT":      f.outputPath,
		"PATH":               f.binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME":               os.Getenv("HOME"),
	}
	for k, v := range env {
		base[k] = v
	}
	cmdEnv := make([]string, 0, len(base))
	for k, v := range base {
		cmdEnv = append(cmdEnv, k+"="+v)
	}

	cmd := testkit.ManagedCommand(t, context.Background(), "bash", "-c", script)
	cmd.Dir = f.repoDir
	cmd.Env = cmdEnv
	out, err := cmd.CombinedOutput()

	outputs := map[string]string{}
	if data, readErr := fileutil.ReadFile(f.outputPath); readErr == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if k, v, found := strings.Cut(line, "="); found {
				outputs[k] = v
			}
		}
	}
	return string(out), outputs, err
}

func TestReleaseWorkflow_RerunLatestResolveScript(t *testing.T) {
	t.Parallel()
	wf := loadReleaseRerunWorkflow(t)
	resolve := findReleaseRerunStep(t, wf.Jobs["prepare"].Steps, func(s releaseRerunStepDoc) bool { return s.ID == resolveTagStepID })
	require.NotEmpty(t, resolve.Run)

	cases := []struct {
		name        string
		tags        []string
		env         map[string]string
		wantErr     string
		wantTag     string
		wantRerun   string
		wantPublish string
	}{
		{name: "rerun_published_release_skips_assets", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"INPUT_RERUN_LATEST": "true"}, wantTag: latestTestTag, wantRerun: "true", wantPublish: "false"},
		{name: "rerun_accepts_explicit_latest_tag", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"INPUT_RERUN_LATEST": "true", "INPUT_VERSION": latestTestTag}, wantTag: latestTestTag, wantRerun: "true", wantPublish: "false"},
		{name: "rerun_rejects_older_tag", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"INPUT_RERUN_LATEST": "true", "INPUT_VERSION": previousTestTag}, wantErr: "only re-runs the latest release tag " + latestTestTag},
		{name: "rerun_unpublished_release_resumes_assets", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"INPUT_RERUN_LATEST": "true", "GH_STUB_RELEASES": previousTestTag}, wantTag: latestTestTag, wantRerun: "true", wantPublish: "true"},
		{name: "rerun_requires_existing_tag", tags: nil,
			env: map[string]string{"INPUT_RERUN_LATEST": "true"}, wantErr: "requires an existing release tag"},
		{name: "rerun_still_main_only", tags: []string{latestTestTag},
			env: map[string]string{"INPUT_RERUN_LATEST": "true", "REF": "refs/heads/feature"}, wantErr: "may only be cut off refs/heads/main"},
		{name: "tag_dispatch_resolves_existing_tag", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"REF": "refs/tags/" + latestTestTag, "REF_NAME": latestTestTag}, wantTag: latestTestTag, wantRerun: "false", wantPublish: "true"},
		{name: "tag_dispatch_rerun_published_skips_assets", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"INPUT_RERUN_LATEST": "true", "REF": "refs/tags/" + latestTestTag, "REF_NAME": latestTestTag}, wantTag: latestTestTag, wantRerun: "true", wantPublish: "false"},
		{name: "tag_dispatch_rerun_unpublished_resumes_assets", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"INPUT_RERUN_LATEST": "true", "REF": "refs/tags/" + latestTestTag, "REF_NAME": latestTestTag, "GH_STUB_RELEASES": previousTestTag}, wantTag: latestTestTag, wantRerun: "true", wantPublish: "true"},
		{name: "tag_dispatch_missing_tag_fails", tags: []string{latestTestTag},
			env: map[string]string{"REF": "refs/tags/v9.9.9", "REF_NAME": "v9.9.9"}, wantErr: "does not exist"},
		{name: "normal_dispatch_refuses_existing_tag_with_hint", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{"INPUT_VERSION": latestTestTag}, wantErr: "already exists; to resume or re-run the latest release, dispatch with -f rerun_latest=true"},
		{name: "normal_dispatch_bumps_patch", tags: []string{previousTestTag, latestTestTag},
			env: map[string]string{}, wantTag: "v0.15.5", wantRerun: "false", wantPublish: "true"},
		{name: "tag_push_never_reruns", tags: []string{latestTestTag},
			env: map[string]string{"EVENT_NAME": "push", "REF": "refs/tags/v0.15.5", "REF_NAME": "v0.15.5", "INPUT_RERUN_LATEST": "true"}, wantTag: "v0.15.5", wantRerun: "false", wantPublish: "true"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fix := newResolveScriptFixture(t, tc.tags...)
			out, outputs, err := fix.run(t, resolve.Run, tc.env)
			if tc.wantErr != "" {
				require.Error(t, err, out)
				assert.Contains(t, out, tc.wantErr)
				assert.Empty(t, outputs["tag"], "failed resolution must not emit a tag output")
				return
			}
			require.NoError(t, err, out)
			assert.Equal(t, tc.wantTag, outputs["tag"])
			assert.Equal(t, tc.wantRerun, outputs["rerun"])
			assert.Equal(t, tc.wantPublish, outputs["publish_assets"])
			assert.Equal(t, "false", outputs["dry_run"])
		})
	}
}
