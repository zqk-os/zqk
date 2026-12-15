package system

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const doctorCheckDocs = "docs"

func canonicalDoctorProjectRoot(projectRoot string) string {
	if resolved, err := filepath.EvalSymlinks(projectRoot); err == nil && strings.TrimSpace(resolved) != emptyValue {
		return resolved
	}
	return projectRoot
}

func checkDoctorDocs(ctx context.Context, projectRoot string) DoctorCheck {
	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	if !fileutil.Exists(processDir) {
		return DoctorCheck{
			Name:   doctorCheckDocs,
			Status: DoctorStatusPass,
			Detail: "no CAS doc_entry objects registered yet",
		}
	}

	resolvedRoot := canonicalDoctorProjectRoot(projectRoot)
	store, err := storage.GetFileObjectStorage(projectRoot)
	if err != nil {
		return DoctorCheck{
			Name:        doctorCheckDocs,
			Status:      DoctorStatusFail,
			Detail:      fmt.Sprintf("failed to open CAS storage for doc seal verification: %v", err),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}

	verifier := docman.NewVerifier(store, resolvedRoot)
	res, err := verifier.Verify(ctx, string(pkgctx.ProfileHuman), docman.VerifyOptions{
		ShippedOnly: true,
	})
	if err != nil {
		return DoctorCheck{
			Name:        doctorCheckDocs,
			Status:      DoctorStatusFail,
			Detail:      fmt.Sprintf("docman seal verification failed: %v", err),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}
	return mapDocVerificationToDoctorCheck(res)
}

func mapDocVerificationToDoctorCheck(res *docman.VerificationResult) DoctorCheck {
	if res == nil || res.TotalChecked == 0 {
		return DoctorCheck{
			Name:   doctorCheckDocs,
			Status: DoctorStatusPass,
			Detail: "no shipped doc_entry objects registered yet",
		}
	}
	if res.Missing > 0 {
		return DoctorCheck{
			Name:        doctorCheckDocs,
			Status:      DoctorStatusFail,
			Detail:      formatDocSealSummary(res),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}
	if res.Drifted > 0 || res.Unsealed > 0 {
		return DoctorCheck{
			Name:        doctorCheckDocs,
			Status:      DoctorStatusWarn,
			Detail:      formatDocSealSummary(res),
			Remediation: paths.CLIUsage("docman", "verify", "--auto-seal"),
		}
	}
	return DoctorCheck{
		Name:   doctorCheckDocs,
		Status: DoctorStatusPass,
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

func remediateDoctorDocs(ctx context.Context, projectRoot string) (string, error) {
	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	if !fileutil.Exists(processDir) {
		return "docs: no CAS doc_entry objects to seal", nil
	}
	resolvedRoot := canonicalDoctorProjectRoot(projectRoot)
	store, err := storage.GetFileObjectStorage(projectRoot)
	if err != nil {
		return emptyValue, errfmt.Newf("open storage for doc auto-seal").Wrap(err)
	}
	verifier := docman.NewVerifier(store, resolvedRoot)
	res, err := verifier.Verify(ctx, string(pkgctx.ProfileHuman), docman.VerifyOptions{
		ShippedOnly: true,
		AutoSeal:    true,
	})
	if err != nil {
		return emptyValue, errfmt.Newf("auto-seal shipped docs").Wrap(err)
	}
	if res.Missing > 0 {
		return emptyValue, errfmt.Errorf("docs auto-seal left %d missing target file(s) unresolved", res.Missing)
	}
	return fmt.Sprintf("docs: auto-sealed %d shipped doc_entry object(s)", res.AutoSealed), nil
}
