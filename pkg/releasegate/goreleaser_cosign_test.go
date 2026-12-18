package releasegate

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

type goreleaserSignConfig struct {
	ID          string   `yaml:"id"`
	Artifacts   string   `yaml:"artifacts"`
	Cmd         string   `yaml:"cmd"`
	Signature   string   `yaml:"signature"`
	Certificate string   `yaml:"certificate"`
	Args        []string `yaml:"args"`
}

type goreleaserArchiveConfig struct {
	Format       string   `yaml:"format"`
	Formats      []string `yaml:"formats"`
	NameTemplate string   `yaml:"name_template"`
}

type goreleaserMinimalConfig struct {
	Archives []goreleaserArchiveConfig `yaml:"archives"`
	Signs    []goreleaserSignConfig    `yaml:"signs"`
}

func TestGoreleaserCosignCertificateAndInstallerVerification(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)

	t.Run("goreleaser_declares_certificate_and_signature_artifacts", func(t *testing.T) {
		t.Parallel()
		data, err := fileutil.ReadFile(filepath.Join(root, ".goreleaser.yaml"))
		require.NoError(t, err)

		var cfg goreleaserMinimalConfig
		require.NoError(t, yaml.Unmarshal(data, &cfg))
		require.NotEmpty(t, cfg.Signs, ".goreleaser.yaml must declare at least one signs entry")

		var cosignCfg *goreleaserSignConfig
		for i := range cfg.Signs {
			if cfg.Signs[i].ID == "cosign" || cfg.Signs[i].Cmd == "cosign" {
				cosignCfg = &cfg.Signs[i]
				break
			}
		}
		require.NotNil(t, cosignCfg, ".goreleaser.yaml must declare a cosign sign block")
		assert.Equal(t, "checksum", cosignCfg.Artifacts)
		assert.Equal(t, "${artifact}.sig", cosignCfg.Signature, "signature artifact template must be explicit")
		assert.Equal(t, "${artifact}.pem", cosignCfg.Certificate, "certificate artifact template must be declared so GoReleaser uploads .pem")
		assert.Contains(t, cosignCfg.Args, "--new-bundle-format=false")
		assert.Contains(t, cosignCfg.Args, "--use-signing-config=false")
		assert.Contains(t, cosignCfg.Args, "--output-certificate=${certificate}")
		assert.Contains(t, cosignCfg.Args, "--output-signature=${signature}")
	})

	t.Run("goreleaser_uses_non_deprecated_archive_formats", func(t *testing.T) {
		t.Parallel()
		data, err := fileutil.ReadFile(filepath.Join(root, ".goreleaser.yaml"))
		require.NoError(t, err)

		var cfg goreleaserMinimalConfig
		require.NoError(t, yaml.Unmarshal(data, &cfg))
		require.NotEmpty(t, cfg.Archives, ".goreleaser.yaml must declare at least one archives entry")

		for i, archive := range cfg.Archives {
			assert.Empty(t, archive.Format, "archives[%d] must not use deprecated archives.format; use archives.formats", i)
			assert.Contains(t, archive.Formats, "tar.gz", "archives[%d].formats must include tar.gz", i)
		}
	})

	// Acceptance evidence for BLI-1797584612150166000-18208ad6: F-SUP-004 OIDC/cosign release path.
	t.Run("release_workflow_enables_oidc_and_cosign", func(t *testing.T) {
		t.Parallel()
		data, err := fileutil.ReadFile(filepath.Join(root, ".github", "workflows", "release.yml"))
		require.NoError(t, err)
		content := string(data)
		assert.Contains(t, content, "id-token: write")
		assert.Contains(t, content, "sigstore/cosign-installer")
	})

	t.Run("release_workflow_automates_main_dispatch_end_to_end", func(t *testing.T) {
		t.Parallel()
		releaseData, err := fileutil.ReadFile(filepath.Join(root, ".github", "workflows", "release.yml"))
		require.NoError(t, err)
		releaseContent := string(releaseData)

		assert.Contains(t, releaseContent, "workflow_dispatch:")
		assert.Contains(t, releaseContent, `refs/heads/main`, "workflow_dispatch releases must fail closed off non-main branches")
		assert.Contains(t, releaseContent, "ci release-notes", "release pipeline must synthesize release notes automatically without manual pre-release PRs")
		assert.Contains(t, releaseContent, "/git/tags", "release pipeline must cut annotated tags automatically on main")
		assert.Contains(t, releaseContent, "./.github/workflows/publish-containers.yml", "release pipeline must trigger container publishing automatically on workflow_dispatch")

		containerData, err := fileutil.ReadFile(filepath.Join(root, ".github", "workflows", "publish-containers.yml"))
		require.NoError(t, err)
		containerContent := string(containerData)
		assert.Contains(t, containerContent, "workflow_call:", "publish-containers.yml must support reusable workflow_call from release.yml")
		assert.Contains(t, containerContent, "release_tag:", "publish-containers.yml must accept release_tag input for workflow_call releases")
	})

	t.Run("install_scripts_match_and_pass_oidc_certificate_flags", func(t *testing.T) {
		t.Parallel()
		scriptsInstall, err := fileutil.ReadFile(filepath.Join(root, "scripts", "install.sh"))
		require.NoError(t, err)
		rootInstall, err := fileutil.ReadFile(filepath.Join(root, "install.sh"))
		require.NoError(t, err)
		assert.Equal(t, string(scriptsInstall), string(rootInstall), "root install.sh must match scripts/install.sh byte-for-byte")

		content := string(scriptsInstall)
		assert.Contains(t, content, `checksums_path}.pem`)
		assert.Contains(t, content, `--certificate "$cert_path"`)
		assert.Contains(t, content, `--signature "$sig_path"`)
		assert.Contains(t, content, `--certificate-identity-regexp`)
		assert.Contains(t, content, `--certificate-oidc-issuer "https://token.actions.githubusercontent.com"`)
	})

	t.Run("verify_checksums_signature_invokes_cosign_with_certificate_and_fails_closed_without_pem", func(t *testing.T) {
		t.Parallel()
		scriptsInstall, err := fileutil.ReadFile(filepath.Join(root, "scripts", "install.sh"))
		require.NoError(t, err)
		content := string(scriptsInstall)

		startIdx := strings.Index(content, "_verify_checksums_signature() {")
		require.Greater(t, startIdx, 0)
		endIdx := strings.Index(content[startIdx:], "\n}\n")
		require.Greater(t, endIdx, 0)
		funcDef := content[startIdx : startIdx+endIdx+3]

		tmpDir := t.TempDir()
		binDir := filepath.Join(tmpDir, "bin")
		require.NoError(t, fileutil.EnsureDir(binDir))
		argsLog := filepath.Join(tmpDir, "cosign-args.log")

		fakeCosign := filepath.Join(binDir, "cosign")
		require.NoError(t, fileutil.WriteFile(fakeCosign, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \""+argsLog+"\"\nexit 0\n"), 0o755))

		checksumsFile := filepath.Join(tmpDir, "checksums.txt")
		require.NoError(t, fileutil.WriteStandardFile(checksumsFile, []byte("abc  zqk_0.8.1_linux_amd64.tar.gz\n")))
		require.NoError(t, fileutil.WriteStandardFile(checksumsFile+".sig", []byte("sig")))

		// 1. Missing .pem with ZQK_REQUIRE_COSIGN=1 must fail closed.
		failScript := "set -e\n" + funcDef + "\nexport ZQK_REQUIRE_COSIGN=1\n_verify_checksums_signature \"" + checksumsFile + "\"\n"
		failCmd := testkit.ManagedCommand(t, context.Background(), "sh", "-c", failScript)
		failCmd.Env = append(os.Environ(), "PATH="+binDir+":"+os.Getenv("PATH"))
		failOut, failErr := failCmd.CombinedOutput()
		require.Error(t, failErr, "missing .pem with ZQK_REQUIRE_COSIGN=1 must fail closed")
		assert.Contains(t, string(failOut), "certificate file")

		// 2. Present .sig + .pem invokes cosign verify-blob with OIDC identity + issuer flags.
		require.NoError(t, fileutil.WriteStandardFile(checksumsFile+".pem", []byte("pem")))
		passScript := "set -e\n" + funcDef + "\nexport ZQK_REQUIRE_COSIGN=1\n_verify_checksums_signature \"" + checksumsFile + "\"\n"
		passCmd := testkit.ManagedCommand(t, context.Background(), "sh", "-c", passScript)
		passCmd.Env = append(os.Environ(), "PATH="+binDir+":"+os.Getenv("PATH"))
		passOut, passErr := passCmd.CombinedOutput()
		require.NoError(t, passErr, "expected verification pass, got: %s", string(passOut))

		loggedBytes, err := fileutil.ReadFile(argsLog)
		require.NoError(t, err)
		logged := string(loggedBytes)
		assert.Contains(t, logged, "verify-blob")
		assert.Contains(t, logged, "--certificate\n"+checksumsFile+".pem")
		assert.Contains(t, logged, "--signature\n"+checksumsFile+".sig")
		wantIdentityRegexp := `^https://github.com/zqk-os/zqk/\.github/workflows/release\.yml@refs/(tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$|heads/main$)`
		assert.Contains(t, logged, "--certificate-identity-regexp\n"+wantIdentityRegexp)
		assert.Contains(t, logged, "--certificate-oidc-issuer\nhttps://token.actions.githubusercontent.com")

		re := regexp.MustCompile(wantIdentityRegexp)
		assert.True(t, re.MatchString("https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v0.15.0"))
		assert.True(t, re.MatchString("https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v0.15.0-rc.1"))
		assert.True(t, re.MatchString("https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/main"))
		assert.False(t, re.MatchString("https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/main-evil"))
		assert.False(t, re.MatchString("https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/feature"))
		assert.False(t, re.MatchString("https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/latest"))
		assert.False(t, re.MatchString("https://github.com/zqk-os/zqk/.github/workflows/ci.yml@refs/heads/main"))
	})
}

type actionsLockDependency struct {
	Ref     string   `yaml:"ref"`
	Commit  string   `yaml:"commit"`
	OwnerID int64    `yaml:"owner_id"`
	RepoID  int64    `yaml:"repo_id"`
	Uses    []string `yaml:"uses"`
}

type actionsLockFile struct {
	Version      string                           `yaml:"version"`
	Workflows    map[string][]string              `yaml:"workflows"`
	Dependencies map[string]actionsLockDependency `yaml:"dependencies"`
}

func normalizeWorkflowActionRef(ref string) (string, bool) {
	if strings.HasPrefix(ref, "./") || strings.HasPrefix(ref, "docker://") {
		return "", false
	}
	atIdx := strings.Index(ref, "@")
	if atIdx < 0 {
		return ref, true
	}
	pathPart := ref[:atIdx]
	verPart := ref[atIdx+1:]
	segments := strings.Split(pathPart, "/")
	if len(segments) < 2 {
		return ref, true
	}
	return segments[0] + "/" + segments[1] + "@" + verPart, true
}

func TestActionsLockAndWorkflowSHAPinning(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)
	workflowsDir := filepath.Join(root, ".github", "workflows")

	lockBytes, err := fileutil.ReadFile(filepath.Join(workflowsDir, "actions.lock"))
	require.NoError(t, err, "actions.lock must exist")

	var lock actionsLockFile
	require.NoError(t, yaml.Unmarshal(lockBytes, &lock), "actions.lock must parse as valid YAML")
	assert.NotEmpty(t, lock.Version, "actions.lock version must be declared")
	require.NotEmpty(t, lock.Workflows, "actions.lock must enumerate workflows")
	require.NotEmpty(t, lock.Dependencies, "actions.lock must enumerate pinned dependencies")

	commitPattern := regexp.MustCompile(`^sha(?:1-[0-9a-f]{40}|256-[0-9a-f]{64})$`)
	usesPattern := regexp.MustCompile(`^\s*(?:-\s*)?uses:\s*['"]?([^\s'"#]+)['"]?`)

	entries, err := fileutil.ReadDir(workflowsDir)
	require.NoError(t, err)

	discoveredWorkflows := make(map[string]struct{})
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := filepath.Ext(entry.Name())
		if ext != ".yml" && ext != ".yaml" {
			continue
		}
		wfKey := ".github/workflows/" + entry.Name()
		discoveredWorkflows[wfKey] = struct{}{}

		lockedList, ok := lock.Workflows[wfKey]
		require.True(t, ok, "workflow %s must be present in actions.lock", wfKey)

		lockedSet := make(map[string]struct{}, len(lockedList))
		for _, item := range lockedList {
			lockedSet[item] = struct{}{}
		}

		wfBytes, readErr := fileutil.ReadFile(filepath.Join(workflowsDir, entry.Name()))
		require.NoError(t, readErr)

		actualSet := make(map[string]struct{})
		for _, line := range strings.Split(string(wfBytes), "\n") {
			match := usesPattern.FindStringSubmatch(line)
			if len(match) < 2 {
				continue
			}
			norm, external := normalizeWorkflowActionRef(match[1])
			if !external {
				continue
			}
			actualSet[norm] = struct{}{}
		}

		assert.Equal(t, lockedSet, actualSet, "workflow %s uses must match actions.lock", wfKey)

		visited := make(map[string]struct{})
		var pending []string
		for action := range actualSet {
			pending = append(pending, action)
		}
		for len(pending) > 0 {
			action := pending[0]
			pending = pending[1:]
			if _, seen := visited[action]; seen {
				continue
			}
			visited[action] = struct{}{}

			dep, exists := lock.Dependencies[action]
			require.True(t, exists, "%s: action %q missing from actions.lock dependencies", wfKey, action)
			assert.Regexp(t, commitPattern, dep.Commit, "%s: action %q must be pinned to a full commit SHA", wfKey, action)
			assert.NotEmpty(t, dep.Ref, "%s: action %q ref must be non-empty", wfKey, action)
			refLower := strings.ToLower(dep.Ref)
			assert.NotContains(t, []string{"main", "master", "head"}, refLower, "%s: action %q must not track mutable branch ref %q", wfKey, action, dep.Ref)
			assert.Positive(t, dep.OwnerID, "%s: action %q owner_id must be positive", wfKey, action)
			assert.Positive(t, dep.RepoID, "%s: action %q repo_id must be positive", wfKey, action)

			for _, transitive := range dep.Uses {
				pending = append(pending, transitive)
			}
		}
	}

	for wfKey := range lock.Workflows {
		_, exists := discoveredWorkflows[wfKey]
		assert.True(t, exists, "stale workflow %s listed in actions.lock", wfKey)
	}

	verifyBytes, err := fileutil.ReadFile(filepath.Join(workflowsDir, "actions-lock-verify.yml"))
	require.NoError(t, err)
	verifyContent := string(verifyBytes)
	assert.Contains(t, verifyContent, "actions.lock")
	assert.Contains(t, verifyContent, `sha(?:1-[0-9a-f]{40}|256-[0-9a-f]{64})`)
	assert.Contains(t, verifyContent, `".github/workflows/**"`)
}
