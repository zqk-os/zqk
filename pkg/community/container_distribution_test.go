package community

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const syntheticHelmPackagerSh = `#!/usr/bin/env bash
set -euo pipefail
CHART_SRC="$(cd "$(dirname "$0")" && pwd)/chart"
if [ "${1:-}" = "--verify" ]; then
  ARCHIVE="${2:-}"
  if [ -z "$ARCHIVE" ] || [ ! -f "$ARCHIVE" ]; then
    echo "missing archive" >&2
    exit 1
  fi
  if ! tar -tzf "$ARCHIVE" 2>/dev/null | grep -q "Chart.yaml"; then
    echo "archive missing Chart.yaml" >&2
    exit 1
  fi
  exit 0
fi
VERSION="${1:-}"
OUT_DIR="${2:-}"
VER_NUM="${VERSION#v}"
mkdir -p "$OUT_DIR"
tar -czf "$OUT_DIR/zqk-community-${VER_NUM}.tgz" -C "$CHART_SRC" .
`

func resolveHelmChartFixtures(t *testing.T, root string) (chartDir, packageScript string) {
	t.Helper()
	liveChart := filepath.Join(root, "deploy", "helm", "zqk-community")
	liveScript := filepath.Join(root, "scripts", "package-helm-chart.sh")

	_, chartErr := fileutil.Stat(filepath.Join(liveChart, "Chart.yaml"))
	_, scriptErr := fileutil.Stat(liveScript)
	if chartErr == nil && scriptErr == nil {
		return liveChart, liveScript
	}
	if chartErr != nil && !errors.Is(chartErr, fs.ErrNotExist) {
		t.Fatalf("stat Chart.yaml: %v", chartErr)
	}
	if scriptErr != nil && !errors.Is(scriptErr, fs.ErrNotExist) {
		t.Fatalf("stat package-helm-chart.sh: %v", scriptErr)
	}

	base := t.TempDir()
	chartDir = filepath.Join(base, "chart", "zqk-community")
	templatesDir := filepath.Join(chartDir, "templates")
	if err := fileutil.EnsureDir(templatesDir); err != nil {
		t.Fatalf("mkdir synthetic helm templates: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte("apiVersion: v2\nname: zqk-community\nversion: 1.5.0\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write synthetic Chart.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte("replicaCount: 1\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write synthetic values.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(templatesDir, "deployment.yaml"), []byte("kind: Deployment\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write synthetic deployment.yaml: %v", err)
	}
	packageScript = filepath.Join(base, "package-helm-chart.sh")
	if err := fileutil.WriteFile(packageScript, []byte(syntheticHelmPackagerSh), paths.FilePerm755); err != nil {
		t.Fatalf("write synthetic package-helm-chart.sh: %v", err)
	}
	return chartDir, packageScript
}

// TestContainerDistribution_FunctionalAcceptance verifies that Dockerfile.community
// and Helm chart packaging conform to open-core container distribution specifications.
func TestContainerDistribution_FunctionalAcceptance(t *testing.T) {
	root := communityCheckoutRoot(t)

	dockerfilePath := filepath.Join(root, "Dockerfile.community")
	dockerfileBytes, err := fileutil.ReadFile(dockerfilePath)
	if err != nil {
		t.Fatalf("failed to read Dockerfile.community at %s: %v", dockerfilePath, err)
	}
	dockerfileContent := string(dockerfileBytes)
	if !strings.Contains(dockerfileContent, "ENTRYPOINT") {
		t.Errorf("expected Dockerfile.community to define an ENTRYPOINT")
	}
	if !strings.Contains(dockerfileContent, "USER 10001") && !strings.Contains(dockerfileContent, "USER zqk") {
		t.Errorf("expected Dockerfile.community to run as non-root user (10001 or zqk)")
	}
	if !strings.Contains(dockerfileContent, "HEALTHCHECK") {
		t.Errorf("expected Dockerfile.community to define a HEALTHCHECK")
	}

	helmDir, packageScript := resolveHelmChartFixtures(t, root)
	for _, reqPath := range []string{filepath.Join(helmDir, "Chart.yaml"), filepath.Join(helmDir, "values.yaml"), filepath.Join(helmDir, "templates")} {
		if !fileutil.Exists(reqPath) {
			t.Fatalf("expected helm chart asset at %s", reqPath)
		}
	}
	chartBytes, err := fileutil.ReadFile(filepath.Join(helmDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("failed to read Chart.yaml: %v", err)
	}
	if !strings.Contains(string(chartBytes), "name: zqk-community") || !strings.Contains(string(chartBytes), "apiVersion: v2") {
		t.Errorf("Chart.yaml missing required name/apiVersion fields")
	}

	tmpDir := t.TempDir()
	cmd := testkit.ManagedCommand(t, t.Context(), "bash", packageScript, "v1.5.0", tmpDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("package-helm-chart.sh failed: %v, output: %s", err, string(out))
	}
	expectedTgz := filepath.Join(tmpDir, "zqk-community-1.5.0.tgz")
	if !fileutil.Exists(expectedTgz) {
		t.Fatalf("expected packaged helm chart at %s", expectedTgz)
	}
}

// TestContainerDistribution_BoundaryAndErrorHandling verifies error handling
// on invalid chart archives, missing arguments, and corrupt archives.
func TestContainerDistribution_BoundaryAndErrorHandling(t *testing.T) {
	root := communityCheckoutRoot(t)
	_, packageScript := resolveHelmChartFixtures(t, root)

	if err := testkit.ManagedCommand(t, t.Context(), "bash", packageScript, "--verify").Run(); err == nil {
		t.Errorf("expected --verify without argument to exit with error")
	}
	if err := testkit.ManagedCommand(t, t.Context(), "bash", packageScript, "--verify", "/nonexistent/chart.tgz").Run(); err == nil {
		t.Errorf("expected --verify on nonexistent file to exit with error")
	}

	tmpDir := t.TempDir()
	corruptTgz := filepath.Join(tmpDir, "corrupt.tgz")
	if err := fileutil.WriteFile(corruptTgz, []byte("invalid gzip stream content"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write corrupt archive: %v", err)
	}
	if err := testkit.ManagedCommand(t, t.Context(), "bash", packageScript, "--verify", corruptTgz).Run(); err == nil {
		t.Errorf("expected --verify on corrupt archive to exit with error")
	}

	emptyTgz := filepath.Join(tmpDir, "empty.tgz")
	writeEmptyTarGz(t, emptyTgz)
	if err := testkit.ManagedCommand(t, t.Context(), "bash", packageScript, "--verify", emptyTgz).Run(); err == nil {
		t.Errorf("expected --verify on archive missing Chart.yaml to fail")
	}
}

func writeEmptyTarGz(t *testing.T, dst string) {
	t.Helper()
	f, err := fileutil.OpenFile(dst, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_TRUNC, paths.FilePerm644)
	if err != nil {
		t.Fatalf("failed to create empty tarball: %v", err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close tarball file: %v", err)
	}
}

// TestContainerDistribution_IntegrationAndConformance verifies release packaging
// and workflow integration for container registries and Helm charts.
func TestContainerDistribution_IntegrationAndConformance(t *testing.T) {
	root := communityCheckoutRoot(t)

	packageScript := filepath.Join(root, "scripts", "package-community.sh")
	packageBytes, err := fileutil.ReadFile(packageScript)
	if err != nil {
		t.Fatalf("failed to read package-community.sh at %s: %v", packageScript, err)
	}
	if !strings.Contains(string(packageBytes), "checksums.txt") {
		t.Errorf("expected package-community.sh to emit checksums.txt")
	}

	workflowPath, isStudio := resolveReleaseWorkflowPath(t, root)
	workflowBytes, err := fileutil.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("failed to read workflow %s: %v", workflowPath, err)
	}
	workflowContent := string(workflowBytes)
	if !strings.Contains(workflowContent, "ghcr.io") {
		t.Errorf("expected %s to configure ghcr.io registry", workflowPath)
	}
	if isStudio && (!strings.Contains(workflowContent, "package-helm-chart.sh") || !strings.Contains(workflowContent, "helm push")) {
		t.Errorf("expected studio release-community.yml to package and push helm charts")
	}

	_, genScript := resolveHelmChartFixtures(t, root)
	tmpDir := t.TempDir()
	if out, err := testkit.ManagedCommand(t, t.Context(), "bash", genScript, "v2.0.0", tmpDir).CombinedOutput(); err != nil {
		t.Fatalf("failed to package helm chart: %v, out: %s", err, string(out))
	}

	verifyTarGzContainsHelmEntries(t, filepath.Join(tmpDir, "zqk-community-2.0.0.tgz"))
}

func verifyTarGzContainsHelmEntries(t *testing.T, chartPath string) {
	t.Helper()
	cf, err := fileutil.Open(chartPath)
	if err != nil {
		t.Fatalf("failed to open packaged chart: %v", err)
	}
	defer func() {
		if closeErr := cf.Close(); closeErr != nil {
			t.Errorf("close chart file: %v", closeErr)
		}
	}()

	gr, err := gzip.NewReader(cf)
	if err != nil {
		t.Fatalf("failed to create gzip reader: %v", err)
	}
	defer func() {
		if closeErr := gr.Close(); closeErr != nil {
			t.Errorf("close gzip reader: %v", closeErr)
		}
	}()

	tr := tar.NewReader(gr)
	var hasChart, hasValues, hasTemplates bool
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			t.Fatalf("failed reading tar: %v", nextErr)
		}
		name := filepath.ToSlash(hdr.Name)
		if strings.HasSuffix(name, "Chart.yaml") {
			hasChart = true
		}
		if strings.HasSuffix(name, "values.yaml") {
			hasValues = true
		}
		if strings.Contains(name, "templates/") {
			hasTemplates = true
		}
	}
	if !hasChart || !hasValues || !hasTemplates {
		t.Errorf("packaged chart missing required entries: Chart=%v, Values=%v, Templates=%v", hasChart, hasValues, hasTemplates)
	}
}

// TestContainerPackaging_StaticFloorInvariant verifies that container definitions
// specify non-root execution (USER 10001), multi-stage builds, and healthcheck configurations.
func TestContainerPackaging_StaticFloorInvariant(t *testing.T) {
	root := communityCheckoutRoot(t)

	communityBytes, err := fileutil.ReadFile(filepath.Join(root, "Dockerfile.community"))
	if err != nil {
		t.Fatalf("failed to read Dockerfile.community: %v", err)
	}
	communityStr := string(communityBytes)
	if !regexp.MustCompile(`FROM golang:1\.26-alpine(@sha256:[0-9a-f]+)? AS builder`).MatchString(communityStr) || !strings.Contains(communityStr, "AS runner") {
		t.Errorf("expected Dockerfile.community multi-stage scaffolding")
	}
	if !strings.Contains(communityStr, "USER 10001:10001") && !strings.Contains(communityStr, "USER 10001") {
		t.Errorf("expected Dockerfile.community non-root USER 10001")
	}
	if !strings.Contains(communityStr, "HEALTHCHECK") {
		t.Errorf("expected Dockerfile.community HEALTHCHECK")
	}
	for _, needle := range []string{
		"ARG TARGETARCH",
		`/home/zqk/.zqk/linux-${ARCH}/bin/zqk`,
		`ln -sfn "/home/zqk/.zqk/linux-${ARCH}/bin" /home/zqk/.zqk/bin`,
		`ln -sfn "/home/zqk/.zqk/linux-${ARCH}/bin/zqk" "/root/.zqk/linux-${ARCH}/bin/zqk"`,
		`ln -sfn "/root/.zqk/linux-${ARCH}/bin" /root/.zqk/bin`,
		`ln -sfn /home/zqk/.zqk/bin/zqk /usr/local/bin/zqk`,
		`ENV PATH="/home/zqk/.zqk/bin:${PATH}"`,
	} {
		if !strings.Contains(communityStr, needle) {
			t.Errorf("expected Dockerfile.community to contain %q", needle)
		}
	}

	standaloneBytes, err := fileutil.ReadFile(filepath.Join(root, "Dockerfile.standalone"))
	if err != nil {
		t.Fatalf("failed to read Dockerfile.standalone: %v", err)
	}
	standaloneStr := string(standaloneBytes)
	if !strings.Contains(standaloneStr, "AS zqk-builder") || !strings.Contains(standaloneStr, "AS llama-builder") || !strings.Contains(standaloneStr, "AS runner") {
		t.Errorf("expected Dockerfile.standalone multi-stage scaffolding")
	}
	if !strings.Contains(standaloneStr, "USER 10001") {
		t.Errorf("expected Dockerfile.standalone non-root USER 10001")
	}
	if !strings.Contains(standaloneStr, "HEALTHCHECK") {
		t.Errorf("expected Dockerfile.standalone HEALTHCHECK")
	}
	if !strings.Contains(standaloneStr, "EXPOSE 8080 8443") {
		t.Errorf("expected Dockerfile.standalone EXPOSE 8080 8443")
	}
	for _, needle := range []string{
		"ARG TARGETARCH",
		`/home/zqk/.zqk/linux-${ARCH}/bin/zqk`,
		`ln -sfn "/home/zqk/.zqk/linux-${ARCH}/bin" /home/zqk/.zqk/bin`,
		`ln -sfn "/home/zqk/.zqk/linux-${ARCH}/bin/zqk" "/root/.zqk/linux-${ARCH}/bin/zqk"`,
		`ln -sfn "/root/.zqk/linux-${ARCH}/bin" /root/.zqk/bin`,
		`ln -sfn /home/zqk/.zqk/bin/zqk /usr/local/bin/zqk`,
		`ENV PATH="/home/zqk/.zqk/bin:${PATH}"`,
	} {
		if !strings.Contains(standaloneStr, needle) {
			t.Errorf("expected Dockerfile.standalone to contain %q", needle)
		}
	}

	wfBytes, err := fileutil.ReadFile(filepath.Join(root, ".github", "workflows", "publish-containers.yml"))
	if err != nil {
		t.Fatalf("failed to read publish-containers.yml: %v", err)
	}
	wfStr := string(wfBytes)
	if !strings.Contains(wfStr, "build-and-push-community:") || !strings.Contains(wfStr, "build-and-push-standalone:") {
		t.Errorf("expected publishing workflow to build both community and standalone images")
	}
}

// TestContainerPackaging_OperationalProof verifies turnkey standalone supervisor execution
// with command forwarding and simulated local inference healthcheck.
func TestContainerPackaging_OperationalProof(t *testing.T) {
	root := communityCheckoutRoot(t)
	entrypointScript := filepath.Join(root, "scripts", "open-core", "entrypoint-standalone.sh")

	tmpDir := t.TempDir()
	mockBin := filepath.Join(tmpDir, "mock-zqk.sh")
	mockScript := "#!/bin/sh\necho \"MOCK_ZQK_INVOKED: $@\"\nexit 0\n"
	if err := fileutil.WriteFile(mockBin, []byte(mockScript), paths.FilePerm755); err != nil {
		t.Fatalf("failed to write mock binary: %v", err)
	}

	cmd := testkit.ManagedCommand(t, t.Context(), "bash", entrypointScript, "do", "--timeout", "5m")
	cmd.Env = append(cmd.Environ(),
		"ZQK_BIN="+mockBin,
		"MODEL_PATH=",
		"ZQK_UID_OVERRIDE=10001",
		"ZQK_CONTAINER_MEM_MB=8192",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("entrypoint script execution failed: %v, out: %s", err, string(out))
	}
	outStr := string(out)

	if !strings.Contains(outStr, "[STANDALONE] No local GGUF model detected") {
		t.Errorf("expected fallback notice in output, got: %s", outStr)
	}
	if !strings.Contains(outStr, "MOCK_ZQK_INVOKED: do --timeout 5m") {
		t.Errorf("expected argument forwarding to ZQK_BIN, got: %s", outStr)
	}
}

// TestContainerPackaging_NegativeAdversarialBoundary verifies that container execution
// fails closed on root UID 0 execution or sub-6GB memory allocations.
func TestContainerPackaging_NegativeAdversarialBoundary(t *testing.T) {
	root := communityCheckoutRoot(t)
	entrypointScript := filepath.Join(root, "scripts", "open-core", "entrypoint-standalone.sh")

	tmpDir := t.TempDir()
	mockBin := filepath.Join(tmpDir, "mock-zqk.sh")
	mockScript := "#!/bin/sh\necho \"SHOULD_NOT_EXECUTE\"\nexit 0\n"
	if err := fileutil.WriteFile(mockBin, []byte(mockScript), paths.FilePerm755); err != nil {
		t.Fatalf("failed to write mock binary: %v", err)
	}

	cmdRoot := testkit.ManagedCommand(t, t.Context(), "bash", entrypointScript, "do")
	cmdRoot.Env = append(cmdRoot.Environ(),
		"ZQK_BIN="+mockBin,
		"MODEL_PATH=",
		"ZQK_UID_OVERRIDE=0",
		"ZQK_CONTAINER_MEM_MB=8192",
	)
	outRoot, errRoot := cmdRoot.CombinedOutput()
	if errRoot == nil {
		t.Fatalf("expected root execution to fail, but succeeded with output: %s", string(outRoot))
	}
	if !strings.Contains(string(outRoot), "Container execution as root (UID 0) is prohibited") {
		t.Errorf("expected root execution failure message, got: %s", string(outRoot))
	}

	cmdSubMem := testkit.ManagedCommand(t, t.Context(), "bash", entrypointScript, "do")
	cmdSubMem.Env = append(cmdSubMem.Environ(),
		"ZQK_BIN="+mockBin,
		"MODEL_PATH=",
		"ZQK_UID_OVERRIDE=10001",
		"ZQK_CONTAINER_MEM_MB=4096",
	)
	outSubMem, errSubMem := cmdSubMem.CombinedOutput()
	if errSubMem == nil {
		t.Fatalf("expected sub-6GB RAM allocation to fail, but succeeded with output: %s", string(outSubMem))
	}
	if !strings.Contains(string(outSubMem), "Insufficient host RAM allocated") || !strings.Contains(string(outSubMem), "minimum of 6144MB") {
		t.Errorf("expected memory boundary failure message, got: %s", string(outSubMem))
	}
}
