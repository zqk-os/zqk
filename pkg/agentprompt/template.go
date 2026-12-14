package agentprompt

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// LoadActivePromptTemplate loads a CAS prompt_template object by ID and fails closed
// if storage is unavailable, the ID is malformed/missing, the kind is not prompt_template,
// the status is not "active" (e.g. archived, deprecated, draft, originated), or prompt_body is empty.
func LoadActivePromptTemplate(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	templateID string,
) (title, body string, err error) {
	id := strings.TrimSpace(templateID)
	if id == "" {
		return "", "", errfmt.Errorf("prompt template ID is required (fail-closed)")
	}
	if strings.ContainsAny(id, " \t\r\n") || strings.Contains(id, "..") || strings.ContainsAny(id, `/\"'<>|&;$`+"`") {
		return "", "", errfmt.Errorf("malformed prompt template ID %q (fail-closed)", id)
	}
	if sp == nil {
		return "", "", errfmt.Errorf("prompt template %q cannot be resolved: storage unavailable (fail-closed)", id)
	}
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	obj, readErr := sp.Read(ctx, secCtx, id)
	if readErr != nil || obj == nil {
		if readErr != nil {
			return "", "", errfmt.Newf("prompt template %q not found (fail-closed)", id).Wrap(readErr)
		}
		return "", "", errfmt.Errorf("prompt template %q not found (fail-closed)", id)
	}

	kind := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind))
	if kind != "" && !strings.EqualFold(kind, objects.KindPromptTemplate) {
		return "", "", errfmt.Errorf("object %q has kind %q, expected %q (fail-closed)", id, kind, objects.KindPromptTemplate)
	}

	status := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
	if status != "active" {
		if status == "" {
			status = "unset"
		}
		return "", "", errfmt.Errorf("prompt template %q is not active (status=%s; fail-closed)", id, status)
	}

	body = strings.TrimSpace(objects.GetString(obj, objects.FieldKeyPromptBody))
	if body == "" {
		return "", "", errfmt.Errorf("prompt template %q has empty prompt_body (fail-closed)", id)
	}
	title = strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle))
	return title, body, nil
}

// FormatPromptTemplateSection formats a validated prompt_template object as a prompt section.
func FormatPromptTemplateSection(templateID, title, body string) string {
	id := strings.TrimSpace(templateID)
	trimmedTitle := strings.TrimSpace(title)
	trimmedBody := strings.TrimSpace(body)
	if trimmedBody == "" {
		return ""
	}
	if trimmedTitle != "" {
		return fmt.Sprintf("## Prompt Template: %s (%s)\n%s\n", trimmedTitle, id, trimmedBody)
	}
	return fmt.Sprintf("## Prompt Template (%s)\n%s\n", id, trimmedBody)
}
