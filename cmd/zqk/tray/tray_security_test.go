package tray

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	traypkg "github.com/zqk-os/zqk/pkg/tray"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupTestProjectWithTrayYAML(t *testing.T, entries []traypkg.Entry) string {
	t.Helper()
	tmpDir := t.TempDir()
	zqkDir := filepath.Join(tmpDir, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("failed to create .zqk dir: %v", err)
	}

	cfg := traypkg.Config{
		SchemaRef: "https://zqk.dev/schemas/tray_config.schema.json",
		Version:   1,
		Entries:   entries,
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&cfg); err != nil {
		t.Fatalf("failed to encode tray config: %v", err)
	}

	trayPath := datacell.TrayYAMLPath(tmpDir)
	if err := fileutil.WriteFile(trayPath, buf.Bytes(), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write tray.yaml: %v", err)
	}

	return tmpDir
}

func executeTrayCmd(projectRoot string, args ...string) (string, error) {
	cmd := NewTrayCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestIndirectExecutionBlocksOverrideWithoutSignature(t *testing.T) {
	entries := []traypkg.Entry{
		{
			Name:        "dangerous-override",
			Description: "Run command with override flag",
			Argv:        []string{"object", "promote", "--override", "--reason-code", "bypass reasons here"},
		},
	}
	projectRoot := setupTestProjectWithTrayYAML(t, entries)

	// Run dangerous entry without signature
	out, err := executeTrayCmd(projectRoot, "run", "dangerous-override", "--dry-run")
	if err == nil {
		t.Fatalf("expected access denied error, got success. Output:\n%s", out)
	}

	if !strings.Contains(err.Error(), "access denied") {
		t.Errorf("expected error to contain 'access denied', got: %v", err)
	}
	if !strings.Contains(err.Error(), "--override") {
		t.Errorf("expected error to mention '--override', got: %v", err)
	}
	if !strings.Contains(err.Error(), "not cryptographically signed") {
		t.Errorf("expected error to mention 'not cryptographically signed', got: %v", err)
	}
}

func TestSigningAndRunningEntry_Success(t *testing.T) {
	entries := []traypkg.Entry{
		{
			Name:        "purge-cache-cmd",
			Description: "Hard purge cache with force",
			Argv:        []string{"cache", "clear", "--force"},
		},
	}
	projectRoot := setupTestProjectWithTrayYAML(t, entries)

	// First verify running without sign fails
	_, err := executeTrayCmd(projectRoot, "run", "purge-cache-cmd", "--dry-run")
	if err == nil {
		t.Fatal("expected failure before signing, got success")
	}

	// Sign the entry
	signOut, err := executeTrayCmd(projectRoot, "sign", "purge-cache-cmd")
	if err != nil {
		t.Fatalf("tray sign failed: %v\nOutput: %s", err, signOut)
	}

	if !strings.Contains(signOut, "signed") {
		t.Errorf("expected sign output to contain 'signed', got: %s", signOut)
	}

	// Verify tray.yaml now has signature and signed_by
	loadedEntries, err := traypkg.Load(projectRoot)
	if err != nil {
		t.Fatalf("failed to load tray manifest: %v", err)
	}
	e := traypkg.Find(loadedEntries, "purge-cache-cmd")
	if e == nil {
		t.Fatal("entry purge-cache-cmd not found after signing")
	}
	if e.Signature == "" {
		t.Fatal("entry signature is empty after signing")
	}
	if e.SignedBy == "" {
		t.Fatal("entry signed_by is empty after signing")
	}

	// Running with dry-run should now succeed
	runOut, err := executeTrayCmd(projectRoot, "run", "purge-cache-cmd", "--dry-run")
	if err != nil {
		t.Fatalf("tray run failed for signed entry: %v\nOutput: %s", err, runOut)
	}

	if !strings.Contains(runOut, "dry_run: true") {
		t.Errorf("expected dry_run output, got: %s", runOut)
	}
}

func TestModifyingSignedEntry_FailsClosed(t *testing.T) {
	entries := []traypkg.Entry{
		{
			Name:        "secure-cmd",
			Description: "Secure command",
			Argv:        []string{"cache", "clear", "--force"},
		},
	}
	projectRoot := setupTestProjectWithTrayYAML(t, entries)

	// Sign the entry
	_, err := executeTrayCmd(projectRoot, "sign", "secure-cmd")
	if err != nil {
		t.Fatalf("tray sign failed: %v", err)
	}

	// Now tamper with the entry in .zqk/tray.yaml (change argv from cache clear to object delete)
	trayPath := datacell.TrayYAMLPath(projectRoot)
	data, err := fileutil.ReadFile(trayPath)
	if err != nil {
		t.Fatalf("read %s: %v", trayPath, err)
	}

	var cfg traypkg.Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("unmarshal %s: %v", trayPath, err)
	}

	// Tamper argv while keeping original signature
	cfg.Entries[0].Argv = []string{"object", "delete", "policy", "--all", "--force"}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&cfg); err != nil {
		t.Fatalf("encode tampered config: %v", err)
	}
	if err := fileutil.WriteFile(trayPath, buf.Bytes(), paths.FilePerm644); err != nil {
		t.Fatalf("write tampered %s: %v", trayPath, err)
	}

	// Run tampered entry; must fail closed!
	runOut, err := executeTrayCmd(projectRoot, "run", "secure-cmd", "--dry-run")
	if err == nil {
		t.Fatalf("expected verification failure for tampered entry, got success. Output:\n%s", runOut)
	}

	if !strings.Contains(err.Error(), "signature verification failed") {
		t.Errorf("expected error to contain 'signature verification failed', got: %v", err)
	}
}

func TestAppendedPrivilegedArguments_Rejected(t *testing.T) {
	entries := []traypkg.Entry{
		{
			Name:        "safe-cmd",
			Description: "Safe command without privileged flags",
			Argv:        []string{"workflow", "whats-next"},
		},
	}
	projectRoot := setupTestProjectWithTrayYAML(t, entries)

	// Appending a restricted flag at runtime must fail closed
	_, err := executeTrayCmd(projectRoot, "run", "safe-cmd", "--", "--force")
	if err == nil {
		t.Fatal("expected access denied error when appending --force to safe command, got success")
	}
	if !strings.Contains(err.Error(), "access denied") {
		t.Errorf("expected access denied error, got: %v", err)
	}
}

func TestDefaultEntry_PrivilegedAppendedArgument_Rejected(t *testing.T) {
	tmpDir := t.TempDir()
	// Run default embedded entry "whats-next" with smuggled restricted argument
	_, err := executeTrayCmd(tmpDir, "run", "whats-next", "--", "--override")
	if err == nil {
		t.Fatal("expected access denied error when appending --override to default entry, got success")
	}
	if !strings.Contains(err.Error(), "access denied") {
		t.Errorf("expected access denied error, got: %v", err)
	}
}

func TestAuditorPublicKey_VerificationWithoutPrivateKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	entries := []traypkg.Entry{
		{
			Name:        "purge-cmd",
			Description: "Purge cache with force",
			Argv:        []string{"cache", "clear", "--force"},
		},
	}
	projectRoot := setupTestProjectWithTrayYAML(t, entries)

	// Sign the entry (generates auditor.priv and auditor.pub)
	signOut, err := executeTrayCmd(projectRoot, "sign", "purge-cmd")
	if err != nil {
		t.Fatalf("tray sign failed: %v\nOutput: %s", err, signOut)
	}

	privPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.priv")
	pubPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")

	if !fileutil.Exists(pubPath) {
		t.Fatalf("expected auditor.pub to be generated alongside private key, but missing")
	}

	// Delete private key completely
	if err := fileutil.Remove(privPath); err != nil {
		t.Fatalf("failed to remove auditor.priv: %v", err)
	}

	// Verification must succeed using ONLY auditor.pub!
	runOut, err := executeTrayCmd(projectRoot, "run", "purge-cmd", "--dry-run")
	if err != nil {
		t.Fatalf("tray run failed when only auditor.pub is present: %v\nOutput: %s", err, runOut)
	}
	if !strings.Contains(runOut, "dry_run: true") {
		t.Errorf("expected dry_run output, got: %s", runOut)
	}

	// Ensure private key was NOT recreated
	if fileutil.Exists(privPath) {
		t.Errorf("auditor.priv was recreated during verification! Verification must never create private keys.")
	}
}

func TestSplitVerbPrivilegeEscalation_Rejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cases := []struct {
		name          string
		entryName     string
		baseArgv      []string
		appendedArgs  []string
		signed        bool
		expectedToken string
	}{
		{
			name:          "unsigned system plus shutdown",
			entryName:     "sys-base",
			baseArgv:      []string{"system"},
			appendedArgs:  []string{"shutdown"},
			signed:        false,
			expectedToken: "system shutdown",
		},
		{
			name:          "signed system plus shutdown",
			entryName:     "sys-signed",
			baseArgv:      []string{"system"},
			appendedArgs:  []string{"shutdown"},
			signed:        true,
			expectedToken: "system shutdown",
		},
		{
			name:          "signed system plus purge",
			entryName:     "sys-purge-signed",
			baseArgv:      []string{"system"},
			appendedArgs:  []string{"purge"},
			signed:        true,
			expectedToken: "system purge",
		},
		{
			name:          "signed io plus reap",
			entryName:     "io-signed",
			baseArgv:      []string{"io"},
			appendedArgs:  []string{"reap"},
			signed:        true,
			expectedToken: "io reap",
		},
		{
			name:          "unsigned object plus delete",
			entryName:     "obj-base",
			baseArgv:      []string{"object"},
			appendedArgs:  []string{"delete", "OBJ-1"},
			signed:        false,
			expectedToken: "object delete",
		},
		{
			name:          "signed object plus delete",
			entryName:     "obj-signed",
			baseArgv:      []string{"object"},
			appendedArgs:  []string{"delete", "OBJ-1"},
			signed:        true,
			expectedToken: "object delete",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries := []traypkg.Entry{
				{
					Name:        tc.entryName,
					Description: "Split-verb base entry",
					Argv:        tc.baseArgv,
				},
			}
			projectRoot := setupTestProjectWithTrayYAML(t, entries)

			if tc.signed {
				signOut, err := executeTrayCmd(projectRoot, "sign", tc.entryName)
				if err != nil {
					t.Fatalf("tray sign failed: %v\nOutput: %s", err, signOut)
				}
			}

			runArgs := append([]string{"run", tc.entryName, "--dry-run", "--"}, tc.appendedArgs...)
			out, err := executeTrayCmd(projectRoot, runArgs...)
			if err == nil {
				t.Fatalf("expected split-verb escalation to be rejected, got success. Output:\n%s", out)
			}
			if !strings.Contains(err.Error(), "access denied: appended arguments escalate tray entry") {
				t.Errorf("expected split-verb escalation error, got: %v", err)
			}
			if !strings.Contains(err.Error(), tc.expectedToken) {
				t.Errorf("expected error to mention %q, got: %v", tc.expectedToken, err)
			}
		})
	}
}

func TestSignedPrivilegedEntry_AppendedArgsRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	entries := []traypkg.Entry{
		{
			Name:        "signed-purge",
			Description: "Signed privileged command",
			Argv:        []string{"cache", "clear", "--force"},
		},
	}
	projectRoot := setupTestProjectWithTrayYAML(t, entries)

	if signOut, err := executeTrayCmd(projectRoot, "sign", "signed-purge"); err != nil {
		t.Fatalf("tray sign failed: %v\nOutput: %s", err, signOut)
	}

	// Exact signed argv succeeds.
	if out, err := executeTrayCmd(projectRoot, "run", "signed-purge", "--dry-run"); err != nil {
		t.Fatalf("expected exact signed entry to succeed, got: %v\nOutput: %s", err, out)
	}

	// Appending unsigned runtime arguments to a signed privileged entry must fail closed.
	out, err := executeTrayCmd(projectRoot, "run", "signed-purge", "--dry-run", "--", "--verbose")
	if err == nil {
		t.Fatalf("expected appended args on signed privileged entry to fail closed, got success. Output:\n%s", out)
	}
	if !strings.Contains(err.Error(), "access denied: appended arguments are not permitted on privileged tray entry") {
		t.Errorf("expected appended args rejection on privileged entry, got: %v", err)
	}
}
