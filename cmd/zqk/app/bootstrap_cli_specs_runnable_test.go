package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/appledouble"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func isCommandUnderAdminGroup(cmd *cobra.Command) bool {
	for cur := cmd; cur != nil; cur = cur.Parent() {
		if cur.GroupID == "admin" {
			return true
		}
	}
	return false
}

func specArchivePathToCommandTokens(archivePath string) ([]string, bool) {
	norm := strings.TrimPrefix(filepath.Clean(filepath.ToSlash(archivePath)), "./")
	rest, ok := strings.CutPrefix(norm, "cli_specs/")
	if !ok {
		return nil, false
	}
	if strings.HasPrefix(rest, "_schemas/") || strings.HasPrefix(rest, "schemas/") || strings.HasPrefix(rest, "templates/") {
		return nil, false
	}
	if !strings.HasSuffix(rest, "_command.yaml") {
		return nil, false
	}
	trimmed := strings.TrimSuffix(rest, "_command.yaml")
	parts := strings.Split(trimmed, "/")
	tokens := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		tokens = append(tokens, strings.ReplaceAll(p, "_", "-"))
	}
	if len(tokens) == 0 {
		return nil, false
	}
	return tokens, true
}

func resolvesToPublicCommand(root *cobra.Command, tokens []string) bool {
	if root == nil || len(tokens) == 0 {
		return false
	}
	cmd, remaining, err := root.Find(tokens)
	if err != nil || cmd == nil || cmd == root || len(remaining) > 0 {
		return false
	}
	return !isCommandUnderAdminGroup(cmd)
}

func findGhostCLISpecs(root *cobra.Command, archivePaths []string) ([]string, int) {
	var ghosts []string
	checked := 0
	for _, archivePath := range archivePaths {
		tokens, ok := specArchivePathToCommandTokens(archivePath)
		if !ok {
			continue
		}
		checked++
		if !resolvesToPublicCommand(root, tokens) {
			ghosts = append(ghosts, archivePath+" -> ["+strings.Join(tokens, " ")+"]")
		}
	}
	return ghosts, checked
}

func readBootstrapArchiveSpecPaths(t *testing.T) []string {
	t.Helper()
	cwd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	projectRoot := filepath.Clean(filepath.Join(cwd, "../../.."))
	archiveFile := filepath.Join(projectRoot, "pkg", "bootstrap", "archive", "bootstrap.tar.gz")
	raw, err := fileutil.ReadFile(archiveFile)
	if err != nil {
		t.Fatalf("read %s: %v", archiveFile, err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("open gzip reader: %v", err)
	}
	defer func() {
		if closeErr := zr.Close(); closeErr != nil {
			t.Errorf("close gzip reader: %v", closeErr)
		}
	}()

	tr := tar.NewReader(zr)
	var specs []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar header: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(filepath.Clean(filepath.ToSlash(hdr.Name)), "./")
		if appledouble.SkipPathInTreeWalk(name) {
			continue
		}
		specs = append(specs, name)
	}
	slices.Sort(specs)
	return specs
}

func TestBootstrapShippedCLISpecsResolveToPublicCommands(t *testing.T) {
	root := NewRootCommand()
	paths := readBootstrapArchiveSpecPaths(t)

	ghosts, checked := findGhostCLISpecs(root, paths)
	if checked == 0 {
		t.Fatal("expected non-zero shipped CLI command specs in bootstrap.tar.gz")
	}
	t.Logf("checked %d shipped CLI command specs in bootstrap.tar.gz", checked)
	if len(ghosts) > 0 {
		t.Fatalf("found %d ghost/non-public CLI specs in bootstrap.tar.gz:\n%s", len(ghosts), strings.Join(ghosts, "\n"))
	}

	t.Run("negative_fake_ghost_spec_detected_fail_closed", func(t *testing.T) {
		fakePaths := []string{
			"cli_specs/object/park_command.yaml",
			"cli_specs/system/validate/no_such_thing_command.yaml",
			"cli_specs/healthchk/list_command.yaml",
			"cli_specs/ghost/fake_command.yaml",
		}
		fakeGhosts, fakeChecked := findGhostCLISpecs(root, fakePaths)
		if fakeChecked != len(fakePaths) {
			t.Fatalf("checked %d fake specs, want %d", fakeChecked, len(fakePaths))
		}
		if len(fakeGhosts) != 3 {
			t.Fatalf("expected 3 ghost specs (excluding valid object/park), got %d: %v", len(fakeGhosts), fakeGhosts)
		}
	})
}
