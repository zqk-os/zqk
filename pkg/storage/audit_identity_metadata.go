package storage

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func applyAuditIdentityMetadata(ctx context.Context, secCtx *pkgctx.SecurityContext, metadata map[string]any) pkgctx.IdentityRecord {
	idRec := pkgctx.BuildIdentityRecord(ctx, secCtx)
	metadata[objects.FieldKeyAccountID] = idRec.AccountID
	if len(idRec.Roles) > 0 {
		metadata[objects.FieldKeyRoles] = idRec.Roles
	}
	if idRec.PersonaID != emptyValue {
		metadata[objects.FieldKeyPersonaID] = idRec.PersonaID
	}
	if idRec.AgentID != emptyValue {
		metadata[objects.FieldKeyAgentID] = idRec.AgentID
	}
	if idRec.HostSessionID != emptyValue {
		metadata[objects.FieldKeyHostSessionID] = idRec.HostSessionID
	}
	if idRec.ParentSessionID != emptyValue {
		metadata[objects.FieldKeyParentSessionID] = idRec.ParentSessionID
	}
	return idRec
}
