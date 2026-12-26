package doctor

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func canonicalProjectRoot(projectRoot string) string {
	if resolved, err := filepath.EvalSymlinks(projectRoot); err == nil && strings.TrimSpace(resolved) != "" {
		return resolved
	}
	return projectRoot
}

// CheckDocsFunc verifies seals on shipped CAS doc_entry objects.
func CheckDocsFunc(ctx context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckDocs)
	}
	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	if !fileutil.Exists(processDir) {
		return Check{
			Name:   CheckDocs,
			Status: StatusPass,
			Detail: "no CAS doc_entry objects registered yet",
		}
	}

	resolvedRoot := canonicalProjectRoot(projectRoot)
	store, err := storage.GetFileObjectStorage(projectRoot)
	if err != nil {
		return Check{
			Name:        CheckDocs,
			Status:      StatusFail,
			Detail:      fmt.Sprintf("failed to open CAS storage for doc seal verification: %v", err),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}

	verifier := docman.NewVerifier(store, resolvedRoot)
	res, err := verifier.Verify(concurrency.ContextOrBackground(ctx), string(pkgctx.ProfileHuman), docman.VerifyOptions{
		ShippedOnly: true,
	})
	if err != nil {
		return Check{
			Name:        CheckDocs,
			Status:      StatusFail,
			Detail:      fmt.Sprintf("docman seal verification failed: %v", err),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}
	return MapDocVerificationToCheck(res)
}

// MapDocVerificationToCheck translates a docman verification result into a doctor Check.
func MapDocVerificationToCheck(res *docman.VerificationResult) Check {
	if res == nil || res.TotalChecked == 0 {
		return Check{
			Name:   CheckDocs,
			Status: StatusPass,
			Detail: "no shipped doc_entry objects registered yet",
		}
	}
	if res.Missing > 0 {
		return Check{
			Name:        CheckDocs,
			Status:      StatusFail,
			Detail:      formatDocSealSummary(res),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}
	if res.Drifted > 0 || res.Unsealed > 0 {
		return Check{
			Name:        CheckDocs,
			Status:      StatusWarn,
			Detail:      formatDocSealSummary(res),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}
	return Check{
		Name:   CheckDocs,
		Status: StatusPass,
		Detail: fmt.Sprintf("all %d shipped doc_entry seal(s) verified", res.TotalChecked),
	}
}

func formatDocSealSummary(res *docman.VerificationResult) string {
	var parts []string
	if res.Drifted > 0 {
		parts = append(parts, fmt.Sprintf("%d drifted", res.Drifted))
	}
	if res.Unsealed > 0 {
		parts = append(parts, fmt.Sprintf("%d unsealed", res.Unsealed))
	}
	if res.Missing > 0 {
		parts = append(parts, fmt.Sprintf("%d missing target(s)", res.Missing))
	}
	return fmt.Sprintf("shipped doc seal drift (%d checked): %s", res.TotalChecked, strings.Join(parts, ", "))
}

// RemediateDocsFunc auto-seals drifted shipped doc_entry objects and fails closed on missing targets.
func RemediateDocsFunc(ctx context.Context, projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is empty")
	}
	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	if !fileutil.Exists(processDir) {
		return "docs: no CAS doc_entry objects to seal", nil
	}
	resolvedRoot := canonicalProjectRoot(projectRoot)
	store, err := storage.GetFileObjectStorage(projectRoot)
	if err != nil {
		return "", errfmt.Newf("open storage for doc auto-seal").Wrap(err)
	}
	verifier := docman.NewVerifier(store, resolvedRoot)
	res, err := verifier.Verify(concurrency.ContextOrBackground(ctx), string(pkgctx.ProfileHuman), docman.VerifyOptions{
		ShippedOnly: true,
		AutoSeal:    true,
	})
	if err != nil {
		return "", errfmt.Newf("auto-seal shipped docs").Wrap(err)
	}
	if res.Missing > 0 {
		return "", errfmt.Errorf("docs auto-seal left %d missing target file(s) unresolved", res.Missing)
	}
	return fmt.Sprintf("docs: auto-sealed %d shipped doc_entry object(s)", res.AutoSealed), nil
}
