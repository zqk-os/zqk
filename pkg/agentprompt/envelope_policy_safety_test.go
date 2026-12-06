// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package agentprompt

import (
	"context"
	"strings"
	"testing"
)

func TestFormatHTMLCommentLine_RejectsCommentTerminatorInjection(t *testing.T) {
	_, err := FormatHTMLCommentLine(Envelope{
		Schema:        SchemaV1,
		AttentionMode: "test --> injected",
	})
	if err == nil || !strings.Contains(err.Error(), "-->") {
		t.Fatalf("expected HTML comment terminator rejection error, got: %v", err)
	}
}

func TestPolicyEnforcement_NilGuards(t *testing.T) {
	enf, err := LoadActivePolicies(context.Background(), nil, nil)
	if err != nil || enf == nil || len(enf.ActivePolicies) != 0 {
		t.Fatalf("expected empty PolicyEnforcement for nil storage, got enf=%+v err=%v", enf, err)
	}

	var nilEnf *PolicyEnforcement
	if s := nilEnf.GeneratePromptSectionRefs(); !strings.Contains(s, "Policy Compliance") {
		t.Fatalf("unexpected refs section for nil receiver: %q", s)
	}
	if s := nilEnf.GeneratePromptSectionBodies(); !strings.Contains(s, "No active policies found") {
		t.Fatalf("unexpected bodies section for nil receiver: %q", s)
	}
}
