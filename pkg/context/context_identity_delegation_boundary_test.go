package context

import (
	stdcontext "context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIdentityRecordAndDelegatedSecurityContext_Boundaries(t *testing.T) {
	// WithParentSessionID / GetParentSessionID handle nil context, trimming, and normal context.
	assert.Empty(t, GetParentSessionID(nil))                   //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	parentCtx := WithParentSessionID(nil, "  sess-parent-1  ") //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Equal(t, "sess-parent-1", GetParentSessionID(parentCtx))

	// WithDelegatedSecurityContext / HasDelegatedSecurityContext / GetSecurityContext handle nil & valid contexts.
	assert.False(t, HasDelegatedSecurityContext(nil))                            //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Nil(t, GetSecurityContext(nil))                                       //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Nil(t, WithDelegatedSecurityContext(nil, NewSystemSecurityContext())) //nolint:staticcheck // SA1012: intentionally testing nil-context safety

	bg := stdcontext.Background()
	assert.Equal(t, bg, WithDelegatedSecurityContext(bg, nil))
	assert.False(t, HasDelegatedSecurityContext(bg))
	assert.False(t, HasDelegatedSecurityContext(NewSystemContext()))

	secCtx := &SecurityContext{
		AccountID: "ACC-AGENT-1",
		Roles:     []string{"developer"},
		PersonaID: "PER-COMMUNITY-SOFTWARE-ENGINEER",
	}
	delCtx := WithDelegatedSecurityContext(bg, secCtx)
	assert.True(t, HasDelegatedSecurityContext(delCtx))
	assert.Equal(t, secCtx, GetSecurityContext(delCtx))

	// BuildIdentityRecord populates from context, secCtx, and env fallbacks.
	t.Setenv("ZQK_AGENT_ID", "peer-agent-1")
	t.Setenv("ZQK_SESSION_ID", "sess-env-1")
	t.Setenv("ZQK_PERSONA", "PER-FALLBACK")

	recNil := BuildIdentityRecord(nil, nil) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Equal(t, SystemAccountID, recNil.AccountID)
	assert.Equal(t, "PER-FALLBACK", recNil.PersonaID)
	assert.Equal(t, "peer-agent-1", recNil.AgentID)
	assert.Equal(t, "sess-env-1", recNil.SessionID)

	fullCtx := WithParentSessionID(WithHostSessionID(WithSessionID(bg, "sess-ctx-2"), "host-ctx-2"), "parent-ctx-2")
	recFull := BuildIdentityRecord(fullCtx, secCtx)
	assert.Equal(t, "ACC-AGENT-1", recFull.AccountID)
	assert.Equal(t, []string{"developer"}, recFull.Roles)
	assert.Equal(t, "PER-COMMUNITY-SOFTWARE-ENGINEER", recFull.PersonaID)
	assert.Equal(t, "sess-ctx-2", recFull.SessionID)
	assert.Equal(t, "host-ctx-2", recFull.HostSessionID)
	assert.Equal(t, "parent-ctx-2", recFull.ParentSessionID)

	// RBAC elevation helpers fail closed for unprivileged or unbound security contexts.
	assert.True(t, MayHardDeleteCoreWithoutReason(NewSystemSecurityContext()))
	assert.True(t, MayHardDeleteCoreWithoutReason(&SecurityContext{AccountID: "ACC-1", Permissions: []string{PermissionDeleteCore}}))
	assert.True(t, MayHardDeleteCoreWithoutReason(&SecurityContext{AccountID: "ACC-1", Permissions: []string{PermissionDeleteAll}}))
	assert.False(t, MayHardDeleteCoreWithoutReason(secCtx))

	assert.False(t, MaySweepObjectDraftPlane(&SecurityContext{AccountID: SystemAccountID}))
	assert.True(t, MaySweepObjectDraftPlane(&SecurityContext{AccountID: "ACC-1", Permissions: []string{PermissionDeleteObjectDraftPlane}}))
	assert.True(t, MaySweepObjectDraftPlane(&SecurityContext{AccountID: "ACC-1", Permissions: []string{PermissionDeleteAll}}))
	assert.False(t, MaySweepObjectDraftPlane(secCtx))
}

func TestLifecycleAndLLMContext_Boundaries(t *testing.T) {
	// WithTrustedLifecycleEvent and WithLifecycleBreakGlassExpiresAt handle nil and valid contexts.
	ev := TrustedLifecycleEvent{EventID: "EV-1", TargetID: "OBJ-1", FromState: "planned", ToState: "in_progress"}
	trustedCtx := WithTrustedLifecycleEvent(nil, ev) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.True(t, IsTrustedLifecycleEventTarget(trustedCtx, "OBJ-1"))
	assert.False(t, IsTrustedLifecycleEventTarget(stdcontext.Background(), "OBJ-1"))

	exp := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Second)
	bgCtx := WithLifecycleBreakGlassExpiresAt(nil, "", exp) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	gotExp, ok := GetLifecycleBreakGlassExpiry(bgCtx)
	require.True(t, ok)
	assert.Equal(t, exp, gotExp)

	// SecurityContext.GetLLMAPIKey / GetLLMBaseURL resolve ZQK-prefixed and generic provider env fallbacks cleanly.
	var nilSec *SecurityContext
	t.Setenv("ZQK_GEMINI_API_KEY", "zqk-gem-key")
	t.Setenv("GEMINI_API_KEY", "gem-key-1")
	assert.Equal(t, "zqk-gem-key", nilSec.GetLLMAPIKey("gemini"))
	t.Setenv("ZQK_GEMINI_API_KEY", "")
	assert.Equal(t, "gem-key-1", nilSec.GetLLMAPIKey("gemini"))
	t.Setenv("GEMINI_BASE_URL", "https://gemini.local")
	assert.Equal(t, "https://gemini.local", nilSec.GetLLMBaseURL("gemini"))

	t.Setenv("ZQK_QWEN_API_KEY", "zqk-qwen-key")
	t.Setenv("QWEN_API_KEY", "qwen-key-1")
	assert.Equal(t, "zqk-qwen-key", nilSec.GetLLMAPIKey("qwen"))
	t.Setenv("ZQK_QWEN_API_KEY", "")
	assert.Equal(t, "qwen-key-1", nilSec.GetLLMAPIKey("qwen"))

	t.Setenv("ZQK_QWEN_BASE_URL", "https://zqk-qwen.local")
	t.Setenv("QWEN_BASE_URL", "https://qwen.local")
	assert.Equal(t, "https://zqk-qwen.local", nilSec.GetLLMBaseURL("qwen"))
	t.Setenv("ZQK_QWEN_BASE_URL", "")
	assert.Equal(t, "https://qwen.local", nilSec.GetLLMBaseURL("qwen"))

	t.Setenv("ZQK_LLM_API_KEY", "zqk-generic-key")
	t.Setenv("LLM_API_KEY", "generic-llm-key")
	assert.Equal(t, "zqk-generic-key", nilSec.GetLLMAPIKey("other"))
	t.Setenv("ZQK_LLM_API_KEY", "")
	assert.Equal(t, "generic-llm-key", nilSec.GetLLMAPIKey("other"))

	t.Setenv("ZQK_LLM_BASE_URL", "https://zqk-llm.local")
	t.Setenv("LLM_BASE_URL", "https://llm.local")
	assert.Equal(t, "https://zqk-llm.local", nilSec.GetLLMBaseURL("other"))
	t.Setenv("ZQK_LLM_BASE_URL", "")
	assert.Equal(t, "https://llm.local", nilSec.GetLLMBaseURL("other"))
}

func TestContextMergeAndChain_Boundaries(t *testing.T) {
	t.Parallel()

	// SecurityContext.Merge precedence ordering and mismatched type boundaries.
	highSec := &SecurityContext{AccountID: "ACC-HIGH", precedence: PrecedenceUser}
	lowSec := &SecurityContext{AccountID: "ACC-LOW", precedence: PrecedenceDefault}
	assert.Equal(t, highSec, highSec.Merge(nil))
	assert.Equal(t, highSec, highSec.Merge(lowSec))
	assert.Equal(t, highSec, lowSec.Merge(highSec))

	storageHigh := &StorageContext{MaxPageSize: 100, DefaultPageSize: 20, MaxGroupSize: 0, precedence: PrecedenceUser}
	storageLow := &StorageContext{MaxPageSize: 50, DefaultPageSize: 10, MaxGroupSize: 15, precedence: PrecedenceDefault}
	assert.Equal(t, highSec, highSec.Merge(storageLow))

	mergedStorage, ok := storageHigh.Merge(storageLow).(*StorageContext)
	require.True(t, ok)
	assert.Equal(t, 100, mergedStorage.MaxPageSize)
	assert.Equal(t, 15, mergedStorage.MaxGroupSize)

	// CliInitializationContext.Merge yields to higher-precedence target.
	cliHigh := &CliInitializationContext{ProjectRoot: "/high", precedence: PrecedenceUser}
	cliLow := &CliInitializationContext{ProjectRoot: "/low", precedence: PrecedenceDefault}
	assert.Equal(t, cliHigh, cliLow.Merge(cliHigh))

	// LoggingContext Validate negative level and Merge(nil).
	negLevel := -1
	badLog := &LoggingContext{Profile: "cli", Level: &negLevel}
	assert.NotEmpty(t, badLog.Validate())
	assert.Equal(t, badLog, badLog.Merge(nil))

	// ContextChain nil processing, multi-append traversal, precedence sort swap, and invalid-node skipping.
	var nilChain *ContextChain
	resNil, errsNil := nilChain.ProcessBreadthFirst()
	assert.Nil(t, resNil)
	assert.Empty(t, errsNil)

	invalidSec := &SecurityContext{AccountID: "", precedence: PrecedenceUser}
	chain := NewContextChain(lowSec)
	chain.Append(highSec)
	chain.Append(invalidSec)
	merged, errs := chain.ProcessBreadthFirst()
	require.Len(t, errs, 1)
	assert.Equal(t, highSec, merged)
}

func TestContextNilAndFlag_Boundaries(t *testing.T) {
	t.Parallel()

	bg := stdcontext.Background()

	// Strict CAS required-fields flag round-trip and nil-context safety.
	assert.False(t, GetStrictCASRequiredFields(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	strictCtx := WithStrictCASRequiredFields(bg)
	assert.True(t, GetStrictCASRequiredFields(strictCtx))
	assert.False(t, GetStrictCASRequiredFields(bg))

	// Nil-context and missing-key safety across context getters and session setters.
	assert.Equal(t, CacheMode(""), GetCacheMode(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Equal(t, CacheMode(""), GetCacheMode(bg))
	assert.False(t, GetPromoteOnCreate(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.False(t, GetPromoteOnCreate(bg))
	assert.False(t, GetAllowCoreObjectDelete(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.False(t, GetAllowCoreObjectDelete(bg))
	assert.False(t, HasListCountSlotHeld(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.False(t, HasListCountSlotHeld(bg))
	assert.Empty(t, GetLifecycleProjectRoot(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Empty(t, GetLifecycleProjectRoot(bg))
	assert.False(t, GetBypassCache(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.False(t, GetBypassCache(bg))
	assert.Nil(t, GetLoggingContext(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Nil(t, GetLoggingContext(bg))
	assert.Nil(t, GetSecurityContext(nil)) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Nil(t, GetSecurityContext(bg))
	assert.False(t, IsLifecycleBreakGlass(nil))    //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	_, hasExp := GetLifecycleBreakGlassExpiry(nil) //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.False(t, hasExp)
	assert.False(t, MayHardDeleteCoreWithoutReason(nil))
	assert.False(t, MaySweepObjectDraftPlane(nil))

	sessCtx := WithSessionID(nil, "sess-nil") //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Equal(t, "sess-nil", GetSessionID(sessCtx))
	hostCtx := WithHostSessionID(nil, "host-nil") //nolint:staticcheck // SA1012: intentionally testing nil-context safety
	assert.Equal(t, "host-nil", GetHostSessionID(hostCtx))

	// ValidationContext precedence and depth are intentionally fixed (SetPrecedence / SetDepth are no-ops).
	vc := NewValidationContext("unit")
	vc.SetPrecedence(7)
	vc.SetDepth(3)
	assert.Equal(t, PrecedenceProject, vc.GetPrecedence())
	assert.Equal(t, DepthRoot, vc.GetDepth())
}
