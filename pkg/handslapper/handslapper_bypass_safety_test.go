// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package handslapper

import (
	"context"
	"testing"
)

func TestMonitorCommand_NilServiceAndBypassHardening(t *testing.T) {
	t.Parallel()

	var nilSvc *Service
	if err := nilSvc.MonitorCommand(context.Background(), "agent-nil", "grep foo bar"); err != nil {
		t.Fatalf("expected nil error on nil service, got %v", err)
	}

	svc := NewService(true)
	blocked := []string{
		"/usr/bin/grep -rn foo .",
		"/bin/cat README.md",
		"/usr/bin/find . -name '*.go'",
		"./sed -i 's/a/b/' file",
		"echo hi|grep hi",
		"true;cat /etc/hosts",
		"true&&ls -la",
		"echo $(grep foo bar)",
		"echo `cat README.md`",
	}
	for _, cmd := range blocked {
		if err := svc.MonitorCommand(context.Background(), "agent-bypass-test", cmd); err == nil {
			t.Errorf("expected command %q to be blocked in strict mode, got nil", cmd)
		}
	}
}
