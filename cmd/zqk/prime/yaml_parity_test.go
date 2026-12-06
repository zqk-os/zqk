package prime

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	primepkg "github.com/zqk-os/zqk/pkg/prime"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestPrimeCmd_YAMLOutputParity(t *testing.T) {
	tmpDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(tmpDir, "hello.go"), []byte("package main\nfunc Hello() {}\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	for _, fmtName := range []string{"yaml", "yml"} {
		t.Run(fmtName, func(t *testing.T) {
			cmd := NewPrimeCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs([]string{tmpDir, "--format", fmtName})

			if err := cmd.Execute(); err != nil {
				t.Fatalf("prime --format %s failed: %v", fmtName, err)
			}

			var parsed primepkg.PrimeResult
			if err := yaml.Unmarshal(buf.Bytes(), &parsed); err != nil {
				t.Fatalf("prime %s output is not valid YAML: %v\nraw:\n%s", fmtName, err, buf.String())
			}
			if !parsed.Success || parsed.FilesScanned < 1 {
				t.Fatalf("unexpected prime YAML result: %+v", parsed)
			}
		})
	}
}
