package cli

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const preconditionLongReason = "This is a long descriptive reason containing at least five words and thirty characters."

func TestCheckOverrideFrictionPreconditions_MatchesEnforceRefusals(t *testing.T) {
	cases := []struct {
		name   string
		ci     string
		source string
		reason string
	}{
		{name: "tray_indirect_execution", source: "tray", reason: preconditionLongReason},
		{name: "ci_environment", ci: "true", reason: preconditionLongReason},
		{name: "short_justification", reason: "short reason"},
		{name: "too_few_words", reason: "averyveryverylongsinglewordreasonwithnospaces"},
		{name: "non_tty_long_reason", reason: preconditionLongReason},
	}
	cmd := NewCommandBuilder("test").Build()
	secCtx := &pkgctx.SecurityContext{AccountID: "ACC-SYSTEM"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(zqkenv.EnvCI().Name(), tc.ci)
			t.Setenv(zqkenv.ExecSource().Name(), tc.source)
			store := &mockOverrideStorage{}

			checkErr := CheckOverrideFrictionPreconditions(tc.reason)
			enforceErr := EnforceOverrideFriction(cmd, context.Background(), secCtx, store, "TEST-1", "backlog_item", tc.reason)

			if checkErr == nil || enforceErr == nil {
				t.Fatalf("both must refuse: check=%v enforce=%v", checkErr, enforceErr)
			}
			if checkErr.Error() != enforceErr.Error() {
				t.Fatalf("precondition error must match enforce error:\ncheck:   %v\nenforce: %v", checkErr, enforceErr)
			}
			if store.createdObj != nil {
				t.Fatal("refused override must not record technical debt")
			}
		})
	}
}
