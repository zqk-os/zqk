package container

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// DefaultCPULimit is the default CPU quota applied to container.run executions.
	DefaultCPULimit = 2.0
	// DefaultMemoryLimit is the default memory cap applied to container.run executions.
	DefaultMemoryLimit = "1g"
	// DefaultPidsLimit is the default PID limit applied to container.run executions.
	DefaultPidsLimit = 256

	// ProfileNetworkNone disables container networking completely.
	ProfileNetworkNone = "none"
	// ProfileNetworkIsolatedBuild selects the isolated build network profile.
	ProfileNetworkIsolatedBuild = "isolated-build"
	// ProfileNetworkEgressRestricted selects the egress-restricted network profile.
	ProfileNetworkEgressRestricted = "egress-restricted"

	// ArgNetworkProfile selects a named network profile from Config.NetworkProfiles.
	ArgNetworkProfile = "network_profile"
	// ArgCPUs requests a CPU quota (clamped to adapter/grant ceiling).
	ArgCPUs = "cpus"
	// ArgMemory requests a memory limit (clamped to adapter/grant ceiling).
	ArgMemory = "memory"
	// ArgPidsLimit requests a PIDs limit (clamped to adapter/grant ceiling).
	ArgPidsLimit = "pids_limit"
	// ArgReadOnlyRootfs enables --read-only root filesystem mode.
	ArgReadOnlyRootfs = "read_only_rootfs"

	constraintMaxCPUs         = "max_cpus"
	constraintMaxMemory       = "max_memory"
	constraintMaxPidsLimit    = "max_pids_limit"
	constraintReadOnlyRootfs  = "read_only_rootfs"
	defaultCleanupTimeout     = 10 * time.Second
	staleRecordFieldSeparator = "|"
	bytesPerKiB               = 1024
	bytesPerMiB               = 1024 * 1024
	bytesPerGiB               = 1024 * 1024 * 1024
)

// ResourceLimits defines container resource ceilings and defaults enforced on container.run.
type ResourceLimits struct {
	CPUs           float64
	Memory         string
	PidsLimit      int
	ReadOnlyRootfs bool
}

// DefaultResourceLimits returns safe fail-closed default resource limits for container runs.
func DefaultResourceLimits() ResourceLimits {
	return ResourceLimits{
		CPUs:           DefaultCPULimit,
		Memory:         DefaultMemoryLimit,
		PidsLimit:      DefaultPidsLimit,
		ReadOnlyRootfs: false,
	}
}

// DefaultNetworkProfiles returns the default allowlisted named network profiles.
func DefaultNetworkProfiles() map[string]string {
	return map[string]string{
		ProfileNetworkNone:             ProfileNetworkNone,
		ProfileNetworkIsolatedBuild:    ProfileNetworkIsolatedBuild,
		ProfileNetworkEgressRestricted: ProfileNetworkEgressRestricted,
	}
}

// CleanupResult summarizes objects removed by a labelled-only cleanup operation.
type CleanupResult struct {
	ContainersRemoved   int
	ImagesRemoved       int
	RemovedContainerIDs []string
	RemovedImageIDs     []string
}

// ParseMemoryBytes parses an OCI memory limit string (e.g. "512m", "2g", "1048576") into bytes.
func ParseMemoryBytes(raw string) (int64, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == emptyStr {
		return 0, &broker.ConstraintViolationError{
			Constraint: "memory",
			Detail:     "memory limit must not be empty",
		}
	}

	multiplier := int64(1)
	numPart := s
	switch {
	case strings.HasSuffix(s, "gi") || strings.HasSuffix(s, "gb"):
		multiplier = bytesPerGiB
		numPart = s[:len(s)-2]
	case strings.HasSuffix(s, "g"):
		multiplier = bytesPerGiB
		numPart = s[:len(s)-1]
	case strings.HasSuffix(s, "mi") || strings.HasSuffix(s, "mb"):
		multiplier = bytesPerMiB
		numPart = s[:len(s)-2]
	case strings.HasSuffix(s, "m"):
		multiplier = bytesPerMiB
		numPart = s[:len(s)-1]
	case strings.HasSuffix(s, "ki") || strings.HasSuffix(s, "kb"):
		multiplier = bytesPerKiB
		numPart = s[:len(s)-2]
	case strings.HasSuffix(s, "k"):
		multiplier = bytesPerKiB
		numPart = s[:len(s)-1]
	case strings.HasSuffix(s, "b"):
		numPart = s[:len(s)-1]
	}

	val, err := strconv.ParseInt(strings.TrimSpace(numPart), 10, 64)
	if err != nil || val <= 0 {
		return 0, &broker.ConstraintViolationError{
			Constraint: "memory",
			Detail:     fmt.Sprintf("invalid memory limit %q", raw),
		}
	}
	if val > (1<<62)/multiplier {
		return 0, &broker.ConstraintViolationError{
			Constraint: "memory",
			Detail:     fmt.Sprintf("memory limit %q overflows int64", raw),
		}
	}
	return val * multiplier, nil
}

// ClampResourceLimits clamps requested limits against ceiling so no execution can exceed the ceiling.
func ClampResourceLimits(requested, ceiling ResourceLimits) (ResourceLimits, error) {
	effCeiling := normalizeCeiling(ceiling)
	ceilingMemBytes, err := ParseMemoryBytes(effCeiling.Memory)
	if err != nil {
		return ResourceLimits{}, err
	}

	out := ResourceLimits{
		CPUs:           effCeiling.CPUs,
		Memory:         effCeiling.Memory,
		PidsLimit:      effCeiling.PidsLimit,
		ReadOnlyRootfs: effCeiling.ReadOnlyRootfs || requested.ReadOnlyRootfs,
	}

	if requested.CPUs < 0 {
		return ResourceLimits{}, &broker.ConstraintViolationError{
			Constraint: "cpus",
			Detail:     fmt.Sprintf("cpus must be positive, got %g", requested.CPUs),
		}
	}
	if requested.CPUs > 0 && requested.CPUs < effCeiling.CPUs {
		out.CPUs = requested.CPUs
	}

	if reqMem := strings.TrimSpace(requested.Memory); reqMem != emptyStr {
		reqBytes, memErr := ParseMemoryBytes(reqMem)
		if memErr != nil {
			return ResourceLimits{}, memErr
		}
		if reqBytes < ceilingMemBytes {
			out.Memory = reqMem
		}
	}

	if requested.PidsLimit < 0 {
		return ResourceLimits{}, &broker.ConstraintViolationError{
			Constraint: "pids_limit",
			Detail:     fmt.Sprintf("pids_limit must be positive, got %d", requested.PidsLimit),
		}
	}
	if requested.PidsLimit > 0 && requested.PidsLimit < effCeiling.PidsLimit {
		out.PidsLimit = requested.PidsLimit
	}

	return out, nil
}

// ResolveNetworkProfile maps a requested network profile name through profiles fail-closed,
// unconditionally refusing "host" or any unknown profile.
func ResolveNetworkProfile(requested string, profiles map[string]string) (string, error) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == emptyStr {
		return emptyStr, nil
	}
	lower := strings.ToLower(trimmed)
	if lower == "host" || lower == "ns:host" || strings.HasPrefix(lower, "host:") {
		return emptyStr, &broker.ConstraintViolationError{
			Constraint: "namespace",
			Detail:     fmt.Sprintf("host network %q is unconditionally forbidden", requested),
		}
	}

	effectiveProfiles := profiles
	if len(effectiveProfiles) == 0 {
		effectiveProfiles = DefaultNetworkProfiles()
	}

	for name, target := range effectiveProfiles {
		if strings.EqualFold(strings.TrimSpace(name), trimmed) {
			resolved := strings.TrimSpace(target)
			resolvedLower := strings.ToLower(resolved)
			if resolved == emptyStr || resolvedLower == "host" || resolvedLower == "ns:host" || strings.HasPrefix(resolvedLower, "host:") {
				return emptyStr, &broker.ConstraintViolationError{
					Constraint: "network_profile",
					Detail:     fmt.Sprintf("network profile %q resolves to forbidden target %q", requested, resolved),
				}
			}
			return resolved, nil
		}
	}

	return emptyStr, &broker.ConstraintViolationError{
		Constraint: "network_profile",
		Detail:     fmt.Sprintf("unknown network profile %q (fail-closed)", requested),
	}
}

// ResolveEffectiveLimits computes the clamped ResourceLimits from adapter ceiling, optional
// grant constraint ceilings, and per-request arguments.
func ResolveEffectiveLimits(cfgCeiling ResourceLimits, grantConstraints, reqArgs map[string]any) (ResourceLimits, error) {
	ceiling := normalizeCeiling(cfgCeiling)

	if len(grantConstraints) > 0 {
		grantLimits, err := extractLimitsFromMap(grantConstraints, constraintMaxCPUs, constraintMaxMemory, constraintMaxPidsLimit, constraintReadOnlyRootfs)
		if err != nil {
			return ResourceLimits{}, err
		}
		ceiling, err = ClampResourceLimits(grantLimits, ceiling)
		if err != nil {
			return ResourceLimits{}, err
		}
	}

	reqLimits, err := extractLimitsFromMap(reqArgs, ArgCPUs, ArgMemory, ArgPidsLimit, ArgReadOnlyRootfs)
	if err != nil {
		return ResourceLimits{}, err
	}
	return ClampResourceLimits(reqLimits, ceiling)
}

// CleanupRequest removes ONLY containers and images matching BOTH zqk.request_id=<requestID>
// AND zqk.principal=<principal>. It refuses blank identities fail-closed and never runs prune.
func (a *ContainerRuntimeAdapter) CleanupRequest(ctx context.Context, requestID, principal string) (CleanupResult, error) {
	if a == nil {
		return CleanupResult{}, errfmt.Errorf("container adapter is nil")
	}
	reqID := strings.TrimSpace(requestID)
	princ := strings.TrimSpace(principal)
	if reqID == emptyStr || princ == emptyStr {
		return CleanupResult{}, &broker.ConstraintViolationError{
			Constraint: "cleanup_identity",
			Detail:     "cleanup requires non-empty request_id and principal (fail-closed)",
		}
	}
	if strings.ContainsAny(reqID, " \t\r\n=;|&$`<>") || strings.ContainsAny(princ, " \t\r\n=;|&$`<>") {
		return CleanupResult{}, &broker.ConstraintViolationError{
			Constraint: "cleanup_identity",
			Detail:     "cleanup request_id and principal must not contain whitespace or control characters",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	reqFilter := fmt.Sprintf("label=%s=%s", LabelRequestID, reqID)
	princFilter := fmt.Sprintf("label=%s=%s", LabelPrincipal, princ)

	var out CleanupResult

	// 1. List and remove ONLY containers carrying BOTH request_id and principal labels.
	psRes, err := a.runner.Run(ctx, a.binary, []string{
		"ps", "-a", "-q",
		"--filter", reqFilter,
		"--filter", princFilter,
	}, emptyStr, nil)
	if err != nil {
		return out, errfmt.Newf("list labelled containers for request %s", reqID).Wrap(err)
	}
	containerIDs := parseNonEmptyLines(psRes.Stdout)
	if len(containerIDs) > 0 {
		rmArgs := append([]string{"rm", "-f"}, containerIDs...)
		if _, rmErr := a.runner.Run(ctx, a.binary, rmArgs, emptyStr, nil); rmErr != nil {
			return out, errfmt.Newf("remove labelled containers for request %s", reqID).Wrap(rmErr)
		}
		out.ContainersRemoved = len(containerIDs)
		out.RemovedContainerIDs = containerIDs
	}

	// 2. List and remove ONLY images carrying BOTH request_id and principal labels.
	imgRes, err := a.runner.Run(ctx, a.binary, []string{
		"images", "-q",
		"--filter", reqFilter,
		"--filter", princFilter,
	}, emptyStr, nil)
	if err != nil {
		return out, errfmt.Newf("list labelled images for request %s", reqID).Wrap(err)
	}
	imageIDs := parseNonEmptyLines(imgRes.Stdout)
	if len(imageIDs) > 0 {
		rmiArgs := append([]string{"rmi", "-f"}, imageIDs...)
		if _, rmiErr := a.runner.Run(ctx, a.binary, rmiArgs, emptyStr, nil); rmiErr != nil {
			return out, errfmt.Newf("remove labelled images for request %s", reqID).Wrap(rmiErr)
		}
		out.ImagesRemoved = len(imageIDs)
		out.RemovedImageIDs = imageIDs
	}

	return out, nil
}

// CleanupStale removes ONLY ZQK-labelled containers (label=zqk.request_id) older than olderThan.
// It never invokes global prune commands or touches unlabelled containers.
func (a *ContainerRuntimeAdapter) CleanupStale(ctx context.Context, olderThan time.Duration) (CleanupResult, error) {
	if a == nil {
		return CleanupResult{}, errfmt.Errorf("container adapter is nil")
	}
	if olderThan <= 0 {
		return CleanupResult{}, &broker.ConstraintViolationError{
			Constraint: "cleanup_stale",
			Detail:     "olderThan duration must be positive (fail-closed)",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	psRes, err := a.runner.Run(ctx, a.binary, []string{
		"ps", "-a",
		"--filter", "label=" + LabelRequestID,
		"--format", "{{.ID}}" + staleRecordFieldSeparator + "{{.CreatedAt}}",
	}, emptyStr, nil)
	if err != nil {
		return CleanupResult{}, errfmt.Newf("list stale zqk-labelled containers").Wrap(err)
	}

	cutoff := time.Now().UTC().Add(-olderThan)
	var staleIDs []string
	for _, line := range parseNonEmptyLines(psRes.Stdout) {
		parts := strings.SplitN(line, staleRecordFieldSeparator, 2)
		if len(parts) != 2 {
			continue
		}
		id := strings.TrimSpace(parts[0])
		createdAt, parseErr := parseRuntimeTimestamp(strings.TrimSpace(parts[1]))
		if id == emptyStr || parseErr != nil {
			continue
		}
		if createdAt.Before(cutoff) {
			staleIDs = append(staleIDs, id)
		}
	}

	var out CleanupResult
	if len(staleIDs) == 0 {
		return out, nil
	}

	rmArgs := append([]string{"rm", "-f"}, staleIDs...)
	if _, rmErr := a.runner.Run(ctx, a.binary, rmArgs, emptyStr, nil); rmErr != nil {
		return out, errfmt.Newf("remove stale zqk-labelled containers").Wrap(rmErr)
	}
	out.ContainersRemoved = len(staleIDs)
	out.RemovedContainerIDs = staleIDs
	return out, nil
}

func normalizeCeiling(ceiling ResourceLimits) ResourceLimits {
	defaults := DefaultResourceLimits()
	out := ceiling
	if out.CPUs <= 0 {
		out.CPUs = defaults.CPUs
	}
	if strings.TrimSpace(out.Memory) == emptyStr {
		out.Memory = defaults.Memory
	}
	if out.PidsLimit <= 0 {
		out.PidsLimit = defaults.PidsLimit
	}
	return out
}

func (c Config) effectiveNetworkProfiles() map[string]string {
	if len(c.NetworkProfiles) == 0 {
		return DefaultNetworkProfiles()
	}
	return maps.Clone(c.NetworkProfiles)
}

func (c Config) autoCleanupOnCancelEnabled() bool {
	if c.AutoCleanupOnCancel == nil {
		return true
	}
	return *c.AutoCleanupOnCancel
}

func requestedNetworkArg(args map[string]any) string {
	if p := stringArg(args, ArgNetworkProfile); p != emptyStr {
		return p
	}
	return stringArg(args, ArgNetwork)
}

func extractLimitsFromMap(m map[string]any, cpuKey, memKey, pidsKey, roKey string) (ResourceLimits, error) {
	var out ResourceLimits
	if m == nil {
		return out, nil
	}
	if rawCPU, ok := m[cpuKey]; ok && rawCPU != nil {
		val, err := asFloat64(rawCPU)
		if err != nil {
			return ResourceLimits{}, &broker.ConstraintViolationError{
				Constraint: cpuKey,
				Detail:     fmt.Sprintf("invalid %s value: %v", cpuKey, err),
			}
		}
		out.CPUs = val
	}
	if mem := stringArg(m, memKey); mem != emptyStr {
		out.Memory = mem
	}
	if rawPids, ok := m[pidsKey]; ok && rawPids != nil {
		val, err := asInt(rawPids)
		if err != nil {
			return ResourceLimits{}, &broker.ConstraintViolationError{
				Constraint: pidsKey,
				Detail:     fmt.Sprintf("invalid %s value: %v", pidsKey, err),
			}
		}
		out.PidsLimit = val
	}
	out.ReadOnlyRootfs = boolArg(m, roKey)
	return out, nil
}

func asFloat64(v any) (float64, error) {
	switch t := v.(type) {
	case float64:
		return t, nil
	case float32:
		return float64(t), nil
	case int:
		return float64(t), nil
	case int64:
		return float64(t), nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(t), 64)
	default:
		return 0, errfmt.Errorf("unsupported numeric type %T", v)
	}
}

func asInt(v any) (int, error) {
	switch t := v.(type) {
	case int:
		return t, nil
	case int64:
		return int(t), nil
	case float64:
		return int(t), nil
	case float32:
		return int(t), nil
	case string:
		return strconv.Atoi(strings.TrimSpace(t))
	default:
		return 0, errfmt.Errorf("unsupported integer type %T", v)
	}
}

func formatCPUs(cpus float64) string {
	return strconv.FormatFloat(cpus, 'f', -1, 64)
}

func parseNonEmptyLines(raw string) []string {
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != emptyStr {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseRuntimeTimestamp(raw string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC(), nil
		}
	}
	return time.Time{}, errfmt.Errorf("unparseable runtime timestamp %q", raw)
}
