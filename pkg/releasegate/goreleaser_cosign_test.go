package releasegate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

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

func loadGoreleaserMinimalConfig(t *testing.T, root string) goreleaserMinimalConfig {
	t.Helper()
	data, err := fileutil.ReadFile(filepath.Join(root, ".goreleaser.yaml"))
	require.NoError(t, err)

	var cfg goreleaserMinimalConfig
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	return cfg
}

func TestGoreleaserCosignCertificateAndInstallerVerification(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)

	t.Run("goreleaser_declares_certificate_and_signature_artifacts", func(t *testing.T) {
		t.Parallel()
		cfg := loadGoreleaserMinimalConfig(t, root)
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
		cfg := loadGoreleaserMinimalConfig(t, root)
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

	t.Run("release_workflow_signs_only_on_tag_ref", func(t *testing.T) {
		t.Parallel()
		verifyReleaseWorkflowSignsOnlyOnTagRef(t, root)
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

	t.Run("verify_checksums_signature_fail_closed_and_oidc_contract", func(t *testing.T) {
		t.Parallel()
		verifyChecksumsSignatureFailClosedSubtests(t, root)
	})

	t.Run("release_workflow_trigger_refs_align_with_installer_identity_regexp", func(t *testing.T) {
		t.Parallel()
		verifyReleaseWorkflowInstallerIdentityAlignment(t, root)
	})
}

const (
	cosignOIDCIdentityRegexp = `^https://github.com/zqk-os/zqk/\.github/workflows/release\.yml@refs/(tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$|heads/main$)`
	cosignTagIdentity        = "https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v0.15.3"
	cosignMainIdentity       = "https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/main"
)

func verifyChecksumsSignatureFailClosedSubtests(t *testing.T, root string) {
	t.Helper()
	funcDef := extractVerifyChecksumsFunc(t, root)
	validChecksums := []byte("abc  zqk_0.15.3_linux_amd64.tar.gz\n")

	// Materialize one immutable fake cosign executable before spawning parallel subtests so no
	// goroutine holds a write FD to an executable while sibling subtests fork (prevents Linux ETXTBSY).
	sharedBinDir := filepath.Join(t.TempDir(), "cosign-bin")
	sharedFakeCosign := writeFailClosedFakeCosign(t, sharedBinDir)

	t.Run("missing_pem_fails_closed", func(t *testing.T) {
		t.Parallel()
		assertVerifyChecksumsFailure(t, sharedBinDir, sharedFakeCosign, funcDef, validChecksums, true, false, false, cosignTagIdentity, "certificate file")
	})

	t.Run("missing_sig_fails_closed", func(t *testing.T) {
		t.Parallel()
		assertVerifyChecksumsFailure(t, sharedBinDir, sharedFakeCosign, funcDef, validChecksums, false, true, false, cosignTagIdentity, "signature file")
	})

	t.Run("tampered_checksums_fails_closed", func(t *testing.T) {
		t.Parallel()
		assertVerifyChecksumsFailure(t, sharedBinDir, sharedFakeCosign, funcDef, validChecksums, true, true, true, cosignTagIdentity, "cosign signature verification failed")
	})

	t.Run("mismatched_oidc_certificate_identity_fails_closed", func(t *testing.T) {
		t.Parallel()
		badIdentities := []string{
			"https://github.com/zqk-os/zqk/.github/workflows/ci.yml@refs/heads/main",
			"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/feature",
			"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/main-evil",
			"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/latest",
		}
		for _, badIdentity := range badIdentities {
			assertVerifyChecksumsFailure(t, sharedBinDir, sharedFakeCosign, funcDef, validChecksums, true, true, false, badIdentity, "cosign signature verification failed")
		}
	})

	t.Run("missing_cosign_binary_fails_closed", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		emptyBinDir := filepath.Join(tmpDir, "empty-bin")
		require.NoError(t, fileutil.EnsureDir(emptyBinDir))
		checksumsFile := filepath.Join(tmpDir, "checksums.txt")
		writeSignedChecksumsFixture(t, checksumsFile, validChecksums, true, true)

		out, err := runVerifyChecksumsScript(t, funcDef, checksumsFile, []string{
			"PATH=" + emptyBinDir,
			"ZQK_REQUIRE_COSIGN=1",
		})
		require.Error(t, err, "missing cosign binary with ZQK_REQUIRE_COSIGN=1 must fail closed")
		assert.Contains(t, string(out), "cosign command not found")
	})

	t.Run("valid_signed_checksums_pass_for_tag_and_main_identities", func(t *testing.T) {
		t.Parallel()
		verifyValidChecksumsIdentities(t, sharedBinDir, sharedFakeCosign, funcDef, validChecksums)
	})

	t.Run("fake_cosign_rejects_invalid_subcommand_and_flags", func(t *testing.T) {
		t.Parallel()
		verifyFakeCosignRejectsInvalidInvocations(t, sharedBinDir, sharedFakeCosign, validChecksums)
	})

	t.Run("shared_fake_cosign_passes_without_args_log_env", func(t *testing.T) {
		t.Parallel()
		fix := setupFakeCosignFixture(t, sharedBinDir, sharedFakeCosign, validChecksums, true, true)
		out, err := runVerifyChecksumsScript(t, funcDef, fix.checksumsFile, []string{
			"PATH=" + fix.binDir + ":" + os.Getenv("PATH"),
			"ZQK_REQUIRE_COSIGN=1",
			"TEST_COSIGN_CERT_IDENTITY=" + cosignTagIdentity,
		})
		require.NoError(t, err, "expected verification pass without TEST_COSIGN_ARGS_LOG, got: %s", string(out))
		_, statErr := fileutil.Stat(fix.argsLog)
		assert.ErrorIs(t, statErr, os.ErrNotExist, "args log should not be created when TEST_COSIGN_ARGS_LOG is unset")
	})
}

type fakeCosignFixture struct {
	binDir        string
	argsLog       string
	fakeCosign    string
	checksumsFile string
}

func setupFakeCosignFixture(t *testing.T, sharedBinDir, sharedFakeCosign string, content []byte, writeSig, writePem bool) fakeCosignFixture {
	t.Helper()
	tmpDir := t.TempDir()
	argsLog := filepath.Join(tmpDir, "cosign-args.log")
	checksumsFile := filepath.Join(tmpDir, "checksums.txt")
	writeSignedChecksumsFixture(t, checksumsFile, content, writeSig, writePem)
	return fakeCosignFixture{
		binDir:        sharedBinDir,
		argsLog:       argsLog,
		fakeCosign:    sharedFakeCosign,
		checksumsFile: checksumsFile,
	}
}

func assertVerifyChecksumsFailure(t *testing.T, sharedBinDir, sharedFakeCosign, funcDef string, content []byte, writeSig, writePem, tamper bool, identity, wantErr string) {
	t.Helper()
	fix := setupFakeCosignFixture(t, sharedBinDir, sharedFakeCosign, content, writeSig, writePem)
	if tamper {
		require.NoError(t, fileutil.WriteStandardFile(fix.checksumsFile, []byte("deadbeef  zqk_0.15.3_linux_amd64.tar.gz\n")))
	}

	out, err := runVerifyChecksumsScript(t, funcDef, fix.checksumsFile, []string{
		"PATH=" + fix.binDir + ":" + os.Getenv("PATH"),
		"ZQK_REQUIRE_COSIGN=1",
		"TEST_COSIGN_CERT_IDENTITY=" + identity,
		"TEST_COSIGN_ARGS_LOG=" + fix.argsLog,
	})
	require.Error(t, err, "expected failure containing %q for identity %q", wantErr, identity)
	assert.Contains(t, string(out), wantErr)
}

func verifyValidChecksumsIdentities(t *testing.T, sharedBinDir, sharedFakeCosign, funcDef string, validChecksums []byte) {
	t.Helper()
	for _, identity := range []string{cosignTagIdentity, cosignMainIdentity} {
		fix := setupFakeCosignFixture(t, sharedBinDir, sharedFakeCosign, validChecksums, true, true)

		out, err := runVerifyChecksumsScript(t, funcDef, fix.checksumsFile, []string{
			"PATH=" + fix.binDir + ":" + os.Getenv("PATH"),
			"ZQK_REQUIRE_COSIGN=1",
			"TEST_COSIGN_CERT_IDENTITY=" + identity,
			"TEST_COSIGN_ARGS_LOG=" + fix.argsLog,
		})
		require.NoError(t, err, "expected verification pass for %q, got: %s", identity, string(out))

		loggedBytes, readErr := fileutil.ReadFile(fix.argsLog)
		require.NoError(t, readErr)
		logged := string(loggedBytes)
		assert.Contains(t, logged, "verify-blob")
		assert.Contains(t, logged, "--certificate\n"+fix.checksumsFile+".pem")
		assert.Contains(t, logged, "--signature\n"+fix.checksumsFile+".sig")
		assert.Contains(t, logged, "--certificate-identity-regexp\n"+cosignOIDCIdentityRegexp)
		assert.Contains(t, logged, "--certificate-oidc-issuer\nhttps://token.actions.githubusercontent.com")
	}
}

func verifyFakeCosignRejectsInvalidInvocations(t *testing.T, sharedBinDir, sharedFakeCosign string, validChecksums []byte) {
	t.Helper()
	fix := setupFakeCosignFixture(t, sharedBinDir, sharedFakeCosign, validChecksums, true, true)

	cases := []struct {
		name     string
		args     []string
		wantCode int
	}{
		{name: "unknown_subcommand", args: []string{"sign-blob", fix.checksumsFile}, wantCode: 2},
		{name: "unknown_flag", args: []string{"verify-blob", "--bogus-flag", "x", fix.checksumsFile}, wantCode: 2},
		{name: "missing_required_flags", args: []string{"verify-blob", fix.checksumsFile}, wantCode: 2},
		{
			name: "wrong_oidc_issuer",
			args: []string{
				"verify-blob",
				"--certificate", fix.checksumsFile + ".pem",
				"--signature", fix.checksumsFile + ".sig",
				"--certificate-identity-regexp", cosignOIDCIdentityRegexp,
				"--certificate-oidc-issuer", "https://evil.example.com",
				fix.checksumsFile,
			},
			wantCode: 1,
		},
	}

	env := append(os.Environ(),
		"TEST_COSIGN_CERT_IDENTITY="+cosignTagIdentity,
		"TEST_COSIGN_ARGS_LOG="+fix.argsLog,
	)
	for _, tc := range cases {
		out, err := runManagedCommandETXTBSYSafe(t, env, fix.fakeCosign, tc.args...)
		require.Error(t, err, "case %s must fail closed (output: %s)", tc.name, string(out))
		var exitErr *exec.ExitError
		require.True(t, errors.As(err, &exitErr), "case %s must return ExitError, got %T: %v (output: %s)", tc.name, err, err, string(out))
		assert.Equal(t, tc.wantCode, exitErr.ExitCode(), "case %s exit code mismatch (output: %s)", tc.name, string(out))
	}
}

func extractVerifyChecksumsFunc(t *testing.T, root string) string {
	t.Helper()
	scriptsInstall, err := fileutil.ReadFile(filepath.Join(root, "scripts", "install.sh"))
	require.NoError(t, err)
	content := string(scriptsInstall)

	startIdx := strings.Index(content, "_verify_checksums_signature() {")
	require.Greater(t, startIdx, 0)
	endIdx := strings.Index(content[startIdx:], "\n}\n")
	require.Greater(t, endIdx, 0)
	return content[startIdx : startIdx+endIdx+3]
}

func writeSignedChecksumsFixture(t *testing.T, checksumsFile string, content []byte, writeSig, writePem bool) {
	t.Helper()
	require.NoError(t, fileutil.WriteStandardFile(checksumsFile, content))
	if writeSig {
		sum := sha256.Sum256(content)
		require.NoError(t, fileutil.WriteStandardFile(checksumsFile+".sig", []byte(hex.EncodeToString(sum[:])+"\n")))
	}
	if writePem {
		require.NoError(t, fileutil.WriteStandardFile(checksumsFile+".pem", []byte("-----BEGIN CERTIFICATE-----\nTEST-CERT\n-----END CERTIFICATE-----\n")))
	}
}

const failClosedFakeCosignBody = `
if [ -n "${TEST_COSIGN_ARGS_LOG:-}" ]; then
  printf '%s\n' "$@" > "$TEST_COSIGN_ARGS_LOG"
fi

if [ "$#" -lt 1 ] || [ "$1" != "verify-blob" ]; then
  echo "cosign: unsupported subcommand: ${1:-<missing>}" >&2
  exit 2
fi
shift

cert=""
sig=""
identity_re=""
oidc_issuer=""
key=""
target=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --certificate)
      [ "$#" -ge 2 ] || { echo "cosign: --certificate requires value" >&2; exit 2; }
      cert="$2"
      shift 2
      ;;
    --signature)
      [ "$#" -ge 2 ] || { echo "cosign: --signature requires value" >&2; exit 2; }
      sig="$2"
      shift 2
      ;;
    --certificate-identity-regexp)
      [ "$#" -ge 2 ] || { echo "cosign: --certificate-identity-regexp requires value" >&2; exit 2; }
      identity_re="$2"
      shift 2
      ;;
    --certificate-oidc-issuer)
      [ "$#" -ge 2 ] || { echo "cosign: --certificate-oidc-issuer requires value" >&2; exit 2; }
      oidc_issuer="$2"
      shift 2
      ;;
    --key)
      [ "$#" -ge 2 ] || { echo "cosign: --key requires value" >&2; exit 2; }
      key="$2"
      shift 2
      ;;
    -*)
      echo "cosign: unknown flag: $1" >&2
      exit 2
      ;;
    *)
      if [ -n "$target" ]; then
        echo "cosign: unexpected extra positional argument: $1" >&2
        exit 2
      fi
      target="$1"
      shift
      ;;
  esac
done

if [ -z "$target" ] || [ ! -s "$target" ]; then
  echo "cosign: target file missing or empty: $target" >&2
  exit 2
fi
if [ -z "$sig" ] || [ ! -s "$sig" ]; then
  echo "cosign: signature file missing or empty: $sig" >&2
  exit 2
fi

if [ -n "$key" ] && [ -n "$cert" ]; then
  echo "cosign: --key and --certificate are mutually exclusive" >&2
  exit 2
elif [ -n "$key" ]; then
  if [ ! -s "$key" ]; then
    echo "cosign: key file missing or empty: $key" >&2
    exit 2
  fi
elif [ -n "$cert" ]; then
  if [ ! -s "$cert" ]; then
    echo "cosign: certificate file missing or empty: $cert" >&2
    exit 2
  fi
  if [ -z "$identity_re" ] || [ -z "$oidc_issuer" ]; then
    echo "cosign: keyless verify-blob requires --certificate-identity-regexp and --certificate-oidc-issuer" >&2
    exit 2
  fi
  if [ "$oidc_issuer" != "https://token.actions.githubusercontent.com" ]; then
    echo "cosign: unexpected oidc issuer: $oidc_issuer" >&2
    exit 1
  fi
  cert_identity="${TEST_COSIGN_CERT_IDENTITY:-}"
  if [ -z "$cert_identity" ]; then
    echo "cosign: missing TEST_COSIGN_CERT_IDENTITY for certificate SAN verification" >&2
    exit 1
  fi
  if ! printf '%s\n' "$cert_identity" | grep -Eq -- "$identity_re"; then
    echo "cosign: certificate identity mismatch: $cert_identity" >&2
    exit 1
  fi
else
  echo "cosign: verify-blob requires --certificate or --key" >&2
  exit 2
fi

if command -v sha256sum >/dev/null 2>&1; then
  actual_sha256=$(sha256sum "$target" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  actual_sha256=$(shasum -a 256 "$target" | awk '{print $1}')
else
  echo "cosign: neither sha256sum nor shasum available" >&2
  exit 2
fi
expected_sha256=$(tr -d ' \t\r\n' < "$sig")
if [ "$actual_sha256" != "$expected_sha256" ]; then
  echo "cosign: signature digest mismatch" >&2
  exit 1
fi
exit 0
`

// cosignExecMu synchronizes executable script creation (WLock) against subprocess forks (RLock)
// so no goroutine can hold an open write FD to an executable while another goroutine forks on Linux.
var cosignExecMu sync.RWMutex

func writeFailClosedFakeCosign(t *testing.T, binDir string) string {
	t.Helper()
	cosignExecMu.Lock()
	defer cosignExecMu.Unlock()

	require.NoError(t, fileutil.EnsureDir(binDir))
	fakeCosign := filepath.Join(binDir, "cosign")
	script := "#!/bin/sh\nset -eu\n" + failClosedFakeCosignBody
	// Atomic temp-file write + fsync + close + rename avoids partially written executables.
	require.NoError(t, fileutil.WriteDurableExecutableFile(fakeCosign, []byte(script)))
	return fakeCosign
}

func isETXTBSYFailure(out []byte, err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, syscall.ETXTBSY) || strings.Contains(string(out), "Text file busy")
}

// runManagedCommandETXTBSYSafe holds cosignExecMu.RLock across fork/exec (preventing concurrent
// write-FD inheritance) and retains bounded retry fallback for transient Linux ETXTBSY races.
func runManagedCommandETXTBSYSafe(t *testing.T, env []string, name string, args ...string) ([]byte, error) {
	t.Helper()
	const maxAttempts = 6
	var (
		out []byte
		err error
	)
	for attempt := 0; attempt < maxAttempts; attempt++ {
		cosignExecMu.RLock()
		cmd := testkit.ManagedCommand(t, context.Background(), name, args...)
		cmd.Env = env
		out, err = cmd.CombinedOutput()
		cosignExecMu.RUnlock()
		if !isETXTBSYFailure(out, err) {
			return out, err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 15 * time.Millisecond)
		<-timer.C
	}
	return out, err
}

func runVerifyChecksumsScript(t *testing.T, funcDef, checksumsFile string, envOverrides []string) ([]byte, error) {
	t.Helper()
	script := "set -e\n" + funcDef + "\n_verify_checksums_signature \"" + checksumsFile + "\"\n"
	env := append([]string{}, os.Environ()...)
	env = append(env, envOverrides...)
	return runManagedCommandETXTBSYSafe(t, env, "sh", "-c", script)
}

func TestETXTBSYRetryPredicate(t *testing.T) {
	t.Parallel()
	pathErr := &os.PathError{Op: "fork/exec", Path: "/tmp/cosign", Err: syscall.ETXTBSY}
	assert.True(t, isETXTBSYFailure(nil, pathErr))
	assert.True(t, isETXTBSYFailure([]byte("sh: 1: cosign: Text file busy\n"), errors.New("exit status 126")))
	assert.False(t, isETXTBSYFailure([]byte("cosign: unsupported subcommand"), errors.New("exit status 2")))
	assert.False(t, isETXTBSYFailure([]byte("Text file busy"), nil))
}

type releaseWorkflowTriggerDoc struct {
	On struct {
		WorkflowDispatch map[string]any `yaml:"workflow_dispatch"`
		Push             struct {
			Tags []string `yaml:"tags"`
		} `yaml:"push"`
	} `yaml:"on"`
}

func loadReleaseWorkflowYAML(t *testing.T, root string, out any) string {
	t.Helper()
	wfBytes, err := fileutil.ReadFile(filepath.Join(root, ".github", "workflows", "release.yml"))
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(wfBytes, out), "release.yml must parse as valid YAML")
	return string(wfBytes)
}

func verifyReleaseWorkflowSignsOnlyOnTagRef(t *testing.T, root string) {
	t.Helper()
	var wf releaseRerunWorkflowDoc
	wfContent := loadReleaseWorkflowYAML(t, root, &wf)
	for _, job := range []string{"goreleaser", "docs-portal", "publish-containers"} {
		assert.Contains(t, wf.Jobs[job].If, "startsWith(github.ref, 'refs/tags/')", "%s must only run on refs/tags/ so OIDC signing names the release tag", job)
	}
	assert.Contains(t, wfContent, "actions: write", "prepare job must have actions: write to dispatch the tag-pinned workflow run")
	assert.Contains(t, wfContent, `gh workflow run release.yml`, "main dispatch must trigger release.yml on refs/tags/<tag>")
	assert.Contains(t, wfContent, `--ref "refs/tags/${RELEASE_TAG}"`, "dispatched workflow run must target refs/tags/${RELEASE_TAG}")

	runbookBytes, err := fileutil.ReadFile(filepath.Join(root, "docs", "guides", "RELEASE_OPERATIONS.md"))
	require.NoError(t, err)
	runbook := string(runbookBytes)
	assert.Contains(t, runbook, `--certificate-identity "https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v`)
	assert.Contains(t, runbook, `--certificate-oidc-issuer "https://token.actions.githubusercontent.com"`)
}

func verifyReleaseWorkflowInstallerIdentityAlignment(t *testing.T, root string) {
	t.Helper()
	var wf releaseWorkflowTriggerDoc
	wfContent := loadReleaseWorkflowYAML(t, root, &wf)
	assert.Contains(t, wf.On.Push.Tags, "v*", "release.yml push trigger must match v* tags")
	assert.NotNil(t, wf.On.WorkflowDispatch, "release.yml must declare workflow_dispatch trigger")
	assert.Contains(t, wfContent, `if [ "${REF}" != "refs/heads/main" ]; then`, "release.yml must restrict workflow_dispatch to refs/heads/main")
	assert.Contains(t, wfContent, `^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`, "release.yml must enforce SemVer tag format")

	installBytes, err := fileutil.ReadFile(filepath.Join(root, "scripts", "install.sh"))
	require.NoError(t, err)
	reLine := regexp.MustCompile(`--certificate-identity-regexp\s+"([^"]+)"`)
	match := reLine.FindStringSubmatch(string(installBytes))
	require.Len(t, match, 2, "scripts/install.sh must declare --certificate-identity-regexp")

	rawPattern := strings.ReplaceAll(match[1], "${repo}", "zqk-os/zqk")
	unescapedPattern := strings.ReplaceAll(rawPattern, `\\`, `\`)
	identityRe, err := regexp.Compile(unescapedPattern)
	require.NoError(t, err, "installer --certificate-identity-regexp must compile")

	allowedIdentities := []string{
		"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v0.15.3",
		"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v1.2.3-rc.1",
		"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/main",
	}
	for _, id := range allowedIdentities {
		assert.True(t, identityRe.MatchString(id), "expected release trigger identity %q to match installer regexp %q", id, unescapedPattern)
	}

	rejectedIdentities := []string{
		"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/main-evil",
		"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/heads/feature",
		"https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/latest",
		"https://github.com/zqk-os/zqk/.github/workflows/ci.yml@refs/heads/main",
	}
	for _, id := range rejectedIdentities {
		assert.False(t, identityRe.MatchString(id), "expected non-release identity %q to be rejected by installer regexp %q", id, unescapedPattern)
	}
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

			pending = append(pending, dep.Uses...)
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

type releaseWorkflowStepDoc struct {
	Name            string            `yaml:"name"`
	Env             map[string]string `yaml:"env"`
	Run             string            `yaml:"run"`
	ContinueOnError bool              `yaml:"continue-on-error"`
}

type releaseWorkflowJobsDoc struct {
	Jobs map[string]releaseWorkflowJobDoc `yaml:"jobs"`
}

type releaseWorkflowJobDoc struct {
	Needs any                      `yaml:"needs"`
	If    string                   `yaml:"if"`
	Steps []releaseWorkflowStepDoc `yaml:"steps"`
}

func releaseWorkflowNeeds(raw any) []string {
	switch needs := raw.(type) {
	case nil:
		return nil
	case string:
		if strings.TrimSpace(needs) == "" {
			return nil
		}
		return []string{needs}
	case []any:
		out := make([]string, 0, len(needs))
		for _, item := range needs {
			if name, ok := item.(string); ok && strings.TrimSpace(name) != "" {
				out = append(out, name)
			}
		}
		return out
	case []string:
		return needs
	default:
		return nil
	}
}

func loadReleaseWorkflowJob(t *testing.T, root, jobName string) releaseWorkflowJobDoc {
	t.Helper()
	var wf releaseWorkflowJobsDoc
	_ = loadReleaseWorkflowYAML(t, root, &wf)
	job, ok := wf.Jobs[jobName]
	require.True(t, ok, "release.yml must declare %s job", jobName)
	return job
}

func requireExitCode(t *testing.T, err error, code int) {
	t.Helper()
	require.Error(t, err)
	var exitErr *exec.ExitError
	require.True(t, errors.As(err, &exitErr), "expected exec.ExitError, got %T: %v", err, err)
	assert.Equal(t, code, exitErr.ExitCode())
}

func loadDocsPortalDeployStep(t *testing.T, root string) releaseWorkflowStepDoc {
	t.Helper()
	job := loadReleaseWorkflowJob(t, root, "docs-portal")

	for _, step := range job.Steps {
		if step.Name == "Deploy Canonical Documentation Portal to docs.zqk.dev" {
			return step
		}
	}
	t.Fatal("release.yml docs-portal job missing 'Deploy Canonical Documentation Portal to docs.zqk.dev' step")
	return releaseWorkflowStepDoc{}
}

func setupDocsDeployStepFixture(t *testing.T, scriptBody string) (string, string) {
	t.Helper()
	workDir := t.TempDir()
	scriptDir := filepath.Join(workDir, "scripts", "open-core", "docs-portal")
	require.NoError(t, fileutil.EnsureDir(scriptDir))
	markerPath := filepath.Join(workDir, "deploy-invoked.marker")
	scriptPath := filepath.Join(scriptDir, "deploy-docs-portal.sh")
	require.NoError(t, fileutil.WriteDurableExecutableFile(scriptPath, []byte(scriptBody)))
	return workDir, markerPath
}

func runDocsDeployStepScript(t *testing.T, workDir, runScript string, envOverrides []string) ([]byte, error) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, context.Background(), "bash", "-c", runScript)
	cmd.Dir = workDir
	baseEnv := make([]string, 0, len(os.Environ())+len(envOverrides))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "DOCS_PAT=") {
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	cmd.Env = append(baseEnv, envOverrides...)
	return cmd.CombinedOutput()
}

func TestReleaseWorkflow_DocsPortalDeployTokenFailClosedContract(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)
	step := loadDocsPortalDeployStep(t, root)

	t.Run("static_floor_env_and_runbook_alignment", func(t *testing.T) {
		t.Parallel()
		assert.False(t, step.ContinueOnError, "docs-portal deploy step must never set continue-on-error (F-SUP-005)")
		assert.Equal(t, "${{ secrets.RELEASE_PUBLISH_TOKEN || secrets.DOCS_DEPLOY_TOKEN }}", strings.TrimSpace(step.Env["DOCS_PAT"]),
			"DOCS_PAT must resolve cross-repo secrets directly without GITHUB_TOKEN fallback")
		assert.NotContains(t, step.Env["DOCS_PAT"], "GITHUB_TOKEN",
			"DOCS_PAT must not fall back to GITHUB_TOKEN for cross-repo zqk-docs push")
		assert.Contains(t, step.Run, "./scripts/open-core/docs-portal/deploy-docs-portal.sh")

		runbookBytes, err := fileutil.ReadFile(filepath.Join(root, "docs", "guides", "RELEASE_OPERATIONS.md"))
		require.NoError(t, err, "docs/guides/RELEASE_OPERATIONS.md must exist")
		runbook := string(runbookBytes)
		assert.Contains(t, runbook, "RELEASE_PUBLISH_TOKEN")
		assert.Contains(t, runbook, "zqk-os/zqk-docs")
		assert.Contains(t, runbook, "zqk-os/homebrew-tap")
	})

	t.Run("operational_proof_missing_token_fails_closed_with_actionable_diagnostic", func(t *testing.T) {
		t.Parallel()
		workDir, markerPath := setupDocsDeployStepFixture(t, "#!/usr/bin/env bash\nset -euo pipefail\ntouch \""+filepath.Join(".", "deploy-invoked.marker")+"\"\n")

		out, err := runDocsDeployStepScript(t, workDir, step.Run, []string{"DOCS_PAT="})
		requireExitCode(t, err, 1)

		output := string(out)
		for _, want := range []string{
			"::error::",
			"RELEASE_PUBLISH_TOKEN",
			"DOCS_DEPLOY_TOKEN",
			"contents: write",
			"zqk-os/zqk-docs",
			"zqk-os/homebrew-tap",
			"docs/guides/RELEASE_OPERATIONS.md",
		} {
			assert.Contains(t, output, want)
		}
		_, statErr := fileutil.Stat(markerPath)
		assert.ErrorIs(t, statErr, os.ErrNotExist, "deploy script must not run when DOCS_PAT is unset")
	})

	t.Run("operational_proof_valid_token_invokes_deploy_without_secret_leak", func(t *testing.T) {
		t.Parallel()
		const sentinelSecret = "plan230-sentinel-token-do-not-leak-987654321"
		workDir, markerPath := setupDocsDeployStepFixture(t, "#!/usr/bin/env bash\nset -euo pipefail\nif [ -z \"${DOCS_PAT:-}\" ]; then exit 2; fi\necho \"deploy-ok\" > deploy-invoked.marker\n")

		out, err := runDocsDeployStepScript(t, workDir, step.Run, []string{"DOCS_PAT=" + sentinelSecret})
		require.NoError(t, err, "valid DOCS_PAT must invoke deploy script cleanly; output: %s", string(out))
		assert.NotContains(t, string(out), sentinelSecret, "deploy step must never print raw secret values")
		_, statErr := fileutil.Stat(markerPath)
		assert.NoError(t, statErr, "deploy script must execute when DOCS_PAT is set")
	})

	t.Run("negative_adversarial_boundary_never_swallows_error_or_leaks_secret", func(t *testing.T) {
		t.Parallel()
		for _, forbidden := range []string{"exit 0", "|| true", "|| echo", "echo \"${DOCS_PAT}", "echo \"$DOCS_PAT", "printf '%s' \"${DOCS_PAT}"} {
			assert.NotContains(t, step.Run, forbidden, "release.yml docs deploy step must not contain %q (F-SUP-005 / secret hygiene)", forbidden)
		}

		const sentinelSecret = "plan230-negative-sentinel-token-123456789"
		workDir, _ := setupDocsDeployStepFixture(t, "#!/usr/bin/env bash\nset -euo pipefail\necho \"simulated remote push failure\" >&2\nexit 1\n")

		out, err := runDocsDeployStepScript(t, workDir, step.Run, []string{"DOCS_PAT=" + sentinelSecret})
		require.Error(t, err, "deploy script failure must propagate fail-closed (F-SUP-005)")
		assert.NotContains(t, string(out), sentinelSecret, "failed deploy step must never leak raw secret values")
	})
}

func loadPrepareJob(t *testing.T, root string) releaseWorkflowJobDoc {
	t.Helper()
	return loadReleaseWorkflowJob(t, root, "prepare")
}

func loadPrepareDocsTokenStep(t *testing.T, root string) releaseWorkflowStepDoc {
	t.Helper()
	job := loadPrepareJob(t, root)
	for _, step := range job.Steps {
		if step.Name == "Require Cross-Repository Docs Deploy Token" {
			return step
		}
	}
	t.Fatal("release.yml prepare job missing 'Require Cross-Repository Docs Deploy Token' step")
	return releaseWorkflowStepDoc{}
}

func TestReleaseWorkflow_DocsPortalPublishesBeforeGitHubRelease(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)
	var wf releaseWorkflowJobsDoc
	_ = loadReleaseWorkflowYAML(t, root, &wf)

	docsJob, ok := wf.Jobs["docs-portal"]
	require.True(t, ok, "release.yml must declare docs-portal job")
	goreleaserJob, ok := wf.Jobs["goreleaser"]
	require.True(t, ok, "release.yml must declare goreleaser job")

	docsNeeds := releaseWorkflowNeeds(docsJob.Needs)
	assert.Contains(t, docsNeeds, "prepare", "docs-portal must wait for release preparation")
	assert.NotContains(t, docsNeeds, "goreleaser", "docs-portal must not wait for GitHub release publication")

	goreleaserNeeds := releaseWorkflowNeeds(goreleaserJob.Needs)
	assert.Contains(t, goreleaserNeeds, "prepare", "goreleaser must wait for release preparation")
	assert.Contains(t, goreleaserNeeds, "docs-portal", "GitHub release publication must wait until docs.zqk.dev deploy succeeds")
}

func TestReleaseWorkflow_PrepareRequiresDocsTokenBeforeTag(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)
	job := loadPrepareJob(t, root)
	step := loadPrepareDocsTokenStep(t, root)

	tokenIdx, tagIdx := -1, -1
	for i, candidate := range job.Steps {
		switch candidate.Name {
		case "Require Cross-Repository Docs Deploy Token":
			tokenIdx = i
		case "Cut Annotated Release Tag on Main":
			tagIdx = i
		}
	}
	require.GreaterOrEqual(t, tokenIdx, 0)
	require.GreaterOrEqual(t, tagIdx, 0)
	assert.Less(t, tokenIdx, tagIdx, "missing docs deploy token must fail before the release tag is cut")
	assert.Equal(t, "${{ secrets.RELEASE_PUBLISH_TOKEN || secrets.DOCS_DEPLOY_TOKEN }}", strings.TrimSpace(step.Env["DOCS_PAT"]))
	assert.NotContains(t, step.Env["DOCS_PAT"], "GITHUB_TOKEN")

	t.Run("missing_token_fails_closed", func(t *testing.T) {
		t.Parallel()
		out, err := runDocsDeployStepScript(t, t.TempDir(), step.Run, []string{"DOCS_PAT="})
		requireExitCode(t, err, 1)
		output := string(out)
		for _, want := range []string{
			"::error::",
			"RELEASE_PUBLISH_TOKEN",
			"DOCS_DEPLOY_TOKEN",
			"zqk-os/zqk-docs",
			"docs/guides/RELEASE_OPERATIONS.md",
		} {
			assert.Contains(t, output, want)
		}
	})

	t.Run("present_token_does_not_leak", func(t *testing.T) {
		t.Parallel()
		const sentinelSecret = "prepare-docs-token-sentinel-do-not-leak"
		out, err := runDocsDeployStepScript(t, t.TempDir(), step.Run, []string{"DOCS_PAT=" + sentinelSecret})
		require.NoError(t, err, "present docs deploy token must pass the prepare gate; output: %s", string(out))
		assert.NotContains(t, string(out), sentinelSecret)
	})
}

func TestDocsPortalDeployScript_RejectsGitHubTokenCrossRepoFallback(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)
	scriptPath := filepath.Join(root, "scripts", "open-core", "docs-portal", "deploy-docs-portal.sh")
	scriptBytes, err := fileutil.ReadFile(scriptPath)
	require.NoError(t, err)
	script := string(scriptBytes)

	assert.NotContains(t, script, `AUTH_TOKEN="${GITHUB_TOKEN}"`,
		"deploy-docs-portal.sh must not authenticate the zqk-docs push with GITHUB_TOKEN")
	assert.Contains(t, script, "DOCS_PAT", "deploy script must require the cross-repo docs deploy token")

	cmd := testkit.ManagedCommand(t, context.Background(), "bash", scriptPath)
	cmd.Dir = root
	cmd.Env = append(os.Environ(),
		"GITHUB_ACTIONS=true",
		"DOCS_PAT=",
		"GITHUB_TOKEN=github-actions-token-must-not-deploy-docs",
	)
	out, err := cmd.CombinedOutput()
	requireExitCode(t, err, 1)
	output := string(out)
	assert.Contains(t, output, "DOCS_PAT")
	assert.Contains(t, output, "GITHUB_TOKEN")
	assert.NotContains(t, output, "github-actions-token-must-not-deploy-docs")
	assert.NotContains(t, output, "Pushing to", "script must fail before attempting the cross-repo push")
}
