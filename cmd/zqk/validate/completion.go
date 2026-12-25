package validate

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// NewVerifyCompletionCmd creates a new verify-completion command
func NewVerifyCompletionCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Verify completion of an object",
		"Objectively verify the cryptographic completion hash of an object against disk state.",
		"",
		"This command verifies that the verification_hash of a test_case or backlog_item matches",
		"the actual cryptographic hash of its referenced artifacts on disk.",
	).
		AddExample("Verify a backlog item", "%s validate completion BLI-123")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemValidateCompletionCommandBuilder(), &cobra.Command{
		Use:   "completion <object-id>",
		Short: "Verify cryptographic completion",
		Args:  cobra.ExactArgs(1),
	})

	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		return runVerifyCompletion(cmd, args[0])
	})

	helpBuilder.ApplyToCommand(cmd)

	return cmd
}

func runVerifyCompletion(cmd *cobra.Command, objectID string) error {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return err
	}

	ctx := proc.OperationContext()
	secCtx := proc.SecurityContext()
	store := proc.Storage()
	if store == nil {
		return errfmt.Errorf("storage provider unavailable")
	}

	// 1. Load the object
	obj, err := store.Read(ctx, secCtx, objectID)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) {
			return errfmt.Errorf("object %s not found", objectID)
		}
		return errfmt.Newf("failed to read object").Wrap(err)
	}

	kind, _ := obj[objects.FieldKeyKind].(string)
	switch kind {
	case "test_case":
		return verifyTestCase(cmd, proc, obj, objectID)
	case "backlog_item":
		return verifyBacklogItem(cmd, proc, obj, objectID)
	}

	return errfmt.Errorf("verification not supported for kind %s", kind)
}

func resolveCompletionProjectRoot() (string, error) {
	projectRoot := zqkenv.ProjectRoot().Get()
	if projectRoot == "" {
		projectRoot = zqkenv.TestRoot().Get()
	}
	if projectRoot == "" {
		return "", errfmt.Errorf("project root not set")
	}
	return projectRoot, nil
}

func finalizeCompletionVerification(cmd *cobra.Command, kind, objectID, expectedHash, actualHash string) error {
	if subtle.ConstantTimeCompare([]byte(actualHash), []byte(expectedHash)) != 1 {
		return errfmt.Errorf("verification failed for %s %s: expected hash %s, actual hash %s", kind, objectID, expectedHash, actualHash)
	}
	return cli.WriteOutput(cmd, []byte(fmt.Sprintf("Successfully verified %s %s.\n", kind, objectID)))
}

func verifyTestCase(cmd *cobra.Command, proc *cli.Processor, obj map[string]any, objectID string) error {
	projectRoot, err := resolveCompletionProjectRoot()
	if err != nil {
		return err
	}

	expectedHash, _ := obj[objects.FieldKeyVerificationHash].(string)
	if expectedHash == "" {
		return errfmt.Errorf("test_case %s has no verification_hash", objectID)
	}

	artifacts := extractArtifactRefs(obj[objects.FieldKeyVerifiedArtifactRefs])
	if len(artifacts) == 0 {
		return errfmt.Errorf("test_case %s has no verified_artifact_refs", objectID)
	}

	// Compute hash
	actualHash, err := computeTestCaseHash(projectRoot, artifacts)
	if err != nil {
		return err
	}

	return finalizeCompletionVerification(cmd, "test_case", objectID, expectedHash, actualHash)
}

func extractArtifactRefs(raw any) []string {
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

func computeTestCaseHash(projectRoot string, artifacts []string) (string, error) {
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

func verifyBacklogItem(cmd *cobra.Command, proc *cli.Processor, obj map[string]any, objectID string) error {
	expectedHash, _ := obj[objects.FieldKeyVerificationHash].(string)
	if expectedHash == "" {
		return errfmt.Errorf("backlog_item %s has no verification_hash", objectID)
	}

	// List test cases referencing this BLI
	filter := storage.ListFilter{
		Kind: "test_case",
		Filters: map[string]any{
			objects.FieldKeyBacklogItemRefs: map[string]any{string(storage.OpHas): objectID},
		},
	}

	res, err := proc.Storage().List(proc.OperationContext(), proc.SecurityContext(), nil, filter)
	if err != nil {
		return errfmt.Newf("failed to list test cases").Wrap(err)
	}

	if len(res.Objects) == 0 {
		return errfmt.Errorf("backlog_item %s has no test cases", objectID)
	}

	projectRoot, err := resolveCompletionProjectRoot()
	if err != nil {
		return err
	}

	// Compute hashes of all test cases
	tcHashes := make(map[string]string)
	var tcIDs []string
	for _, tc := range res.Objects {
		tcID, _ := tc[objects.FieldKeyID].(string)
		tcIDs = append(tcIDs, tcID)

		artifacts := extractArtifactRefs(tc[objects.FieldKeyVerifiedArtifactRefs])
		if len(artifacts) == 0 {
			continue
		}

		tcHash, err := computeTestCaseHash(projectRoot, artifacts)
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
	return finalizeCompletionVerification(cmd, "backlog_item", objectID, expectedHash, actualHash)
}
