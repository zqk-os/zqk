package guard

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestReleaseCoverageParsePublicKeyBytes(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	got, err := parsePublicKeyBytes(pemBytes)
	if err != nil {
		t.Fatalf("parse PEM key: %v", err)
	}
	if got != PublicKeyHex(&key.PublicKey) {
		t.Fatalf("PEM key = %q, want %q", got, PublicKeyHex(&key.PublicKey))
	}

	raw := strings.Repeat("AB", 64)
	got, err = parsePublicKeyBytes([]byte("  " + raw + "\n"))
	if err != nil {
		t.Fatalf("parse hex key: %v", err)
	}
	if got != strings.ToLower(raw) {
		t.Fatalf("hex key = %q, want lowercase input", got)
	}

	badHex := strings.Repeat("ZZ", 64)
	if _, err := parsePublicKeyBytes([]byte(badHex)); err == nil || !strings.Contains(err.Error(), "unsupported public key format") {
		t.Fatalf("invalid hex error = %v", err)
	}
	if _, err := parsePublicKeyBytes([]byte("short")); err == nil {
		t.Fatal("short key should be rejected")
	}

	invalidPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("not-der")})
	if _, err := parsePublicKeyBytes(invalidPEM); err == nil {
		t.Fatal("invalid DER public key should be rejected")
	}

	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-384 key: %v", err)
	}
	der384, err := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	if err != nil {
		t.Fatalf("marshal P-384 key: %v", err)
	}
	if _, err := parsePublicKeyBytes(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der384})); err == nil {
		t.Fatal("P-384 key should be rejected")
	}

	if shortHex("abc") != "abc" {
		t.Error("short hash should be unchanged")
	}
	if shortHex("0123456789abcdef") != "0123456789ab" {
		t.Errorf("shortHex = %q", shortHex("0123456789abcdef"))
	}

	coords, ok := ecdsaPublicKeyCoordinatesHex(&key.PublicKey)
	if !ok {
		t.Fatal("P-256 coordinates should encode")
	}
	if _, err := hex.DecodeString(coords); err != nil || len(coords) != 128 {
		t.Fatalf("coordinates = %q, err=%v", coords, err)
	}
	if _, ok := ecdsaPublicKeyCoordinatesHex(nil); ok {
		t.Fatal("nil public key should not encode")
	}
}

func TestReleaseCoverageValidateCapabilityConstraints(t *testing.T) {
	valid := map[string]any{
		"nil":     nil,
		"bool":    true,
		"string":  "value",
		"int":     int(1),
		"int8":    int8(1),
		"int16":   int16(1),
		"int32":   int32(1),
		"int64":   int64(1),
		"uint":    uint(1),
		"uint8":   uint8(1),
		"uint16":  uint16(1),
		"uint32":  uint32(1),
		"uint64":  uint64(1),
		"float32": float32(1.5),
		"float64": 2.5,
		"strings": []string{"a", "b"},
		"list":    []any{"a", 1, map[string]any{"nested": true}},
		"map":     map[string]any{"inner": "ok"},
	}
	if err := validateConstraintMap(valid); err != nil {
		t.Fatalf("valid constraints rejected: %v", err)
	}

	if err := validateConstraintMap(map[string]any{" ": "x"}); err == nil || !strings.Contains(err.Error(), "key must not be empty") {
		t.Fatalf("empty key error = %v", err)
	}
	for name, value := range map[string]any{
		"nan32":     float32(math.NaN()),
		"inf32":     float32(math.Inf(1)),
		"nan64":     math.NaN(),
		"inf64":     math.Inf(-1),
		"nestednan": []any{math.NaN()},
		"mapnan":    map[string]any{"value": math.Inf(1)},
	} {
		err := validateConstraintValue(name, value)
		if err == nil || !strings.Contains(err.Error(), "non-finite") {
			t.Errorf("%s error = %v, want non-finite float", name, err)
		}
	}
	if err := validateConstraintValue("unsupported", struct{}{}); err == nil || !strings.Contains(err.Error(), "unsupported value type") {
		t.Fatalf("unsupported type error = %v", err)
	}
	if err := validateConstraintMap(map[string]any{"nested": map[string]any{"": 1}}); err == nil || !strings.Contains(err.Error(), "key must not be empty") {
		t.Fatalf("nested empty key error = %v", err)
	}
}

type stubAccountStorage struct {
	storage.ObjectStorageProvider
	objects map[string]map[string]any
	listObj []map[string]any
	readErr error
	listErr error
}

func (s *stubAccountStorage) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if obj, ok := s.objects[id]; ok {
		return obj, nil
	}
	return nil, errors.New("not found")
}

func (s *stubAccountStorage) List(_ context.Context, _ *storage.SecurityContext, _ *storage.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return &storage.QueryResult{Objects: s.listObj}, nil
}

func TestProtectedPathsFailClosedAndGlobSegments(t *testing.T) {
	ctx := context.Background()
	if _, err := LoadProtectedPaths("  "); err == nil {
		t.Fatal("empty root should fail")
	}
	if err := SaveProtectedPaths(" ", []string{"AGENTS.md"}); err == nil {
		t.Fatal("save with empty root should fail")
	}
	blockRoot := t.TempDir()
	cfgDir := filepath.Dir(ProtectedPathsConfigPath(blockRoot))
	if err := fileutil.MkdirAll(filepath.Dir(cfgDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(cfgDir, []byte("file-blocks-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveProtectedPaths(blockRoot, []string{"AGENTS.md"}); err == nil {
		t.Fatal("save into file-blocked config dir should fail")
	}

	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(ProtectedPathsConfigPath(dirRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProtectedPaths(dirRoot); err == nil {
		t.Fatal("directory at protected_paths.yaml should fail closed")
	}

	if _, err := parseProtectedPathsYAML([]byte("   \n"), "src"); err == nil {
		t.Fatal("empty YAML should fail closed")
	}
	if _, err := parseProtectedPathsYAML([]byte("version: 1\npaths: []\n"), "src"); err == nil {
		t.Fatal("empty paths YAML should fail closed")
	}
	if _, err := parseProtectedPathsYAML([]byte("version: 1\npaths:\n  - .\n  - \"  \"\n"), "src"); err == nil {
		t.Fatal("only dot/blank paths should fail closed")
	}

	if NormalizeRelPath("") != "" || NormalizeRelPath(".") != "" {
		t.Fatal("empty or dot path must normalize to empty")
	}
	if matched, _ := MatchProtectedPath(" ", []string{"AGENTS.md"}); matched {
		t.Fatal("blank relPath must not match")
	}
	if matched, _ := MatchProtectedPath("a/b/c.yaml", []string{"", ".", "a/**/c.yaml"}); !matched {
		t.Fatal("mid-pattern ** should match nested file")
	}
	if matched, _ := MatchProtectedPath("a/c.yaml", []string{"a/**/c.yaml"}); !matched {
		t.Fatal("mid-pattern ** should match zero intermediate segments")
	}
	if matched, _ := MatchProtectedPath("a/b/other.yaml", []string{"a/**/c.yaml"}); matched {
		t.Fatal("mid-pattern ** should not match non-matching suffix")
	}
	if matched, _ := MatchProtectedPath("a", []string{"a/**/b/c"}); matched {
		t.Fatal("shorter target should not match longer pattern")
	}

	if _, err := LoadProtectedPathsFromGitRef(ctx, "", "HEAD"); err == nil {
		t.Fatal("empty root git ref load should fail")
	}
	repo := initTestGitRepo(t)
	if _, err := LoadProtectedPathsFromGitRef(ctx, repo, "no-such-ref-xyz"); err == nil {
		t.Fatal("invalid git ref should fail")
	}
	defaults, err := LoadProtectedPathsFromGitRef(ctx, repo, "HEAD")
	if err != nil || len(defaults) == 0 {
		t.Fatalf("missing config at HEAD should return defaults: err=%v len=%d", err, len(defaults))
	}
	if _, err := FileSHA256(t.TempDir()); err == nil {
		t.Fatal("FileSHA256 on directory must fail")
	}
	if h, err := FileSHA256(filepath.Join(repo, "does-not-exist")); err != nil || h != AbsentFileHash {
		t.Fatalf("missing FileSHA256 = %q, err=%v", h, err)
	}
}

func TestGuardJournalFailClosedBoundaries(t *testing.T) {
	if _, err := CurrentJournalHead(" "); err == nil {
		t.Fatal("empty root CurrentJournalHead should fail")
	}
	if _, err := AppendJournalEntry(" ", "evt", "sys", nil); err == nil {
		t.Fatal("empty root AppendJournalEntry should fail")
	}
	fresh := t.TempDir()
	entries, err := ReadJournalEntries(fresh)
	if err != nil || len(entries) != 0 {
		t.Fatalf("fresh ReadJournalEntries = %v, err=%v", entries, err)
	}

	if _, err := AppendJournalEntry(fresh, "evt", "", map[string]any{"k": "v"}); err != nil {
		t.Fatalf("append valid entry: %v", err)
	}
	if _, err := AppendJournalEntry(fresh, "bad", "sys", map[string]any{"fn": func() {}}); err == nil {
		t.Fatal("unmarshalable payload should fail")
	}
	jPath := GuardJournalPath(fresh)
	raw, err := fileutil.ReadFile(jPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(jPath, append([]byte("\n  \n"), raw...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CurrentJournalHead(fresh); err != nil {
		t.Fatalf("blank lines should be ignored in head read: %v", err)
	}
	if got, err := ReadJournalEntries(fresh); err != nil || len(got) != 1 {
		t.Fatalf("ReadJournalEntries with blank lines = %d, err=%v", len(got), err)
	}

	missingHashRoot := t.TempDir()
	mp := GuardJournalPath(missingHashRoot)
	if err := fileutil.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(mp, []byte(`{"event_type":"x"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CurrentJournalHead(missingHashRoot); err == nil {
		t.Fatal("entry without entry_hash must fail")
	}
	if err := fileutil.WriteFile(mp, []byte("{corrupt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CurrentJournalHead(missingHashRoot); err == nil {
		t.Fatal("corrupt JSON in journal head must fail")
	}
	if _, err := AppendJournalEntry(missingHashRoot, "evt", "sys", nil); err == nil {
		t.Fatal("append to corrupt journal must fail")
	}
	if _, err := ReadJournalEntries(missingHashRoot); err == nil {
		t.Fatal("ReadJournalEntries on corrupt JSON must fail")
	}

	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(GuardJournalPath(dirRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := CurrentJournalHead(dirRoot); err == nil {
		t.Fatal("directory at journal path must fail head read")
	}
	if _, err := ReadJournalEntries(dirRoot); err == nil {
		t.Fatal("directory at journal path must fail entries read")
	}
	blockRoot := t.TempDir()
	streamsParent := filepath.Dir(filepath.Dir(GuardJournalPath(blockRoot)))
	if err := fileutil.MkdirAll(filepath.Dir(streamsParent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(streamsParent, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendJournalEntry(blockRoot, "evt", "sys", nil); err == nil {
		t.Fatal("blocked journal parent dir must fail")
	}
}

func TestKeysPrivateKeyFormatsAndPathResolution(t *testing.T) {
	if _, _, err := GenerateExternalKeyPair(" "); err == nil {
		t.Fatal("empty key path must fail")
	}
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := GenerateExternalKeyPair(filepath.Join(blocker, "k.pem")); err == nil {
		t.Fatal("key under file blocker must fail")
	}
	if PublicKeyHex(nil) != "" {
		t.Fatal("nil public key hex must be empty")
	}
	if _, ok := ecdsaPublicKeyCoordinatesHex(&ecdsa.PublicKey{}); ok {
		t.Fatal("uninitialized ecdsa public key should fail encoding")
	}
	if _, err := SignPayload(nil, []byte("msg")); err == nil {
		t.Fatal("nil key SignPayload must fail")
	}

	tmp := t.TempDir()
	if _, _, err := LoadPrivateKeyStrict(" "); err == nil {
		t.Fatal("empty key path LoadPrivateKeyStrict must fail")
	}
	if _, _, err := LoadPrivateKeyStrict(filepath.Join(tmp, "missing.pem")); err == nil {
		t.Fatal("missing key LoadPrivateKeyStrict must fail")
	}
	nonPEM := filepath.Join(tmp, "raw.pem")
	if err := fileutil.WriteFile(nonPEM, []byte("not-pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPrivateKeyStrict(nonPEM); err == nil {
		t.Fatal("non-PEM key must fail")
	}

	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p384DER, err := x509.MarshalECPrivateKey(p384)
	if err != nil {
		t.Fatal(err)
	}
	p384Path := filepath.Join(tmp, "p384.pem")
	if err := fileutil.WriteFile(p384Path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: p384DER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPrivateKeyStrict(p384Path); err == nil {
		t.Fatal("P-384 EC key must fail")
	}
	p384PKCS8, err := x509.MarshalPKCS8PrivateKey(p384)
	if err != nil {
		t.Fatal(err)
	}
	p384P8Path := filepath.Join(tmp, "p384_p8.pem")
	if err := fileutil.WriteFile(p384P8Path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p384PKCS8}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPrivateKeyStrict(p384P8Path); err == nil {
		t.Fatal("P-384 PKCS8 key must fail")
	}

	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p256PKCS8, err := x509.MarshalPKCS8PrivateKey(p256)
	if err != nil {
		t.Fatal(err)
	}
	p256P8Path := filepath.Join(tmp, "p256_p8.pem")
	if err := fileutil.WriteFile(p256P8Path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p256PKCS8}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, pubHex, err := LoadPrivateKeyStrict(p256P8Path); err != nil || pubHex != PublicKeyHex(&p256.PublicKey) {
		t.Fatalf("P-256 PKCS8 load = %q, err=%v", pubHex, err)
	}

	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPKCS8, err := x509.MarshalPKCS8PrivateKey(edPriv)
	if err != nil {
		t.Fatal(err)
	}
	edPath := filepath.Join(tmp, "ed25519.pem")
	if err := fileutil.WriteFile(edPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: edPKCS8}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadPrivateKeyStrict(edPath); err == nil {
		t.Fatal("Ed25519 PKCS8 key must be rejected by ECDSA loader")
	}
}

func TestKeysExternalAndEnvPathResolution(t *testing.T) {
	tmp := t.TempDir()
	keyPath := filepath.Join(tmp, "p256.pem")
	if err := EnsureExternalKeyPath("", keyPath); err != nil {
		t.Fatalf("empty project root should allow key: %v", err)
	}
	if err := EnsureExternalKeyPath(tmp, " "); err == nil {
		t.Fatal("empty key path must fail EnsureExternalKeyPath")
	}
	t.Setenv(zqkenv.ApproverKey().Name(), "~/approver-test.pem")
	t.Setenv(zqkenv.TraySigningKey().Name(), "")
	if got := ResolveApproverKeyPath(""); !strings.HasSuffix(got, "approver-test.pem") || strings.HasPrefix(got, "~/") {
		t.Fatalf("expanded approver key = %q", got)
	}
	t.Setenv(zqkenv.ApproverKey().Name(), "")
	t.Setenv(zqkenv.TraySigningKey().Name(), "/tmp/tray-signing.pem")
	if got := ResolveApproverKeyPath(""); got != "/tmp/tray-signing.pem" {
		t.Fatalf("tray signing key = %q", got)
	}
	t.Setenv(zqkenv.TraySigningKey().Name(), "")
	if got := ResolveApproverKeyPath(""); got != "" {
		t.Fatalf("expected empty resolved key, got %q", got)
	}
}

func TestKeysApproversAuthAndTrustedSources(t *testing.T) {
	ctx := context.Background()
	if err := SaveApproversConfig(" ", nil); err == nil {
		t.Fatal("SaveApproversConfig with empty root must fail")
	}
	root := t.TempDir()
	extKey := filepath.Join(t.TempDir(), "ext.priv")
	_, pubHex, err := GenerateExternalKeyPair(extKey)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv(zqkenv.ApproverKey().Name(), "")
	t.Setenv(zqkenv.TraySigningKey().Name(), "")
	if _, err := AuthenticateApprover(ctx, nil, root, ""); err == nil {
		t.Fatal("missing key must fail AuthenticateApprover")
	}
	if _, err := AuthenticateApprover(ctx, nil, root, filepath.Join(t.TempDir(), "nope.priv")); err == nil {
		t.Fatal("unreadable key must fail AuthenticateApprover")
	}

	// Empty account_id in approvers.yaml fails closed.
	if err := SaveApproversConfig(root, []ApproverBinding{{AccountID: "", Roles: []string{"approver"}, PublicKey: pubHex}}); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthenticateApprover(ctx, nil, root, extKey); err == nil {
		t.Fatal("binding with empty account_id must fail")
	}

	// Binding omitting roles resolves via CAS lookupAccountRoles.
	if err := SaveApproversConfig(root, []ApproverBinding{{AccountID: "ACC-CAS", PublicKey: pubHex}}); err != nil {
		t.Fatal(err)
	}
	store := &stubAccountStorage{
		objects: map[string]map[string]any{
			"ACC-CAS": {"id": "ACC-CAS", "role": "approver", "roles": []string{"admin"}, "role_ids": []any{"owner"}},
		},
	}
	id, err := AuthenticateApprover(ctx, store, root, extKey)
	if err != nil || id.AccountID != "ACC-CAS" {
		t.Fatalf("CAS role fallback auth = %+v, err=%v", id, err)
	}
	if roles := lookupAccountRoles(ctx, nil, "ACC-CAS"); len(roles) != 0 {
		t.Fatalf("nil store roles = %v", roles)
	}
	if roles := lookupAccountRoles(ctx, &stubAccountStorage{readErr: errors.New("boom")}, "ACC-CAS"); len(roles) != 0 {
		t.Fatalf("error store roles = %v", roles)
	}

	// Fallback step 2: key only present on CAS account object.
	casOnlyRoot := t.TempDir()
	casStore := &stubAccountStorage{
		listObj: []map[string]any{
			{"id": "ACC-OTHER", "public_key": strings.Repeat("0", 128), "role": "approver"},
			{"id": "ACC-LIST", "public_key": pubHex, "role_id": "founder"},
		},
	}
	id, err = AuthenticateApprover(ctx, casStore, casOnlyRoot, extKey)
	if err != nil || id.AccountID != "ACC-LIST" {
		t.Fatalf("CAS list auth = %+v, err=%v", id, err)
	}
	nonApproverStore := &stubAccountStorage{
		listObj: []map[string]any{{"id": "ACC-DEV", "public_key": pubHex, "roles": []string{"developer"}}},
	}
	if _, err := AuthenticateApprover(ctx, nonApproverStore, casOnlyRoot, extKey); err == nil {
		t.Fatal("non-approver CAS account must be rejected")
	}
	if _, err := AuthenticateApprover(ctx, &stubAccountStorage{}, casOnlyRoot, extKey); err == nil {
		t.Fatal("unregistered key must be rejected")
	}
}

func TestKeysDiskRoleLookupAndTrustedKeyErrors(t *testing.T) {
	ctx := context.Background()
	if roles := lookupAccountRolesFromDisk("", "ACC-1"); len(roles) != 0 {
		t.Fatalf("empty root disk lookup = %v", roles)
	}
	root := t.TempDir()
	if roles := lookupAccountRolesFromDisk(root, "ACC-MISSING"); len(roles) != 0 {
		t.Fatalf("missing accounts dir = %v", roles)
	}
	acctsDir := filepath.Join(root, paths.ProjectDataDir, paths.ProcessSubdir, "accounts")
	if err := fileutil.MkdirAll(filepath.Join(acctsDir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(acctsDir, "notes.txt"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(acctsDir, "broken.yaml"), []byte(":::["), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(acctsDir, "aliased.yaml"), []byte("id: ACC-SCAN\nroles:\n  - admin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if roles := lookupAccountRolesFromDisk(root, "ACC-SCAN"); len(roles) != 1 || roles[0] != "admin" {
		t.Fatalf("fallback scan roles = %v", roles)
	}
	if roles := lookupAccountRolesFromDisk(root, "ACC-NONE"); len(roles) != 0 {
		t.Fatalf("unmatched scan roles = %v", roles)
	}

	// Corrupt approvers.yaml fails closed.
	badRoot := t.TempDir()
	badCfg := ApproversConfigPath(badRoot)
	if err := fileutil.MkdirAll(filepath.Dir(badCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(badCfg, []byte(":::not-yaml:["), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadApproversConfig(badRoot); err == nil {
		t.Fatal("corrupt approvers.yaml must fail")
	}
	if _, err := loadLocalTrustedPublicKeys(badRoot); err == nil {
		t.Fatal("corrupt approvers.yaml must fail trusted key load")
	}
	if _, err := AuthenticateApprover(ctx, nil, badRoot, filepath.Join(t.TempDir(), "k.priv")); err == nil {
		t.Fatal("auth with corrupt approvers.yaml must fail")
	}
}

func TestKeysTrustedSourcesFailClosed(t *testing.T) {
	ctx := context.Background()
	// Auditor pub key fallback locally and from git ref.
	repo := initTestGitRepo(t)
	if _, err := loadLocalTrustedPublicKeys(repo); err == nil {
		t.Fatal("empty repo should have no trusted keys")
	}
	if _, err := loadTrustedPublicKeysFromGitRef(ctx, repo, "no-such-ref"); err == nil {
		t.Fatal("invalid git ref must fail")
	}
	if _, err := loadTrustedPublicKeysFromGitRef(ctx, repo, "HEAD"); err == nil {
		t.Fatal("HEAD without keys must fail")
	}
	audPub := strings.Repeat("ab", 64)
	audPath := filepath.Join(repo, filepath.FromSlash(AuditorPubKeyRelPath()))
	if err := fileutil.MkdirAll(filepath.Dir(audPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(audPath, []byte(audPub+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	keys, err := loadLocalTrustedPublicKeys(repo)
	if err != nil || len(keys) != 1 || keys[0] != audPub {
		t.Fatalf("local auditor.pub keys = %v, err=%v", keys, err)
	}
	runGit(t, repo, "add", AuditorPubKeyRelPath())
	runGit(t, repo, "commit", "-m", "add auditor pub")
	gitKeys, err := loadTrustedPublicKeysFromGitRef(ctx, repo, "HEAD")
	if err != nil || len(gitKeys) != 1 || gitKeys[0] != audPub {
		t.Fatalf("git auditor.pub keys = %v, err=%v", gitKeys, err)
	}
	if err := fileutil.MkdirAll(filepath.Dir(ApproversConfigPath(repo)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(ApproversConfigPath(repo), []byte(":::bad:["), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ApproversConfigRelPath())
	runGit(t, repo, "commit", "-m", "bad approvers")
	if _, err := loadTrustedPublicKeysFromGitRef(ctx, repo, "HEAD"); err == nil {
		t.Fatal("corrupt approvers.yaml in git ref must fail closed")
	}
	if err := fileutil.MkdirAll(ApproversConfigPath(t.TempDir()), 0o755); err != nil {
		t.Fatal(err)
	}
	dirCfgRoot := t.TempDir()
	if err := fileutil.MkdirAll(ApproversConfigPath(dirCfgRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadApproversConfig(dirCfgRoot); err == nil {
		t.Fatal("directory at approvers.yaml must fail")
	}
	if err := SaveApproversConfig(filepath.Join(dirCfgRoot, "approvers.yaml"), nil); err == nil {
		t.Log("nested dir succeeded as expected")
	}
}
