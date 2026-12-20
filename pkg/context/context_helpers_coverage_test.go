package context

import (
	stdcontext "context"
	"reflect"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext stdcontext.Context

func TestNewGuestSecurityContext_FailClosed(t *testing.T) {
	t.Parallel()

	guest := NewGuestSecurityContext()
	if guest == nil {
		t.Fatal("expected non-nil guest security context")
	}
	if guest.AccountID != GuestAccountID {
		t.Fatalf("expected AccountID=%q, got %q", GuestAccountID, guest.AccountID)
	}
	if len(guest.Roles) != 1 || guest.Roles[0] != "guest" {
		t.Fatalf("expected Roles=[guest], got %v", guest.Roles)
	}
	if len(guest.Permissions) != 0 {
		t.Fatalf("expected zero permissions on guest context, got %v", guest.Permissions)
	}
	if guest.GetPrecedence() != PrecedenceDefault {
		t.Fatalf("expected PrecedenceDefault, got %d", guest.GetPrecedence())
	}
}

func TestValidationMutationContextFlags(t *testing.T) {
	t.Parallel()

	// Nil-context safety
	if IsRelaxedValidation(nilContext) {
		t.Fatal("expected IsRelaxedValidation(nil) == false")
	}
	if IsUnsetFieldOperation(nilContext) {
		t.Fatal("expected IsUnsetFieldOperation(nil) == false")
	}
	if got := GetModifiedFields(nilContext); got != nil {
		t.Fatalf("expected GetModifiedFields(nil) == nil, got %v", got)
	}

	// Empty background context defaults
	bg := stdcontext.Background()
	if IsRelaxedValidation(bg) {
		t.Fatal("expected IsRelaxedValidation(bg) == false")
	}
	if IsUnsetFieldOperation(bg) {
		t.Fatal("expected IsUnsetFieldOperation(bg) == false")
	}
	if got := GetModifiedFields(bg); got != nil {
		t.Fatalf("expected GetModifiedFields(bg) == nil, got %v", got)
	}

	// Round-trip with nil parent (auto-upgrades to Background) and non-nil parent
	ctx := WithRelaxedValidation(nilContext, true)
	if !IsRelaxedValidation(ctx) {
		t.Fatal("expected IsRelaxedValidation == true")
	}
	ctx = WithRelaxedValidation(ctx, false)
	if IsRelaxedValidation(ctx) {
		t.Fatal("expected IsRelaxedValidation == false after override")
	}

	ctx = WithUnsetFieldOperation(nilContext, true)
	if !IsUnsetFieldOperation(ctx) {
		t.Fatal("expected IsUnsetFieldOperation == true")
	}
	ctx = WithUnsetFieldOperation(ctx, false)
	if IsUnsetFieldOperation(ctx) {
		t.Fatal("expected IsUnsetFieldOperation == false after override")
	}

	wantFields := []string{"status", "title"}
	ctx = WithModifiedFields(nilContext, wantFields)
	if got := GetModifiedFields(ctx); !reflect.DeepEqual(got, wantFields) {
		t.Fatalf("expected modified fields %v, got %v", wantFields, got)
	}
}

func TestValidationContext_FixedPrecedenceAndDepth(t *testing.T) {
	t.Parallel()

	vc := NewValidationContext("test-validation")
	vc.SetPrecedence(42)
	vc.SetDepth(3)
	if vc.GetPrecedence() != PrecedenceProject {
		t.Fatalf("expected fixed PrecedenceProject (%d), got %d", PrecedenceProject, vc.GetPrecedence())
	}
	if vc.GetDepth() != DepthRoot {
		t.Fatalf("expected fixed DepthRoot (%d), got %d", DepthRoot, vc.GetDepth())
	}
}
