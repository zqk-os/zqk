package verification

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// CompletionReport captures the verified object kind and payload after cryptographic hash verification.
type CompletionReport struct {
	Kind     string
	ObjectID string
	Object   map[string]any
}

// ResolveCompletionProjectRoot returns the active project root or test root for completion verification.
func ResolveCompletionProjectRoot() (string, error) {
	projectRoot := zqkenv.ProjectRoot().Get()
	if projectRoot == "" {
		projectRoot = zqkenv.TestRoot().Get()
	}
	if projectRoot == "" {
		return "", errfmt.Errorf("project root not set")
	}
	return projectRoot, nil
}

// ExtractArtifactRefs extracts non-blank artifact path strings from a raw object field.
func ExtractArtifactRefs(raw any) []string {
	switch v := raw.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, a := range v {
			if str, ok := a.(string); ok && strings.TrimSpace(str) != "" {
				out = append(out, str)
			}
		}
		return out
	default:
		return nil
	}
}

// ComputeTestCaseHash computes the deterministic SHA-256 completion hash across sorted artifact files
// confined within projectRoot.
func ComputeTestCaseHash(projectRoot string, artifacts []string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root not set")
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", errfmt.Newf("failed to resolve project root").Wrap(err)
	}

	sortedArtifacts := make([]string, len(artifacts))
	copy(sortedArtifacts, artifacts)
	sort.Strings(sortedArtifacts)

	hasher := sha256.New()
	for _, artifact := range sortedArtifacts {
		if strings.TrimSpace(artifact) == "" || strings.ContainsRune(artifact, '\x00') {
			return "", errfmt.Errorf("invalid artifact path %q", artifact)
		}
		relPath := artifact
		if filepath.IsAbs(artifact) {
			rel, relErr := filepath.Rel(absRoot, artifact)
			if relErr != nil {
				return "", errfmt.Newf("artifact %s escapes project root", artifact).Wrap(relErr)
			}
			relPath = rel
		}
		path, joinErr := safepath.JoinUnderRoot(absRoot, relPath)
		if joinErr != nil {
			return "", errfmt.Newf("artifact %s escapes project root", artifact).Wrap(joinErr)
		}

		fileHash, err := hashArtifactFile(path, artifact)
		if err != nil {
			return "", err
		}
		hasher.Write([]byte(artifact + ":" + fileHash + "\n"))
	}

	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func hashArtifactFile(path, artifact string) (string, error) {
	f, err := fileutil.Open(path)
	if err != nil {
		return "", errfmt.Newf("failed to open artifact %s", artifact).Wrap(err)
	}

	h := sha256.New()
	_, copyErr := io.Copy(h, f)
	closeErr := f.Close()
	if copyErr != nil {
		return "", errfmt.Newf("failed to hash artifact %s", artifact).Wrap(copyErr)
	}
	if closeErr != nil {
		return "", errfmt.Newf("failed to close artifact %s", artifact).Wrap(closeErr)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyObjectCompletion loads objectID from store and verifies its cryptographic completion hash.
func VerifyObjectCompletion(
	ctx context.Context,
	secCtx *storage.SecurityContext,
	store storage.ObjectStorageProvider,
	objectID string,
) (*CompletionReport, error) {
	if store == nil {
		return nil, errfmt.Errorf("storage provider unavailable")
	}

	obj, err := store.Read(ctx, secCtx, objectID)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) {
			return nil, errfmt.Errorf("object %s not found", objectID)
		}
		return nil, errfmt.Newf("failed to read object").Wrap(err)
	}

	kind, _ := obj[objects.FieldKeyKind].(string)
	switch kind {
	case objects.KindTestCase:
		if err := VerifyTestCaseCompletion(obj, objectID); err != nil {
			return nil, err
		}
	case objects.KindBacklogItem:
		if err := VerifyBacklogItemCompletion(ctx, secCtx, store, obj, objectID); err != nil {
			return nil, err
		}
	default:
		return nil, errfmt.Errorf("verification not supported for kind %s", kind)
	}

	return &CompletionReport{
		Kind:     kind,
		ObjectID: objectID,
		Object:   obj,
	}, nil
}

func checkCompletionHash(kind, objectID, expectedHash, actualHash string) error {
	if subtle.ConstantTimeCompare([]byte(actualHash), []byte(expectedHash)) != 1 {
		return errfmt.Errorf("verification failed for %s %s: expected hash %s, actual hash %s", kind, objectID, expectedHash, actualHash)
	}
	return nil
}

// VerifyTestCaseCompletion verifies the verification_hash of a test_case object against disk artifacts.
func VerifyTestCaseCompletion(obj map[string]any, objectID string) error {
	projectRoot, err := ResolveCompletionProjectRoot()
	if err != nil {
		return err
	}

	expectedHash, _ := obj[objects.FieldKeyVerificationHash].(string)
	if expectedHash == "" {
		return errfmt.Errorf("test_case %s has no verification_hash", objectID)
	}

	artifacts := ExtractArtifactRefs(obj[objects.FieldKeyVerifiedArtifactRefs])
	if len(artifacts) == 0 {
		return errfmt.Errorf("test_case %s has no verified_artifact_refs", objectID)
	}

	actualHash, err := ComputeTestCaseHash(projectRoot, artifacts)
	if err != nil {
		return err
	}

	return checkCompletionHash(objects.KindTestCase, objectID, expectedHash, actualHash)
}

// VerifyBacklogItemCompletion verifies the aggregate verification_hash of a backlog_item across its test cases.
func VerifyBacklogItemCompletion(
	ctx context.Context,
	secCtx *storage.SecurityContext,
	store storage.ObjectStorageProvider,
	obj map[string]any,
	objectID string,
) error {
	expectedHash, _ := obj[objects.FieldKeyVerificationHash].(string)
	if expectedHash == "" {
		return errfmt.Errorf("backlog_item %s has no verification_hash", objectID)
	}

	filter := storage.ListFilter{
		Kind: objects.KindTestCase,
		Filters: map[string]any{
			objects.FieldKeyBacklogItemRefs: map[string]any{string(storage.OpHas): objectID},
		},
	}

	res, err := store.List(ctx, secCtx, nil, filter)
	if err != nil {
		return errfmt.Newf("failed to list test cases").Wrap(err)
	}

	if len(res.Objects) == 0 {
		return errfmt.Errorf("backlog_item %s has no test cases", objectID)
	}

	projectRoot, err := ResolveCompletionProjectRoot()
	if err != nil {
		return err
	}

	tcHashes := make(map[string]string)
	var tcIDs []string
	for _, tc := range res.Objects {
		tcID, _ := tc[objects.FieldKeyID].(string)
		tcIDs = append(tcIDs, tcID)

		artifacts := ExtractArtifactRefs(tc[objects.FieldKeyVerifiedArtifactRefs])
		if len(artifacts) == 0 {
			continue
		}

		tcHash, err := ComputeTestCaseHash(projectRoot, artifacts)
		if err != nil {
			return errfmt.Newf("failed to compute hash for test_case %s", tcID).Wrap(err)
		}
		tcHashes[tcID] = tcHash
	}

	sort.Strings(tcIDs)
	bliHasher := sha256.New()
	for _, tcID := range tcIDs {
		bliHasher.Write([]byte(tcID + ":" + tcHashes[tcID] + "\n"))
	}

	actualHash := hex.EncodeToString(bliHasher.Sum(nil))
	return checkCompletionHash(objects.KindBacklogItem, objectID, expectedHash, actualHash)
}
