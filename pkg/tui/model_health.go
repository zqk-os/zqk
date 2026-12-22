package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/tray"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	fdHooksMu           sync.RWMutex
	probeProcessFDUsage = resourcehygiene.GetProcessFDUsage
)

// SetFDUsageProbeForTest overrides process FD probing in RefreshHealth for deterministic tests.
func SetFDUsageProbeForTest(fn func() (int, int, error)) func() {
	fdHooksMu.Lock()
	prev := probeProcessFDUsage
	if fn != nil {
		probeProcessFDUsage = fn
	} else {
		probeProcessFDUsage = resourcehygiene.GetProcessFDUsage
	}
	fdHooksMu.Unlock()
	return func() {
		fdHooksMu.Lock()
		probeProcessFDUsage = prev
		fdHooksMu.Unlock()
	}
}

// RefreshHealth loads the zero-cost validation cache snapshot, tray shortcuts, and resource hygiene.
// Honest/unknown reporting only — no synthetic HEALTHY defaults (F-OBS-009).
func (m *UIModel) RefreshHealth() {
	if m.ProjectRoot == "" {
		return
	}

	// 1. Initialize Action Center items from Tray manifest + native scheduler bindings
	if len(m.ActionItems) == 0 {
		trayEntries, _ := tray.Load(m.ProjectRoot)
		keyMap := []string{"c", "a", "w", "d", "p", "m", "s", "b"}
		keyIdx := 0

		// Priority well-known actions
		defaultActions := []struct {
			name  string
			desc  string
			jobID string
		}{
			{"Quick Cache Check", "Trigger non-blocking validation scan via scheduler", schedulerpkg.DefaultCachePrewarmJobID},
			{"Auto-Fix Batch", "Execute batch remediation of auto-fixable issues", "SCH-autofix-run"},
			{"Workflow What's Next", "Run autonomous priority plan discovery", "SCH-cap-orchestrator"},
			{"Regression Test Suite", "Run full regression test matrix via scheduler", "SCH-passive-test-sweeper"},
			{"Events Aggregation", "Aggregate events and flush journal buffers", schedulerpkg.SchedulerEventsAggregationJobID},
			{"Maintenance WAL Cycle", "Trigger storage maintenance & WAL retention cycle", schedulerpkg.MaintenanceWALTriggerJobID},
		}

		var items []ActionCenterItem
		for _, da := range defaultActions {
			key := ""
			if keyIdx < len(keyMap) {
				key = keyMap[keyIdx]
				keyIdx++
			}
			items = append(items, ActionCenterItem{
				Key:         key,
				Name:        da.name,
				Description: da.desc,
				JobID:       da.jobID,
			})
		}

		// Also incorporate custom entries from user tray if any
		for _, te := range trayEntries {
			if te.IsDefault {
				continue
			}
			if keyIdx >= len(keyMap) {
				break
			}
			items = append(items, ActionCenterItem{
				Key:         keyMap[keyIdx],
				Name:        te.Name,
				Description: te.Description,
				JobID:       "SCH-tray-" + te.Name,
			})
			keyIdx++
		}
		m.ActionItems = items
	}

	// 1b. Update live status of triggered Action Center items
	for i := range m.ActionItems {
		item := &m.ActionItems[i]
		if !item.IsTriggered {
			continue
		}

		// Check if still in trigger queue
		inQueue := false
		tq := schedulerpkg.NewJobTriggerQueue(m.ProjectRoot)
		if pending, pErr := tq.PeekTriggerRequests(); pErr == nil {
			for _, pr := range pending {
				if pr.JobID == item.JobID {
					inQueue = true
					break
				}
			}
		}

		if inQueue {
			item.Status = "enqueued"
			continue
		}

		// Dequeued by scheduler — inspect scheduler diagnostics log for outcome
		statusFound := false
		diagPath := filepath.Join(m.ProjectRoot, paths.ProjectDataDir, paths.SchedulerDir, "diagnostics.jsonl")
		if data, dErr := fileutil.ReadFile(diagPath); dErr == nil && len(data) > 0 {
			scanData := data
			if len(scanData) > 262144 {
				scanData = scanData[len(scanData)-262144:]
			}
			lines := strings.Split(string(scanData), "\n")
			for j := len(lines) - 1; j >= 0; j-- {
				line := strings.TrimSpace(lines[j])
				if line == "" || !strings.Contains(line, item.JobID) {
					continue
				}
				var ev struct {
					Status      string `json:"status"`
					EventType   string `json:"event_type"`
					JobID       string `json:"job_id"`
					OperationID string `json:"operation_id"`
				}
				if json.Unmarshal([]byte(line), &ev) == nil {
					match := ev.JobID == item.JobID || strings.Contains(ev.OperationID, item.JobID) || strings.Contains(line, item.JobID)
					if match {
						if ev.Status == "completed" || ev.EventType == "scheduler_job_completed" {
							item.Status = "completed"
							statusFound = true
							break
						} else if ev.Status == "failed" || ev.EventType == "scheduler_job_failed" {
							item.Status = "failed"
							statusFound = true
							break
						} else if ev.Status == "started" || ev.EventType == "scheduler_job_started" || ev.EventType == "trigger_queue_processing" {
							item.Status = "processing"
							statusFound = true
							break
						}
					}
				}
			}
		}

		if !statusFound {
			if !item.TriggeredAt.IsZero() && time.Since(item.TriggeredAt) < 3*time.Second {
				item.Status = "processing"
			} else {
				item.Status = "completed"
			}
		}
	}

	// 2. Read validation_cache.json snapshot (< 3ms, zero validation overhead)
	cachePath := filepath.Join(m.ProjectRoot, paths.ProjectDataDir, paths.CacheDir, paths.ValidationCacheFile)
	data, err := fileutil.ReadFile(cachePath)
	var violations []HealthViolationRow
	var t1, t2, t3, autoFixCount int
	var updatedTime time.Time

	if err == nil && len(data) > 0 {
		var cacheFile struct {
			Version string    `json:"version"`
			Updated time.Time `json:"updated"`
			ByKind  map[string]struct {
				PathPrefix string `json:"path_prefix"`
				Entries    []struct {
					ID          string `json:"id"`
					Path        string `json:"path"`
					ValidatedBy string `json:"validated_by"`
					Issues      []struct {
						Tier        int       `json:"tier"`
						Category    string    `json:"category"`
						Message     string    `json:"message"`
						AutoFixable bool      `json:"auto_fixable"`
						DetectedAt  time.Time `json:"detected_at"`
					} `json:"issues"`
				} `json:"entries"`
			} `json:"by_kind"`
		}

		if jErr := json.Unmarshal(data, &cacheFile); jErr == nil {
			updatedTime = cacheFile.Updated
			for kind, bucket := range cacheFile.ByKind {
				for _, entry := range bucket.Entries {
					for _, iss := range entry.Issues {
						var sev string
						switch iss.Tier {
						case 1:
							sev = "BLOCKER"
							t1++
						case 2:
							sev = "WARN"
							t2++
						case 3:
							sev = "NOTICE"
							t3++
						default:
							sev = "INFO"
						}
						if iss.AutoFixable {
							autoFixCount++
						}

						fullPath := entry.Path
						if bucket.PathPrefix != "" && !strings.HasPrefix(fullPath, bucket.PathPrefix) {
							fullPath = filepath.Join(bucket.PathPrefix, fullPath)
						}

						violations = append(violations, HealthViolationRow{
							Tier:        iss.Tier,
							Severity:    sev,
							Kind:        kind,
							ObjectID:    entry.ID,
							Category:    iss.Category,
							Message:     iss.Message,
							AutoFixable: iss.AutoFixable,
							Path:        fullPath,
						})
					}
				}
			}
		}
	}

	// Sort violations: Tier 1 first, then Tier 2, then Tier 3
	sort.Slice(violations, func(i, j int) bool {
		if violations[i].Tier != violations[j].Tier {
			return violations[i].Tier < violations[j].Tier
		}
		return violations[i].ObjectID < violations[j].ObjectID
	})
	m.HealthViolations = violations

	// Freshness calculation
	cacheValid := !updatedTime.IsZero()
	freshness := "N/A"
	if cacheValid {
		age := time.Since(updatedTime)
		if age > 15*time.Minute {
			freshness = fmt.Sprintf("STALE (%dm ago)", int(age.Minutes()))
		} else {
			freshness = fmt.Sprintf("FRESH (%dm ago)", int(age.Minutes()))
		}
	}

	status := "UNKNOWN"
	if t1 > 0 {
		status = "BLOCKED"
	} else if t2 > 0 {
		status = "ATTENTION"
	} else if t3 > 0 {
		status = "NOTICE"
	} else if cacheValid {
		status = "HEALTHY"
	}

	staleLocks := -1
	staleLocksKnown := false
	openFDs := -1
	maxFDs := -1
	storFiles := m.Hygiene.ProcessObjectCount
	storSizeStr := "N/A"

	if m.TSDB != nil && m.TSDB.HygieneStats.MaxFileDescriptors > 0 {
		h := m.TSDB.HygieneStats
		staleLocks = h.StaleLocksCount
		staleLocksKnown = true
		openFDs = h.OpenFileDescriptors
		maxFDs = h.MaxFileDescriptors
		storFiles = h.TotalStorageFiles
		if strings.TrimSpace(h.StorageSizeStr) != "" {
			storSizeStr = h.StorageSizeStr
		}
	} else {
		if m.TSDB != nil && strings.TrimSpace(m.TSDB.HygieneStats.StorageSizeStr) != "" {
			storFiles = m.TSDB.HygieneStats.TotalStorageFiles
			storSizeStr = m.TSDB.HygieneStats.StorageSizeStr
		}
		fdHooksMu.RLock()
		fdProbe := probeProcessFDUsage
		fdHooksMu.RUnlock()
		if curOpen, curMax, fdErr := fdProbe(); fdErr == nil && curOpen >= 0 && curMax > 0 {
			openFDs = curOpen
			maxFDs = curMax
		}
	}

	// 3. Query Daemon Process Group Overseer & Managed Daemons (< 5ms)
	var daemonRows []DaemonHealthRow
	overseerRunning := false
	var overseerState string
	daemonsRunning := 0
	daemonsTotal := 0

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	probe := overseer.ProbeOverseerStatus(ctx, m.ProjectRoot, "")
	cancel()

	switch probe.State {
	case overseer.OverseerStateRunning:
		overseerRunning = true
		overseerState = "ACTIVE"
		if probe.IPCError != "" && len(probe.Daemons) == 0 {
			daemonRows, daemonsTotal = loadRegistryDaemonRows(m.ProjectRoot, "unknown", "UNKNOWN", "N/A")
		} else {
			daemonsTotal = len(probe.Daemons)
			for _, d := range probe.Daemons {
				statusStr, uptimeStr := formatDaemonStatus(d)
				if d.ActualState == overseer.ActualStateRunning {
					daemonsRunning++
				}
				daemonRows = append(daemonRows, DaemonHealthRow{
					Name:         d.Name,
					DesiredState: string(d.DesiredState),
					ActualState:  string(d.ActualState),
					PID:          d.PID,
					PGID:         d.PGID,
					RestartCount: d.RestartCount,
					Uptime:       uptimeStr,
					Status:       statusStr,
				})
			}
		}
	case overseer.OverseerStateUnverifiable:
		overseerRunning = false
		overseerState = "UNKNOWN"
		daemonRows, daemonsTotal = loadRegistryDaemonRows(m.ProjectRoot, "unknown", "UNKNOWN", "N/A")
	default:
		overseerRunning = false
		overseerState = "STANDBY"
		daemonRows, daemonsTotal = loadRegistryDaemonRows(m.ProjectRoot, string(overseer.ActualStateStopped), "STOPPED", "--")
	}

	sort.Slice(daemonRows, func(i, j int) bool {
		return daemonRows[i].Name < daemonRows[j].Name
	})
	m.DaemonHealth = daemonRows

	m.HealthSummary = HealthSummary{
		LastChecked:      updatedTime,
		CheckFreshness:   freshness,
		OverallStatus:    status,
		TotalViolations:  len(violations),
		Tier1Count:       t1,
		Tier2Count:       t2,
		Tier3Count:       t3,
		AutoFixableCount: autoFixCount,
		StaleLocksCount:  staleLocks,
		StaleLocksKnown:  staleLocksKnown,
		StorageFiles:     storFiles,
		StorageSizeStr:   storSizeStr,
		OpenFileDesc:     openFDs,
		MaxFileDesc:      maxFDs,
		OverseerRunning:  overseerRunning,
		OverseerState:    overseerState,
		DaemonsRunning:   daemonsRunning,
		DaemonsTotal:     daemonsTotal,
	}
}

func formatDaemonStatus(d overseer.DaemonStatus) (string, string) {
	switch d.ActualState {
	case overseer.ActualStateRunning:
		uptimeStr := "N/A"
		if !d.StartedAt.IsZero() {
			uptimeStr = time.Since(d.StartedAt).Round(time.Second).String()
		}
		return "HEALTHY", uptimeStr
	case overseer.ActualStateBackoff:
		return "BACKOFF", "--"
	case overseer.ActualStateCrashed:
		return "CRASHED", "--"
	case overseer.ActualStateStopped:
		return "STOPPED", "--"
	default:
		return "UNKNOWN", "N/A"
	}
}

func loadRegistryDaemonRows(projectRoot, actualState, status, uptime string) ([]DaemonHealthRow, int) {
	regPath := overseer.DefaultRegistryPath(projectRoot)
	reg := overseer.NewRegistry(regPath)
	if reg.Load() != nil {
		return nil, 0
	}
	daemons := reg.List()
	rows := make([]DaemonHealthRow, 0, len(daemons))
	for _, spec := range daemons {
		rows = append(rows, DaemonHealthRow{
			Name:         spec.Name,
			DesiredState: string(spec.DesiredState),
			ActualState:  actualState,
			PID:          0,
			PGID:         0,
			RestartCount: 0,
			Uptime:       uptime,
			Status:       status,
		})
	}
	return rows, len(daemons)
}
