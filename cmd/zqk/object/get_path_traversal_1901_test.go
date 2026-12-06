package object

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestObjectGet_RejectsFilesystemPaths_Issue1901(t *testing.T) {
	projectRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir, "process"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)

	// Place a YAML file outside the project root (exact repro from issue #1901).
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "o.yaml")
	secretYAML := "id: OUT-1\nkind: goal\ntitle: SECRET_OUTSIDE_FILE\n"
	if err := fileutil.WriteFile(outsideFile, []byte(secretYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	// Also place a YAML file inside the project root outside CAS/storage.
	localFile := filepath.Join(projectRoot, "local_secret.yaml")
	if err := fileutil.WriteFile(localFile, []byte("id: LOC-1\nkind: goal\ntitle: SECRET_LOCAL_FILE\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write local file: %v", err)
	}

	relOutside, err := filepath.Rel(projectRoot, outsideFile)
	if err != nil {
		t.Fatalf("compute relative path: %v", err)
	}

	cases := []struct {
		name string
		arg  string
	}{
		{name: "absolute_outside_path", arg: outsideFile},
		{name: "relative_traversal_outside_path", arg: relOutside},
		{name: "project_relative_yaml_path", arg: "./local_secret.yaml"},
		{name: "project_filename_yaml", arg: "local_secret.yaml"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewGetCmd()
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs([]string{tc.arg})

			runErr := cmd.Execute()
			combined := stdout.String() + "\n" + stderr.String()
			if runErr == nil {
				t.Fatalf("expected object get %q to fail, but succeeded with output:\n%s", tc.arg, combined)
			}
			if strings.Contains(combined, "SECRET_OUTSIDE_FILE") || strings.Contains(combined, "SECRET_LOCAL_FILE") {
				t.Fatalf("object get %q leaked secret file contents:\n%s", tc.arg, combined)
			}
		})
	}
}
