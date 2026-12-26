package guard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/precommit"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testrunner"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	attestationsDirName = "attestations"
	disparitiesDirName  = "disparities"
	overridesDirName    = "overrides"
	latestAttestFile    = "latest_attestation"
	spentNoncesFile     = "spent_nonces.json"

	// PreCommitCategoryAttestation is the pre-commit category name for change attestation.
	PreCommitCategoryAttestation = "attestation"

	defaultDisparityExpiry = 15 * time.Minute
	nonceRandomBytes       = 32
)

// IdentityRecord captures the session and account identity bound to an attestation or disparity.
type IdentityRecord struct {
	AccountID  string `json:"account_id"`
	SessionID  string `json:"session_id"`
	AgentID    string `json:"agent_id,omitempty"`
	PersonaRef string `json:"persona_ref,omitempty"`
}

// TestEvidence captures the execution outcome and evidence hash of a required test_case.
type TestEvidence struct {
	TestCaseID   string `json:"test_case_id"`
	Status       string `json:"status"`
	EvidenceHash string `json:"evidence_hash"`
	RunAt        string `json:"run_at"`
}

// AttestationAmendment records an override-authorized amendment to an attestation.
type AttestationAmendment struct {
	DisparityID   string   `json:"disparity_id"`
	ApprovedBy    string   `json:"approved_by"`
	ApprovedAt    string   `json:"approved_at"`
	OriginalFiles []string `json:"original_files"`
	AddedFiles    []string `json:"added_files,omitempty"`
	RemovedFiles  []string `json:"removed_files,omitempty"`
	Nonce         string   `json:"nonce"`
}

// Attestation records the declared set of changed files for a session along with identity
// and any required test_case validation evidence.
type Attestation struct {
	ID           string                 `json:"id"`
	Files        []string               `json:"files"`
	FileHashes   map[string]string      `json:"file_hashes"`
	Reason       string                 `json:"reason"`
	Identity     IdentityRecord         `json:"identity"`
	CreatedAt    string                 `json:"created_at"`
	TestResults  []TestEvidence         `json:"test_results,omitempty"`
	EvidenceHash string                 `json:"evidence_hash,omitempty"`
	Amendments   []AttestationAmendment `json:"amendments,omitempty"`
}

// DisparityRequest binds the exact differences between an attestation and actual staged/committed
// files, together with before/after hashes, journal head, requester identity, nonce, and expiry.
type DisparityRequest struct {
	ID            string            `json:"id"`
	AttestationID string            `json:"attestation_id"`
	JournalHead   string            `json:"journal_head"`
	Requester     IdentityRecord    `json:"requester"`
	DeclaredFiles []string          `json:"declared_files"`
	ActualFiles   []string          `json:"actual_files"`
	AddedFiles    []string          `json:"added_files,omitempty"`
	MissingFiles  []string          `json:"missing_files,omitempty"`
	BeforeHashes  map[string]string `json:"before_hashes"`
	AfterHashes   map[string]string `json:"after_hashes"`
	Nonce         string            `json:"nonce"`
	ExpiresAt     string            `json:"expires_at"`
	CreatedAt     string            `json:"created_at"`
	Reason        string            `json:"reason,omitempty"`
}

// SignedOverrideToken is produced by `zqk gate approve` using an external approver key.
type SignedOverrideToken struct {
	DisparityID       string           `json:"disparity_id"`
	Disparity         DisparityRequest `json:"disparity"`
	ApproverAccountID string           `json:"approver_account_id"`
	ApproverPublicKey string           `json:"approver_public_key"`
	ApprovedAt        string           `json:"approved_at"`
	Signature         string           `json:"signature"`
}

type overrideSignablePayload struct {
	DisparityID       string           `json:"disparity_id"`
	Disparity         DisparityRequest `json:"disparity"`
	ApproverAccountID string           `json:"approver_account_id"`
	ApprovedAt        string           `json:"approved_at"`
}

// TestCaseRunner executes a test_case ID and returns its evidence.
type TestCaseRunner func(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, testCaseID string) (TestEvidence, error)

// RecordAttestationRequest configures `zqk attest record`.
type RecordAttestationRequest struct {
	Files      []string
	Reason     string
	Identity   IdentityRecord
	TestRunner TestCaseRunner
	Now        time.Time
}

// CreateDisparityInput configures `zqk attest disparity`.
type CreateDisparityInput struct {
	AttestationID string
	Staged        bool
	Range         string
	ActualFiles   []string
	Reason        string
	ExpiresIn     time.Duration
	Now           time.Time
}

// VerifyAttestationRequest configures `zqk attest verify`.
type VerifyAttestationRequest struct {
	AttestationID     string
	Staged            bool
	Range             string
	ActualFiles       []string
	PubKeyRef         string
	ProtectedPathsRef string
	OverridePath      string
	WritePreCommit    bool
	Now               time.Time
}

// VerifyAttestationResult reports the outcome of `zqk attest verify`.
type VerifyAttestationResult struct {
	Valid             bool     `json:"valid"`
	AttestationID     string   `json:"attestation_id,omitempty"`
	DeclaredFiles     []string `json:"declared_files,omitempty"`
	ActualFiles       []string `json:"actual_files,omitempty"`
	UnattestedFiles   []string `json:"unattested_files,omitempty"`
	MissingFiles      []string `json:"missing_files,omitempty"`
	AmendedByOverride bool     `json:"amended_by_override,omitempty"`
	OverrideID        string   `json:"override_id,omitempty"`
	Reason            string   `json:"reason,omitempty"`
	Remediation       []string `json:"remediation,omitempty"`
}

func attestationsDir(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), attestationsDirName)
}

func disparitiesDir(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), disparitiesDirName)
}

func overridesDir(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), overridesDirName)
}

func attestationFilePath(projectRoot, id string) string {
	return filepath.Join(attestationsDir(projectRoot), id+".json")
}

// DisparityFilePath returns the on-disk path for a disparity request JSON file.
func DisparityFilePath(projectRoot, id string) string {
	return filepath.Join(disparitiesDir(projectRoot), id+".json")
}

// OverrideFilePath returns the on-disk path for a signed override token JSON file.
func OverrideFilePath(projectRoot, disparityID string) string {
	return filepath.Join(overridesDir(projectRoot), disparityID+".json")
}

func spentNoncesPath(projectRoot string) string {
	return filepath.Join(GuardDir(projectRoot), spentNoncesFile)
}

func defaultTestCaseRunner(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot, testCaseID string) (TestEvidence, error) {
	if sp == nil {
		return TestEvidence{
			TestCaseID: testCaseID,
			Status:     "error",
			RunAt:      zqktime.NowRFC3339UTC(),
		}, errfmt.Errorf("storage provider unavailable to run required test_case %s", testCaseID)
	}
	res, err := testrunner.RunTestCase(ctx, sp, projectRoot, testCaseID, testrunner.RunOptions{NoBatch: true})
	if err != nil {
		return TestEvidence{
			TestCaseID: testCaseID,
			Status:     "error",
			RunAt:      zqktime.NowRFC3339UTC(),
		}, err
	}
	raw, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return TestEvidence{
			TestCaseID: testCaseID,
			Status:     "error",
			RunAt:      zqktime.NowRFC3339UTC(),
		}, errfmt.Newf("marshal test evidence for %s", testCaseID).Wrap(marshalErr)
	}
	sum := sha256.Sum256(raw)
	status := "failed"
	if res != nil && strings.EqualFold(res.Status, "passed") {
		status = "passed"
	}
	return TestEvidence{
		TestCaseID:   testCaseID,
		Status:       status,
		EvidenceHash: hex.EncodeToString(sum[:]),
		RunAt:        zqktime.NowRFC3339UTC(),
	}, nil
}

func filterProtectedFiles(files, protectedPatterns []string) []string {
	var protectedFiles []string
	for _, f := range files {
		if matched, pat := MatchProtectedPath(f, protectedPatterns); matched && pat != emptyValue {
			protectedFiles = append(protectedFiles, f)
		}
	}
	return protectedFiles
}

func runAttestationProtectedTests(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	projectRoot string,
	protectedInAttest []string,
	req RecordAttestationRequest,
) ([]TestEvidence, string, error) {
	if len(protectedInAttest) == 0 {
		return nil, emptyValue, nil
	}
	requiredTests, reqErr := FindRequiredTestsForPaths(projectRoot, protectedInAttest, req.Identity.AccountID, req.Identity.SessionID)
	if reqErr != nil {
		return nil, emptyValue, errfmt.Newf("fail-closed: cannot inspect grant test requirements").Wrap(reqErr)
	}
	if len(requiredTests) == 0 {
		return nil, emptyValue, nil
	}
	runner := req.TestRunner
	if runner == nil {
		runner = defaultTestCaseRunner
	}
	var testResults []TestEvidence
	var failed []string
	for _, tcID := range requiredTests {
		ev, runErr := runner(ctx, sp, projectRoot, tcID)
		if runErr != nil {
			ev.TestCaseID = tcID
			if ev.Status == emptyValue {
				ev.Status = "error"
			}
			testResults = append(testResults, ev)
			failed = append(failed, fmt.Sprintf("%s (%v)", tcID, runErr))
			continue
		}
		testResults = append(testResults, ev)
		if !strings.EqualFold(ev.Status, "passed") {
			failed = append(failed, fmt.Sprintf("%s (status=%s)", tcID, ev.Status))
		}
	}
	if len(failed) > 0 {
		return nil, emptyValue, errfmt.Errorf("protected-path attestation rejected: required test_case(s) failed: %s (pass all required tests or obtain a signed override)", strings.Join(failed, ", "))
	}
	rawEvidence, marshalErr := json.Marshal(testResults)
	if marshalErr != nil {
		return nil, emptyValue, errfmt.Newf("marshal attestation test evidence").Wrap(marshalErr)
	}
	sum := sha256.Sum256(rawEvidence)
	return testResults, hex.EncodeToString(sum[:]), nil
}

func hashAttestedFiles(projectRoot string, files []string) (map[string]string, error) {
	fileHashes := make(map[string]string, len(files))
	for _, f := range files {
		h, hashErr := FileSHA256(filepath.Join(projectRoot, filepath.FromSlash(f)))
		if hashErr != nil {
			return nil, errfmt.Newf("hash attested file %s", f).Wrap(hashErr)
		}
		fileHashes[f] = h
	}
	return fileHashes, nil
}

// RecordAttestation creates and persists a change attestation, enforcing any required test_case
// objects declared on grants covering protected paths.
func RecordAttestation(ctx context.Context, sp storage.ObjectStorageProvider, projectRoot string, req RecordAttestationRequest) (*Attestation, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	if len(req.Files) == 0 {
		return nil, errfmt.Errorf("at least one --files entry is required")
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == emptyValue {
		return nil, errfmt.Errorf("--reason is required")
	}

	normFiles := normalizeAndSortPaths(req.Files)
	if len(normFiles) == 0 {
		return nil, errfmt.Errorf("no valid file paths provided")
	}

	protectedPatterns, err := LoadProtectedPaths(projectRoot)
	if err != nil {
		return nil, errfmt.Newf("fail-closed: cannot load protected paths").Wrap(err)
	}

	protectedInAttest := filterProtectedFiles(normFiles, protectedPatterns)

	// Capability 6: run required test_case IDs declared on grants covering protected paths.
	testResults, aggregateEvidenceHash, err := runAttestationProtectedTests(ctx, sp, projectRoot, protectedInAttest, req)
	if err != nil {
		return nil, err
	}

	fileHashes, err := hashAttestedFiles(projectRoot, normFiles)
	if err != nil {
		return nil, err
	}

	attestID, err := generateGuardID("ATT")
	if err != nil {
		return nil, err
	}
	now := guardTimeOrNow(req.Now)

	att := &Attestation{
		ID:           attestID,
		Files:        normFiles,
		FileHashes:   fileHashes,
		Reason:       reason,
		Identity:     req.Identity,
		CreatedAt:    now.UTC().Format(time.RFC3339),
		TestResults:  testResults,
		EvidenceHash: aggregateEvidenceHash,
	}

	if err := saveAttestation(projectRoot, att, true); err != nil {
		return nil, err
	}

	if _, jErr := AppendJournalEntry(projectRoot, "attest_record", req.Identity.AccountID, map[string]any{
		"attestation_id": att.ID,
		"files":          att.Files,
		"session_id":     att.Identity.SessionID,
		"reason":         att.Reason,
		"evidence_hash":  att.EvidenceHash,
	}); jErr != nil {
		return nil, errfmt.Newf("journal attestation").Wrap(jErr)
	}

	return att, nil
}

func saveAttestation(projectRoot string, att *Attestation, updateLatest bool) error {
	dir := attestationsDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create attestations dir").Wrap(err)
	}
	data, err := json.MarshalIndent(att, emptyValue, "  ")
	if err != nil {
		return errfmt.Newf("marshal attestation %s", att.ID).Wrap(err)
	}
	if err := fileutil.WriteFileAtomic(attestationFilePath(projectRoot, att.ID), data, paths.FilePerm600); err != nil {
		return err
	}
	if updateLatest {
		latestPath := filepath.Join(GuardDir(projectRoot), latestAttestFile)
		if err := fileutil.WriteFileAtomic(latestPath, []byte(att.ID+"\n"), paths.FilePerm600); err != nil {
			return err
		}
	}
	return nil
}

// LoadAttestation loads an attestation by ID, or the latest attestation if id is empty.
func LoadAttestation(projectRoot, id string) (*Attestation, error) {
	targetID := strings.TrimSpace(id)
	if targetID == emptyValue {
		latestPath := filepath.Join(GuardDir(projectRoot), latestAttestFile)
		data, err := fileutil.ReadFile(latestPath)
		if err != nil {
			return nil, errfmt.Newf("no attestation recorded (read %s)", latestPath).Wrap(err)
		}
		targetID = strings.TrimSpace(string(data))
		if targetID == emptyValue {
			return nil, errfmt.Errorf("latest attestation pointer is empty")
		}
	}
	data, err := fileutil.ReadFile(attestationFilePath(projectRoot, targetID))
	if err != nil {
		return nil, errfmt.Newf("load attestation %s", targetID).Wrap(err)
	}
	var att Attestation
	if err := json.Unmarshal(data, &att); err != nil {
		return nil, errfmt.Newf("parse attestation %s", targetID).Wrap(err)
	}
	return &att, nil
}

func gitDiffNameOnlyArgs(projectRoot string, staged bool, commitRange string) ([]string, error) {
	args := []string{"-C", projectRoot, "diff", "--name-only"}
	if trimmed := strings.TrimSpace(commitRange); trimmed != emptyValue {
		return append(args, trimmed), nil
	}
	if staged {
		return append(args, "--cached"), nil
	}
	return nil, errfmt.Errorf("specify either --staged or --range <a>..<b>")
}

// ResolveGitChangedFiles returns the normalized sorted list of changed files from either
// staged changes (`--staged`) or a commit range (`--range <a>..<b>`).
func ResolveGitChangedFiles(ctx context.Context, projectRoot string, staged bool, commitRange string) ([]string, error) {
	args, err := gitDiffNameOnlyArgs(projectRoot, staged, commitRange)
	if err != nil {
		return nil, err
	}
	cmd := execwrap.CommandContext(ctx, "git", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, errfmt.Errorf("git %s failed: %s", strings.Join(args[2:], " "), strings.TrimSpace(string(out)))
	}
	var raw []string
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != emptyValue {
			raw = append(raw, trimmed)
		}
	}
	return normalizeAndSortPaths(raw), nil
}

// CreateDisparityRequest generates a disparity request binding exact differing paths,
// before/after hashes, attestation ID, current journal head, requester identity,
// cryptographic nonce (crypto/rand), and expiry.
func CreateDisparityRequest(ctx context.Context, projectRoot string, in CreateDisparityInput) (*DisparityRequest, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	att, err := LoadAttestation(projectRoot, in.AttestationID)
	if err != nil {
		return nil, err
	}

	var actualFiles []string
	if len(in.ActualFiles) > 0 {
		actualFiles = normalizeAndSortPaths(in.ActualFiles)
	} else {
		actualFiles, err = ResolveGitChangedFiles(ctx, projectRoot, in.Staged, in.Range)
		if err != nil {
			return nil, err
		}
	}

	declaredFiles := normalizeAndSortPaths(att.Files)
	added, missing := diffPathSets(declaredFiles, actualFiles)
	if len(added) == 0 && len(missing) == 0 {
		return nil, errfmt.Errorf("no disparity between attestation %s and actual files", att.ID)
	}

	journalHead, err := CurrentJournalHead(projectRoot)
	if err != nil {
		return nil, err
	}

	beforeHashes := make(map[string]string)
	afterHashes := make(map[string]string)
	differing := append(append([]string(nil), added...), missing...)
	sort.Strings(differing)
	for _, f := range differing {
		if h, ok := att.FileHashes[f]; ok && h != emptyValue {
			beforeHashes[f] = h
		} else {
			beforeHashes[f] = AbsentFileHash
		}
		afterH, hErr := FileSHA256(filepath.Join(projectRoot, filepath.FromSlash(f)))
		if hErr != nil {
			return nil, errfmt.Newf("hash differing file %s", f).Wrap(hErr)
		}
		afterHashes[f] = afterH
	}

	nonceBytes := make([]byte, nonceRandomBytes)
	if _, err := rand.Read(nonceBytes); err != nil {
		return nil, errfmt.Newf("generate disparity nonce").Wrap(err)
	}

	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	expiresIn := in.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = defaultDisparityExpiry
	}

	dispID, err := generateGuardID("DSP")
	if err != nil {
		return nil, err
	}

	disp := &DisparityRequest{
		ID:            dispID,
		AttestationID: att.ID,
		JournalHead:   journalHead,
		Requester:     att.Identity,
		DeclaredFiles: declaredFiles,
		ActualFiles:   actualFiles,
		AddedFiles:    added,
		MissingFiles:  missing,
		BeforeHashes:  beforeHashes,
		AfterHashes:   afterHashes,
		Nonce:         hex.EncodeToString(nonceBytes),
		ExpiresAt:     now.Add(expiresIn).UTC().Format(time.RFC3339),
		CreatedAt:     now.UTC().Format(time.RFC3339),
		Reason:        strings.TrimSpace(in.Reason),
	}

	dir := disparitiesDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return nil, errfmt.Newf("create disparities dir").Wrap(err)
	}
	data, err := json.MarshalIndent(disp, emptyValue, "  ")
	if err != nil {
		return nil, errfmt.Newf("marshal disparity %s", disp.ID).Wrap(err)
	}
	if err := fileutil.WriteFileAtomic(DisparityFilePath(projectRoot, disp.ID), data, paths.FilePerm600); err != nil {
		return nil, err
	}
	return disp, nil
}

// LoadDisparityRequest loads a disparity request by ID.
func LoadDisparityRequest(projectRoot, disparityID string) (*DisparityRequest, error) {
	data, err := fileutil.ReadFile(DisparityFilePath(projectRoot, strings.TrimSpace(disparityID)))
	if err != nil {
		return nil, errfmt.Newf("load disparity %s", disparityID).Wrap(err)
	}
	var disp DisparityRequest
	if err := json.Unmarshal(data, &disp); err != nil {
		return nil, errfmt.Newf("parse disparity %s", disparityID).Wrap(err)
	}
	return &disp, nil
}

func (t *SignedOverrideToken) signableBytes() ([]byte, error) {
	payload := overrideSignablePayload{
		DisparityID:       t.DisparityID,
		Disparity:         t.Disparity,
		ApproverAccountID: t.ApproverAccountID,
		ApprovedAt:        t.ApprovedAt,
	}
	return json.Marshal(payload)
}

// ApproveDisparity authenticates the approver via an external key bound to an approver-role
// account, signs the disparity request, and writes the SignedOverrideToken.
func ApproveDisparity(ctx context.Context, store storage.ObjectStorageProvider, projectRoot, disparityID, keyPath string) (*SignedOverrideToken, error) {
	approver, err := AuthenticateApprover(ctx, store, projectRoot, keyPath)
	if err != nil {
		return nil, err
	}
	disp, err := LoadDisparityRequest(projectRoot, disparityID)
	if err != nil {
		return nil, err
	}
	token := &SignedOverrideToken{
		DisparityID:       disp.ID,
		Disparity:         *disp,
		ApproverAccountID: approver.AccountID,
		ApproverPublicKey: approver.PublicKey,
		ApprovedAt:        zqktime.NowRFC3339UTC(),
	}
	signable, err := token.signableBytes()
	if err != nil {
		return nil, errfmt.Newf("serialize override token").Wrap(err)
	}
	sig, err := SignPayload(approver.PrivateKey, signable)
	if err != nil {
		return nil, errfmt.Newf("sign override token").Wrap(err)
	}
	token.Signature = sig

	dir := overridesDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return nil, errfmt.Newf("create overrides dir").Wrap(err)
	}
	data, err := json.MarshalIndent(token, emptyValue, "  ")
	if err != nil {
		return nil, errfmt.Newf("marshal override token").Wrap(err)
	}
	if err := fileutil.WriteFileAtomic(OverrideFilePath(projectRoot, disp.ID), data, paths.FilePerm600); err != nil {
		return nil, err
	}
	return token, nil
}

func finalizeAttestationVerification(
	projectRoot string,
	writePreCommit bool,
	res *VerifyAttestationResult,
	err error,
) (*VerifyAttestationResult, error) {
	if writePreCommit {
		if writeErr := WritePreCommitAttestationResult(projectRoot, res); writeErr != nil {
			logging.LogSwallowedError(writeErr)
		}
	}
	return res, err
}

func verifyAttestationDisparity(
	ctx context.Context,
	projectRoot string,
	req VerifyAttestationRequest,
	att *Attestation,
	declaredFiles, actualFiles, unattested, missing []string,
	now time.Time,
) (*VerifyAttestationResult, error) {
	token, tokErr := loadOverrideToken(projectRoot, req.OverridePath, att.ID)
	if tokErr == nil && token != nil {
		if applyErr := verifyAndApplyOverride(ctx, projectRoot, att, token, actualFiles, req.PubKeyRef, now); applyErr != nil {
			res := &VerifyAttestationResult{
				Valid:           false,
				AttestationID:   att.ID,
				DeclaredFiles:   declaredFiles,
				ActualFiles:     actualFiles,
				UnattestedFiles: unattested,
				MissingFiles:    missing,
				Reason:          fmt.Sprintf("signed override %s rejected: %v", token.DisparityID, applyErr),
				Remediation: []string{
					"Generate a fresh disparity request: zqk attest disparity --staged",
					"Have an authorized approver sign it with an external key: zqk gate approve <DSP-ID> --key <external-key>",
				},
			}
			return finalizeAttestationVerification(projectRoot, req.WritePreCommit, res, errfmt.Errorf("%s", res.Reason))
		}
		res := &VerifyAttestationResult{
			Valid:             true,
			AttestationID:     att.ID,
			DeclaredFiles:     actualFiles,
			ActualFiles:       actualFiles,
			AmendedByOverride: true,
			OverrideID:        token.DisparityID,
			Reason:            fmt.Sprintf("attestation %s amended by signed override %s", att.ID, token.DisparityID),
		}
		return finalizeAttestationVerification(projectRoot, req.WritePreCommit, res, nil)
	}

	var diffParts []string
	if len(unattested) > 0 {
		diffParts = append(diffParts, fmt.Sprintf("unattested files in change (%d): %s", len(unattested), strings.Join(unattested, ", ")))
	}
	if len(missing) > 0 {
		diffParts = append(diffParts, fmt.Sprintf("attested files missing from change (%d): %s", len(missing), strings.Join(missing, ", ")))
	}
	res := &VerifyAttestationResult{
		Valid:           false,
		AttestationID:   att.ID,
		DeclaredFiles:   declaredFiles,
		ActualFiles:     actualFiles,
		UnattestedFiles: unattested,
		MissingFiles:    missing,
		Reason:          fmt.Sprintf("attestation %s mismatch: %s", att.ID, strings.Join(diffParts, "; ")),
		Remediation: []string{
			fmt.Sprintf("Re-record attestation for the exact files: zqk attest record --files %s --reason \"<reason>\"", strings.Join(actualFiles, ",")),
			"Or request a human-signed override: zqk attest disparity --staged && zqk gate approve <DSP-ID> --key <external-key>",
		},
	}
	return finalizeAttestationVerification(projectRoot, req.WritePreCommit, res, errfmt.Errorf("%s", res.Reason))
}

// VerifyAttestation verifies that staged or range-committed files match the recorded attestation.
// On disparity, if a valid SignedOverrideToken is present, it amends the attestation, journals
// the override preserving both original and added files, and marks the nonce spent.
func VerifyAttestation(ctx context.Context, projectRoot string, req VerifyAttestationRequest) (*VerifyAttestationResult, error) {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	now := guardTimeOrNow(req.Now)

	var actualFiles []string
	var err error
	if len(req.ActualFiles) > 0 {
		actualFiles = normalizeAndSortPaths(req.ActualFiles)
	} else {
		actualFiles, err = ResolveGitChangedFiles(ctx, projectRoot, req.Staged, req.Range)
		if err != nil {
			return nil, err
		}
	}

	att, err := LoadAttestation(projectRoot, req.AttestationID)
	if err != nil {
		res := &VerifyAttestationResult{
			Valid:           false,
			ActualFiles:     actualFiles,
			UnattestedFiles: actualFiles,
			Reason:          fmt.Sprintf("no valid attestation found: %v", err),
			Remediation: []string{
				"Record an attestation covering the exact changed files: zqk attest record --files <paths> --reason \"<reason>\"",
			},
		}
		return finalizeAttestationVerification(projectRoot, req.WritePreCommit, res, errfmt.Errorf("%s", res.Reason))
	}

	// Load protected paths from trusted ref if provided (Capability 7), else local.
	protectedPatterns, err := LoadProtectedPathsFromGitRef(ctx, projectRoot, req.ProtectedPathsRef)
	if err != nil {
		res := &VerifyAttestationResult{
			Valid:         false,
			AttestationID: att.ID,
			Reason:        fmt.Sprintf("fail-closed: unable to load protected paths: %v", err),
		}
		return finalizeAttestationVerification(projectRoot, req.WritePreCommit, res, errfmt.Errorf("%s", res.Reason))
	}

	declaredFiles := normalizeAndSortPaths(att.Files)
	unattested, missing := diffPathSets(declaredFiles, actualFiles)

	if len(unattested) == 0 && len(missing) == 0 {
		// Verify protected-path test requirements were satisfied if any grant required tests.
		if testErr := verifyProtectedTestEvidence(projectRoot, actualFiles, protectedPatterns, att); testErr != nil {
			res := &VerifyAttestationResult{
				Valid:         false,
				AttestationID: att.ID,
				DeclaredFiles: declaredFiles,
				ActualFiles:   actualFiles,
				Reason:        testErr.Error(),
				Remediation: []string{
					"Run required test_case objects and re-record attestation: zqk attest record --files <paths> --reason \"<reason>\"",
				},
			}
			return finalizeAttestationVerification(projectRoot, req.WritePreCommit, res, testErr)
		}
		res := &VerifyAttestationResult{
			Valid:         true,
			AttestationID: att.ID,
			DeclaredFiles: declaredFiles,
			ActualFiles:   actualFiles,
			Reason:        "staged/committed files match attestation exactly",
		}
		return finalizeAttestationVerification(projectRoot, req.WritePreCommit, res, nil)
	}

	return verifyAttestationDisparity(ctx, projectRoot, req, att, declaredFiles, actualFiles, unattested, missing, now)
}

func verifyProtectedTestEvidence(projectRoot string, files []string, protectedPatterns []string, att *Attestation) error {
	protectedFiles := filterProtectedFiles(files, protectedPatterns)
	if len(protectedFiles) == 0 {
		return nil
	}
	requiredTests, err := FindRequiredTestsForPaths(projectRoot, protectedFiles, att.Identity.AccountID, att.Identity.SessionID)
	if err != nil {
		return errfmt.Newf("fail-closed: cannot inspect grant test requirements").Wrap(err)
	}
	if len(requiredTests) == 0 {
		return nil
	}
	passedSet := make(map[string]bool, len(att.TestResults))
	for _, ev := range att.TestResults {
		if strings.EqualFold(ev.Status, "passed") {
			passedSet[ev.TestCaseID] = true
		}
	}
	var missing []string
	for _, tcID := range requiredTests {
		if !passedSet[tcID] {
			missing = append(missing, tcID)
		}
	}
	if len(missing) > 0 {
		return errfmt.Errorf("attestation %s missing passing evidence for required test_case(s): %s", att.ID, strings.Join(missing, ", "))
	}
	return nil
}

func loadOverrideToken(projectRoot, overridePath, attestationID string) (*SignedOverrideToken, error) {
	if p := strings.TrimSpace(overridePath); p != emptyValue {
		resolved := p
		if !fileutil.Exists(resolved) {
			candidate := OverrideFilePath(projectRoot, p)
			if fileutil.Exists(candidate) {
				resolved = candidate
			}
		}
		data, err := fileutil.ReadFile(resolved)
		if err != nil {
			return nil, err
		}
		var tok SignedOverrideToken
		if err := json.Unmarshal(data, &tok); err != nil {
			return nil, err
		}
		return &tok, nil
	}

	// Auto-discover latest override matching attestationID in .zqk/guard/overrides/
	dir := overridesDir(projectRoot)
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var matches []*SignedOverrideToken
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		data, readErr := fileutil.ReadFile(filepath.Join(dir, de.Name()))
		if readErr != nil {
			continue
		}
		var tok SignedOverrideToken
		if json.Unmarshal(data, &tok) == nil && tok.Disparity.AttestationID == attestationID {
			matches = append(matches, &tok)
		}
	}
	if len(matches) == 0 {
		return nil, nil
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return matches[i].ApprovedAt > matches[j].ApprovedAt
	})
	return matches[0], nil
}

func verifyOverrideTokenSignature(ctx context.Context, projectRoot string, token *SignedOverrideToken, pubKeyRef string) error {
	trustedKeys, err := ResolveTrustedPublicKeys(ctx, projectRoot, pubKeyRef)
	if err != nil {
		return errfmt.Newf("trusted approver keys unavailable").Wrap(err)
	}
	signable, err := token.signableBytes()
	if err != nil {
		return errfmt.Newf("marshal override token").Wrap(err)
	}
	for _, pub := range trustedKeys {
		if VerifyPayloadSignature(pub, signable, token.Signature) == nil {
			return nil
		}
	}
	return errfmt.Errorf("signature verification failed (wrong key or tampered token)")
}

func verifyOverrideTokenFreshness(projectRoot string, disp DisparityRequest, now time.Time) error {
	exp, err := time.Parse(time.RFC3339, disp.ExpiresAt)
	if err != nil {
		return errfmt.Errorf("invalid expiry timestamp %q", disp.ExpiresAt)
	}
	if now.After(exp) {
		return errfmt.Errorf("override token expired at %s", disp.ExpiresAt)
	}
	if strings.TrimSpace(disp.Nonce) == emptyValue {
		return errfmt.Errorf("override token missing nonce")
	}
	spent, err := isNonceSpent(projectRoot, disp.Nonce)
	if err != nil {
		return errfmt.Newf("check spent nonces (fail-closed)").Wrap(err)
	}
	if spent {
		return errfmt.Errorf("override nonce %s has already been spent (replay rejected)", shortHex(disp.Nonce))
	}
	return nil
}

func verifyOverrideBindings(projectRoot string, att *Attestation, disp DisparityRequest, declaredNorm, actualFiles []string) error {
	if disp.AttestationID != att.ID {
		return errfmt.Errorf("bound attestation_id mismatch: token=%s, current=%s", disp.AttestationID, att.ID)
	}
	journalHead, err := CurrentJournalHead(projectRoot)
	if err != nil {
		return errfmt.Newf("read current journal head").Wrap(err)
	}
	if disp.JournalHead != journalHead {
		return errfmt.Errorf("bound journal_head mismatch: token=%s, current=%s", shortHex(disp.JournalHead), shortHex(journalHead))
	}
	if disp.Requester != att.Identity {
		return errfmt.Errorf("bound requester identity mismatch: token=%+v, attestation=%+v", disp.Requester, att.Identity)
	}
	if !equalStringSlices(normalizeAndSortPaths(disp.DeclaredFiles), declaredNorm) {
		return errfmt.Errorf("bound declared_files mismatch")
	}
	if !equalStringSlices(normalizeAndSortPaths(disp.ActualFiles), actualFiles) {
		return errfmt.Errorf("bound actual_files mismatch")
	}
	for pathKey, expectedBefore := range disp.BeforeHashes {
		attHash := AbsentFileHash
		if h, ok := att.FileHashes[pathKey]; ok && h != emptyValue {
			attHash = h
		}
		if expectedBefore != attHash {
			return errfmt.Errorf("bound before_hash mismatch for %s", pathKey)
		}
	}
	for pathKey, expectedAfter := range disp.AfterHashes {
		curHash, hErr := FileSHA256(filepath.Join(projectRoot, filepath.FromSlash(pathKey)))
		if hErr != nil {
			return errfmt.Newf("hash file %s for override verification", pathKey).Wrap(hErr)
		}
		if expectedAfter != curHash {
			return errfmt.Errorf("bound after_hash mismatch for %s (file modified after disparity)", pathKey)
		}
	}
	return nil
}

func applyOverrideAmendment(projectRoot string, att *Attestation, token *SignedOverrideToken, declaredNorm, actualFiles []string) error {
	disp := token.Disparity
	if err := markNonceSpent(projectRoot, disp.Nonce, token.DisparityID); err != nil {
		return errfmt.Newf("mark nonce spent").Wrap(err)
	}

	originalFiles := append([]string(nil), declaredNorm...)
	att.Files = append([]string(nil), actualFiles...)
	if att.FileHashes == nil {
		att.FileHashes = make(map[string]string, len(actualFiles))
	}
	for _, f := range actualFiles {
		if h, hErr := FileSHA256(filepath.Join(projectRoot, filepath.FromSlash(f))); hErr == nil {
			att.FileHashes[f] = h
		}
	}
	att.Amendments = append(att.Amendments, AttestationAmendment{
		DisparityID:   token.DisparityID,
		ApprovedBy:    token.ApproverAccountID,
		ApprovedAt:    token.ApprovedAt,
		OriginalFiles: originalFiles,
		AddedFiles:    disp.AddedFiles,
		RemovedFiles:  disp.MissingFiles,
		Nonce:         disp.Nonce,
	})
	if err := saveAttestation(projectRoot, att, false); err != nil {
		return errfmt.Newf("persist amended attestation").Wrap(err)
	}

	if _, jErr := AppendJournalEntry(projectRoot, "attest_override", token.ApproverAccountID, map[string]any{
		"attestation_id": att.ID,
		"disparity_id":   token.DisparityID,
		"approved_by":    token.ApproverAccountID,
		"original_files": originalFiles,
		"added_files":    disp.AddedFiles,
		"removed_files":  disp.MissingFiles,
		"amended_files":  att.Files,
		"nonce":          disp.Nonce,
	}); jErr != nil {
		return errfmt.Newf("journal override").Wrap(jErr)
	}
	return nil
}

func verifyAndApplyOverride(
	ctx context.Context,
	projectRoot string,
	att *Attestation,
	token *SignedOverrideToken,
	actualFiles []string,
	pubKeyRef string,
	now time.Time,
) error {
	if err := verifyOverrideTokenSignature(ctx, projectRoot, token, pubKeyRef); err != nil {
		return err
	}
	if err := verifyOverrideTokenFreshness(projectRoot, token.Disparity, now); err != nil {
		return err
	}
	declaredNorm := normalizeAndSortPaths(att.Files)
	if err := verifyOverrideBindings(projectRoot, att, token.Disparity, declaredNorm, actualFiles); err != nil {
		return err
	}
	return applyOverrideAmendment(projectRoot, att, token, declaredNorm, actualFiles)
}

func isNonceSpent(projectRoot, nonce string) (bool, error) {
	p := spentNoncesPath(projectRoot)
	data, err := fileutil.ReadFile(p)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	var spent map[string]string
	if err := json.Unmarshal(data, &spent); err != nil {
		return false, err
	}
	_, ok := spent[nonce]
	return ok, nil
}

func markNonceSpent(projectRoot, nonce, disparityID string) error {
	p := spentNoncesPath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(p), paths.DirPerm755); err != nil {
		return err
	}
	spent := make(map[string]string)
	if data, err := fileutil.ReadFile(p); err == nil {
		if unmarshalErr := json.Unmarshal(data, &spent); unmarshalErr != nil {
			return unmarshalErr
		}
	} else if !fileutil.IsNotExist(err) {
		return err
	}
	spent[nonce] = disparityID + "@" + zqktime.NowRFC3339UTC()
	out, err := json.MarshalIndent(spent, emptyValue, "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(p, out, paths.FilePerm600)
}

// WritePreCommitAttestationResult writes the attestation category result to .zqk/pre-commit/attestation.json
// and aggregates pre-commit results.
func WritePreCommitAttestationResult(projectRoot string, res *VerifyAttestationResult) error {
	if res == nil {
		return errfmt.Errorf("verify result is nil")
	}
	cat := precommit.CategoryResult{
		OK:        res.Valid,
		Summary:   res.Reason,
		Details:   res.Remediation,
		Blocking:  true,
		UpdatedAt: zqktime.NowRFC3339UTC(),
	}
	if err := precommit.WriteCategory(projectRoot, PreCommitCategoryAttestation, cat); err != nil {
		return err
	}
	_, err := precommit.Aggregate(projectRoot)
	return err
}

func normalizeAndSortPaths(pathsIn []string) []string {
	seen := make(map[string]struct{}, len(pathsIn))
	out := make([]string, 0, len(pathsIn))
	for _, raw := range pathsIn {
		for _, part := range strings.Split(raw, ",") {
			norm := NormalizeRelPath(part)
			if norm == emptyValue {
				continue
			}
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
	}
	sort.Strings(out)
	return out
}

func diffPathSets(declared, actual []string) (added, missing []string) {
	declSet := make(map[string]struct{}, len(declared))
	for _, d := range declared {
		declSet[d] = struct{}{}
	}
	actSet := make(map[string]struct{}, len(actual))
	for _, a := range actual {
		actSet[a] = struct{}{}
		if _, ok := declSet[a]; !ok {
			added = append(added, a)
		}
	}
	for _, d := range declared {
		if _, ok := actSet[d]; !ok {
			missing = append(missing, d)
		}
	}
	sort.Strings(added)
	sort.Strings(missing)
	return added, missing
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
