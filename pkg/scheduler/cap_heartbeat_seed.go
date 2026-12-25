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

package scheduler

import (
	"context"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

const (
	capHeartbeatFieldTriggerType   = "trigger_type"
	capHeartbeatFieldEnabled       = "enabled"
	capHeartbeatFieldExecutionMode = "execution_mode"
	capHeartbeatFieldCategory      = "category"

	capHeartbeatTriggerTypeTimer      = "timer"
	capHeartbeatExecutionModeReusable = "reusable"
)

// CAPHeartbeatJobInfo summarizes the live SCH-cap-heartbeat scheduler_job object.
type CAPHeartbeatJobInfo struct {
	ID           string
	Enabled      bool
	ScheduleExpr string
	LastRunAt    string
	NextRunAt    string
	Present      bool
}

// EnsureCapHeartbeatJob idempotently ensures SCH-cap-heartbeat exists and is enabled
// in kernel storage without overwriting user schedule customizations.
func EnsureCapHeartbeatJob(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
	projectRoot string,
) (CAPHeartbeatJobInfo, error) {
	if sp == nil {
		return CAPHeartbeatJobInfo{}, nil
	}

	existing, sec, err := readCapSchedulerJobObject(ctx, sec, sp, CapHeartbeatJobID)
	if err == nil && existing != nil {
		info := extractCAPHeartbeatJobInfo(existing)
		updates := map[string]any{}
		if !info.Enabled {
			updates[capHeartbeatFieldEnabled] = true
			info.Enabled = true
		}
		if _, hasMax := existing[objects.FieldKeyMaxRuntimeSeconds]; !hasMax {
			updates[objects.FieldKeyMaxRuntimeSeconds] = DefaultCapHeartbeatMaxRuntimeSeconds
		}
		if len(updates) > 0 {
			if err := sp.Update(ctx, sec, CapHeartbeatJobID, updates); err != nil {
				return CAPHeartbeatJobInfo{}, err
			}
			notifyCapSchedulerJobMutation(ctx, sp, projectRoot)
		}
		return info, nil
	}

	jobObj := map[string]any{
		objects.FieldKeyID:                 CapHeartbeatJobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:              CapHeartbeatJobTitle,
		objects.FieldKeyDescription:        CapHeartbeatJobDescription,
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            JobTypeCapHeartbeat,
		capHeartbeatFieldTriggerType:       capHeartbeatTriggerTypeTimer,
		objects.FieldKeyScheduleExpression: DefaultCapHeartbeatScheduleExpr,
		objects.FieldKeyMaxRuntimeSeconds:  DefaultCapHeartbeatMaxRuntimeSeconds,
		capHeartbeatFieldEnabled:           true,
		capHeartbeatFieldExecutionMode:     capHeartbeatExecutionModeReusable,
		capHeartbeatFieldCategory:          CapHeartbeatJobCategory,
		objects.FieldKeyNamespaceID:        CapHeartbeatJobNamespaceID,
	}
	if err := sp.Create(ctx, sec, jobObj); err != nil {
		return CAPHeartbeatJobInfo{}, err
	}
	notifyCapSchedulerJobMutation(ctx, sp, projectRoot)

	return CAPHeartbeatJobInfo{
		ID:           CapHeartbeatJobID,
		Enabled:      true,
		ScheduleExpr: DefaultCapHeartbeatScheduleExpr,
		Present:      true,
	}, nil
}

// EnableCapOrchestratorJobIfPresent re-enables SCH-cap-orchestrator when it exists in
// kernel storage. Missing jobs are treated as a graceful no-op so projects that only
// seed SCH-cap-heartbeat are unaffected.
func EnableCapOrchestratorJobIfPresent(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
	projectRoot string,
) (CAPHeartbeatJobInfo, error) {
	return setCapSchedulerJobEnabledIfPresent(ctx, sec, sp, projectRoot, CapOrchestratorJobID, true)
}

// DisableCapSchedulerJobs disables both SCH-cap-heartbeat and SCH-cap-orchestrator
// when present in kernel storage so `zqk agent cap stop` keeps scheduler state in sync
// with the CAP gate. Missing or already-disabled jobs are treated as graceful no-ops.
func DisableCapSchedulerJobs(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
	projectRoot string,
) error {
	if sp == nil {
		return nil
	}
	for _, jobID := range []string{CapHeartbeatJobID, CapOrchestratorJobID} {
		if _, err := setCapSchedulerJobEnabledIfPresent(ctx, sec, sp, projectRoot, jobID, false); err != nil {
			return err
		}
	}
	return nil
}

func setCapSchedulerJobEnabledIfPresent(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
	projectRoot string,
	jobID string,
	enabled bool,
) (CAPHeartbeatJobInfo, error) {
	if sp == nil {
		return CAPHeartbeatJobInfo{}, nil
	}

	existing, sec, err := readCapSchedulerJobObject(ctx, sec, sp, jobID)
	if err != nil || existing == nil {
		logging.LogSwallowedError(err)
		return CAPHeartbeatJobInfo{}, nil
	}

	info := extractCAPSchedulerJobInfo(existing, jobID)
	if info.Enabled == enabled {
		return info, nil
	}
	if err := sp.Update(ctx, sec, jobID, map[string]any{
		capHeartbeatFieldEnabled: enabled,
	}); err != nil {
		return CAPHeartbeatJobInfo{}, err
	}
	notifyCapSchedulerJobMutation(ctx, sp, projectRoot)
	info.Enabled = enabled
	return info, nil
}

func readCapSchedulerJobObject(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
	jobID string,
) (map[string]any, *pkgctx.SecurityContext, error) {
	if sec == nil {
		sec = pkgctx.NewSystemSecurityContext()
	}
	existing, err := sp.Read(ctx, sec, jobID)
	return existing, sec, err
}

func notifyCapSchedulerJobMutation(ctx context.Context, sp storagepkg.ObjectStorageProvider, projectRoot string) {
	logging.LogSwallowedError(storagepkg.EnsureCLIObjectMutationVisibleForProvider(ctx, sp, projectRoot, []string{objects.KindSchedulerJob}))
}

// CAP stage driver identifiers reported by status telemetry and heartbeat evaluation.
const (
	CAPStageDriverOrchestrator = "cap_orchestrator"
	CAPStageDriverHeartbeat    = "cap_heartbeat"
	CAPStageDriverNone         = "none"
)

// InspectCapHeartbeatJob reads SCH-cap-heartbeat from kernel storage without mutating it.
func InspectCapHeartbeatJob(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
) CAPHeartbeatJobInfo {
	return inspectCAPSchedulerJob(ctx, sec, sp, CapHeartbeatJobID)
}

// InspectCapOrchestratorJob reads SCH-cap-orchestrator from kernel storage without mutating it.
func InspectCapOrchestratorJob(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
) CAPHeartbeatJobInfo {
	return inspectCAPSchedulerJob(ctx, sec, sp, CapOrchestratorJobID)
}

// ResolveCAPStageDriver determines which scheduler job actively drives CAP stage progression.
func ResolveCAPStageDriver(hb, orch CAPHeartbeatJobInfo) string {
	if orch.Present && orch.Enabled {
		return CAPStageDriverOrchestrator
	}
	if hb.Present && hb.Enabled {
		return CAPStageDriverHeartbeat
	}
	return CAPStageDriverNone
}

func inspectCAPSchedulerJob(
	ctx context.Context,
	sec *pkgctx.SecurityContext,
	sp storagepkg.ObjectStorageProvider,
	jobID string,
) CAPHeartbeatJobInfo {
	if sp == nil {
		return CAPHeartbeatJobInfo{}
	}
	existing, _, err := readCapSchedulerJobObject(ctx, sec, sp, jobID)
	if err != nil || existing == nil {
		return CAPHeartbeatJobInfo{}
	}
	return extractCAPSchedulerJobInfo(existing, jobID)
}

func extractCAPHeartbeatJobInfo(obj map[string]any) CAPHeartbeatJobInfo {
	return extractCAPSchedulerJobInfo(obj, CapHeartbeatJobID)
}

func extractCAPSchedulerJobInfo(obj map[string]any, fallbackID string) CAPHeartbeatJobInfo {
	id, _ := obj[objects.FieldKeyID].(string)
	if strings.TrimSpace(id) == emptyValue {
		id = fallbackID
	}
	enabled, _ := obj[capHeartbeatFieldEnabled].(bool)
	scheduleExpr, _ := obj[objects.FieldKeyScheduleExpression].(string)
	lastRunAt, _ := obj[objects.FieldKeyLastRunAt].(string)
	nextRunAt, _ := obj[objects.FieldKeyNextRunAt].(string)
	return CAPHeartbeatJobInfo{
		ID:           strings.TrimSpace(id),
		Enabled:      enabled,
		ScheduleExpr: strings.TrimSpace(scheduleExpr),
		LastRunAt:    strings.TrimSpace(lastRunAt),
		NextRunAt:    strings.TrimSpace(nextRunAt),
		Present:      true,
	}
}
