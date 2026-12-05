// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package agent

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestEvaluateCAPStrictHealth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		payload      capStatusPayload
		wantErr      bool
		wantContains []string
	}{
		{
			name: "disabled CAP passes even when all unhealthy flags are set",
			payload: capStatusPayload{
				Enabled:          false,
				SchedulerRunning: false,
				HeartbeatOverdue: true,
				Quarantined:      true,
			},
			wantErr: false,
		},
		{
			name: "enabled and healthy passes",
			payload: capStatusPayload{
				Enabled:          true,
				SchedulerRunning: true,
				HeartbeatOverdue: false,
				Quarantined:      false,
			},
			wantErr: false,
		},
		{
			name: "enabled with stopped scheduler fails",
			payload: capStatusPayload{
				Enabled:          true,
				SchedulerRunning: false,
				HeartbeatOverdue: false,
				Quarantined:      false,
			},
			wantErr:      true,
			wantContains: []string{"CAP strict health check failed", "scheduler_running=false"},
		},
		{
			name: "enabled with overdue heartbeat fails",
			payload: capStatusPayload{
				Enabled:          true,
				SchedulerRunning: true,
				HeartbeatOverdue: true,
				Quarantined:      false,
			},
			wantErr:      true,
			wantContains: []string{"CAP strict health check failed", "heartbeat_overdue=true"},
		},
		{
			name: "enabled with quarantined stage fails",
			payload: capStatusPayload{
				Enabled:          true,
				SchedulerRunning: true,
				HeartbeatOverdue: false,
				Quarantined:      true,
			},
			wantErr:      true,
			wantContains: []string{"CAP strict health check failed", "quarantined=true"},
		},
		{
			name: "multiple simultaneous failures list all failing conditions",
			payload: capStatusPayload{
				Enabled:          true,
				SchedulerRunning: false,
				HeartbeatOverdue: true,
				Quarantined:      true,
				HealthWarning:    "CAP gate is armed but scheduler daemon is not running",
			},
			wantErr: true,
			wantContains: []string{
				"CAP strict health check failed",
				"scheduler_running=false",
				"heartbeat_overdue=true",
				"quarantined=true",
				"scheduler daemon is not running",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := evaluateCAPStrictHealth(tc.payload)
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, substr := range tc.wantContains {
				assert.Contains(t, err.Error(), substr)
			}
		})
	}
}

func TestCAPStatusCmd_StrictFlagRegistered(t *testing.T) {
	t.Parallel()

	cmd := NewCAPStatusCmd()
	f := cmd.Flags().Lookup(capFlagStrict)
	require.NotNil(t, f, "--strict flag must be registered on zqk agent cap status")
	assert.Equal(t, "bool", f.Value.Type())
	assert.Equal(t, "false", f.DefValue)
	assert.Equal(t, "Exit non-zero when CAP is enabled but unhealthy (scheduler stopped, heartbeat overdue, or quarantined)", f.Usage)
}

func TestCAPStatus_StrictFlagRendersOutputBeforeFailing(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_status_strict_test",
		SeedSchemaPlane: true,
	})
	root := proj.Root

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// 1. Disabled CAP with --strict renders JSON and exits cleanly (nil error).
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, cmd.Flags().Set(capFlagStrict, "true"))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.False(t, st.Enabled)
	}

	// 2. Armed CAP without a running scheduler renders output first, then fails under --strict.
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:       "claude_code",
		AgentID:      "tpm",
		DispatchMode: "headless",
	})
	require.NoError(t, err)

	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, cmd.Flags().Set(capFlagStrict, "true"))
		err := runCAPStatus(cmd, nil, proc)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "CAP strict health check failed")
		assert.Contains(t, err.Error(), "scheduler_running=false")

		// Verify normal JSON status payload was still rendered to stdout before returning error.
		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.True(t, st.Enabled)
		assert.False(t, st.SchedulerRunning)
	}
}
