package container

import (
	"fmt"
	"maps"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/broker"
)

const (
	// CapabilityContainerPull pulls a digest-pinned image from an allowlisted registry.
	CapabilityContainerPull = "container.pull"
	// CapabilityContainerBuild builds an OCI image from a root-confined context directory.
	CapabilityContainerBuild = "container.build"
	// CapabilityContainerRun runs a digest-pinned container under strict sandbox guardrails.
	CapabilityContainerRun = "container.run"

	// LabelRequestID stamps every brokered build/run object with its request identifier.
	LabelRequestID = "zqk.request_id"
	// LabelPrincipal stamps every brokered build/run object with the requesting principal.
	LabelPrincipal = "zqk.principal"
	// LabelCapability stamps every brokered build/run object with the invoked capability.
	LabelCapability = "zqk.capability"

	// ArgImage specifies the OCI image reference (digest-pinned when require_digest is enabled).
	ArgImage = "image"
	// ArgBaseImage optionally specifies a base image reference for build-time validation.
	ArgBaseImage = "base_image"
	// ArgContextDir specifies the build context directory for container.build.
	ArgContextDir = "context_dir"
	// ArgContext is an alias for ArgContextDir.
	ArgContext = "context"
	// ArgDockerfile specifies an optional Dockerfile/Containerfile path for container.build.
	ArgDockerfile = "dockerfile"
	// ArgTag specifies an optional local tag for container.build output.
	ArgTag = "tag"
	// ArgTarget specifies an optional multi-stage build target.
	ArgTarget = "target"
	// ArgBuildArgs specifies optional build-arg key/value pairs.
	ArgBuildArgs = "build_args"
	// ArgCommand specifies the command argv for container.run.
	ArgCommand = "command"
	// ArgWorkDir specifies the in-container working directory for container.run.
	ArgWorkDir = "workdir"
	// ArgEnv specifies environment variables passed to container.run.
	ArgEnv = "env"
	// ArgPrivileged is always refused fail-closed.
	ArgPrivileged = "privileged"
	// ArgNetwork specifies the container network mode/profile (host is always refused).
	ArgNetwork = "network"
	// ArgPID specifies the PID namespace mode (host is always refused).
	ArgPID = "pid"
	// ArgIPC specifies the IPC namespace mode (host is always refused).
	ArgIPC = "ipc"
	// ArgUTS specifies the UTS namespace mode (host is always refused).
	ArgUTS = "uts"
	// ArgUserNS specifies the user namespace mode (host is always refused).
	ArgUserNS = "userns"
	// ArgCapAdd specifies additional Linux capabilities (dangerous capabilities always refused).
	ArgCapAdd = "cap_add"
	// ArgBindMount specifies a single bind mount source or source:target[:ro|rw] spec.
	ArgBindMount = "bind_mount"
	// ArgBindMounts specifies multiple bind mount specs.
	ArgBindMounts = "bind_mounts"
	// ArgMount is an alias for ArgBindMount.
	ArgMount = "mount"
	// ArgMounts is an alias for ArgBindMounts.
	ArgMounts = "mounts"
	// ArgVolume is an alias for ArgBindMount.
	ArgVolume = "volume"
	// ArgVolumes is an alias for ArgBindMounts.
	ArgVolumes = "volumes"
	// ArgExtraArgs is rejected fail-closed to prevent raw CLI flag smuggling.
	ArgExtraArgs = "extra_args"

	constraintRequireDigest     = "require_digest"
	constraintAllowedRegistries = "allowed_registries"
	constraintAllowedBindRoots  = "allowed_bind_roots"

	sha256DigestPrefix = "@sha256:"
	sha256HexLength    = 64
	defaultRegistry    = "docker.io"
)

var forbiddenSocketMarkers = []string{
	"/var/run/docker.sock",
	"docker.sock",
	"podman.sock",
	"containerd.sock",
	"crio.sock",
	"zqk-privileged-writer.sock",
	"zqk-privileged-broker.sock",
}

var forbiddenLinuxCaps = map[string]struct{}{
	"SYS_ADMIN":  {},
	"SYS_PTRACE": {},
	"ALL":        {},
	"SYS_MODULE": {},
	"SYS_RAWIO":  {},
}

// BindMountSpec describes a parsed bind mount specification.
type BindMountSpec struct {
	Source   string
	Target   string
	ReadOnly bool
	Raw      string
}

// ValidateDigestImageRef verifies that ref is a non-empty OCI image reference pinned to a
// valid 64-hex-character @sha256 digest.
func ValidateDigestImageRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == emptyStr {
		return &broker.ConstraintViolationError{
			Constraint: "digest",
			Detail:     "image reference is required",
		}
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return &broker.ConstraintViolationError{
			Constraint: "digest",
			Detail:     "image reference must not contain whitespace",
		}
	}
	idx := strings.Index(trimmed, sha256DigestPrefix)
	if idx <= 0 {
		return &broker.ConstraintViolationError{
			Constraint: "digest",
			Detail:     fmt.Sprintf("image %q must reference a digest (@sha256:<64 hex>), not a tag", trimmed),
		}
	}
	digestHex := trimmed[idx+len(sha256DigestPrefix):]
	if len(digestHex) != sha256HexLength || !isHexString(digestHex) {
		return &broker.ConstraintViolationError{
			Constraint: "digest",
			Detail:     fmt.Sprintf("image %q has invalid sha256 digest (expected %d hex chars)", trimmed, sha256HexLength),
		}
	}
	return nil
}

// RegistryHost extracts the registry host from an OCI image reference, defaulting untagged
// hosts (such as "alpine@sha256:..." or "library/alpine@sha256:...") to "docker.io".
func RegistryHost(image string) string {
	img := strings.TrimSpace(image)
	if img == emptyStr {
		return emptyStr
	}
	if at := strings.Index(img, "@"); at >= 0 {
		img = img[:at]
	}
	if slash := strings.Index(img, "/"); slash >= 0 {
		host := img[:slash]
		if strings.Contains(host, ".") || strings.Contains(host, ":") || strings.EqualFold(host, "localhost") {
			return strings.ToLower(host)
		}
	}
	return defaultRegistry
}

func validateContainerPolicy(capability string, cfg Config, req broker.BrokerRequest, constraints map[string]any) error {
	if !isSupportedCapability(capability) {
		return &broker.ConstraintViolationError{
			Constraint: "capability",
			Detail:     fmt.Sprintf("unsupported container capability %q", capability),
		}
	}

	brokerArgs := req.Arguments
	if capability == CapabilityContainerBuild && stringArg(req.Arguments, ArgImage) == emptyStr {
		if baseImg := stringArg(req.Arguments, ArgBaseImage); baseImg != emptyStr {
			copied := maps.Clone(req.Arguments)
			if copied == nil {
				copied = make(map[string]any)
			}
			copied[ArgImage] = baseImg
			brokerArgs = copied
		}
	}

	if err := broker.ValidateConstraints(constraints, brokerArgs); err != nil {
		return err
	}

	args := req.Arguments

	// Reject raw extra CLI arguments to prevent flag smuggling (--privileged, --pid=host, etc.).
	if len(stringSliceArg(args, ArgExtraArgs)) > 0 || stringArg(args, ArgExtraArgs) != emptyStr {
		return &broker.ConstraintViolationError{
			Constraint: "extra_args",
			Detail:     "raw extra_args are forbidden; use structured container arguments",
		}
	}

	// Hard invariant: privileged mode is ALWAYS refused regardless of grant constraints.
	if boolArg(args, ArgPrivileged) {
		return &broker.ConstraintViolationError{
			Constraint: "privileged",
			Detail:     "privileged container execution is unconditionally forbidden",
		}
	}

	// Hard invariant: host namespaces are ALWAYS refused.
	if err := validateNamespaces(args); err != nil {
		return err
	}

	// Named network profile enforcement (fail-closed on unknown profile or host).
	if netReq := requestedNetworkArg(args); netReq != emptyStr {
		if _, err := ResolveNetworkProfile(netReq, cfg.effectiveNetworkProfiles()); err != nil {
			return err
		}
	}

	// Resource limit validation & ceiling clamping check.
	if capability == CapabilityContainerRun {
		if _, err := ResolveEffectiveLimits(cfg.ResourceLimits, constraints, args); err != nil {
			return err
		}
	}

	// Hard invariant: dangerous Linux capabilities are ALWAYS refused.
	if err := validateLinuxCapabilities(args); err != nil {
		return err
	}

	// Digest-only image refs & registry allowlist.
	requireDigest := cfg.requireDigestEnabled() || boolConstraint(constraints, constraintRequireDigest)
	grantRegistries := stringSliceConstraint(constraints, constraintAllowedRegistries)
	if err := validateImages(capability, args, requireDigest, cfg.AllowedRegistries, grantRegistries); err != nil {
		return err
	}

	// Hard invariant: zero container socket mounts + root-confined bind mounts.
	grantBindRoots := stringSliceConstraint(constraints, constraintAllowedBindRoots)
	if err := validateMounts(args, cfg.AllowedBindRoots, grantBindRoots); err != nil {
		return err
	}

	// Build-specific context & dockerfile confinement.
	if capability == CapabilityContainerBuild {
		if err := validateBuildPaths(args, cfg.AllowedBindRoots, grantBindRoots); err != nil {
			return err
		}
	}

	return nil
}

func validateNamespaces(args map[string]any) error {
	nsKeys := []string{ArgNetwork, ArgPID, ArgIPC, ArgUTS, ArgUserNS}
	for _, key := range nsKeys {
		val := strings.ToLower(strings.TrimSpace(stringArg(args, key)))
		if val == emptyStr {
			continue
		}
		if val == "host" || val == "ns:host" || strings.HasPrefix(val, "host:") {
			return &broker.ConstraintViolationError{
				Constraint: "namespace",
				Detail:     fmt.Sprintf("host namespace %s=%q is unconditionally forbidden", key, val),
			}
		}
	}
	return nil
}

func validateLinuxCapabilities(args map[string]any) error {
	caps := stringSliceArg(args, ArgCapAdd)
	for _, rawCap := range caps {
		norm := strings.ToUpper(strings.TrimSpace(rawCap))
		norm = strings.TrimPrefix(norm, "CAP_")
		if _, forbidden := forbiddenLinuxCaps[norm]; forbidden {
			return &broker.ConstraintViolationError{
				Constraint: "cap_add",
				Detail:     fmt.Sprintf("linux capability %q is unconditionally forbidden", rawCap),
			}
		}
	}
	return nil
}

func validateImages(capability string, args map[string]any, requireDigest bool, cfgRegistries, grantRegistries []string) error {
	image := stringArg(args, ArgImage)
	baseImage := stringArg(args, ArgBaseImage)

	switch capability {
	case CapabilityContainerPull, CapabilityContainerRun:
		if image == emptyStr {
			return &broker.ConstraintViolationError{
				Constraint: "image",
				Detail:     fmt.Sprintf("image is required for %s", capability),
			}
		}
		if err := validateSingleImage(image, requireDigest, cfgRegistries, grantRegistries); err != nil {
			return err
		}
	case CapabilityContainerBuild:
		if image != emptyStr {
			if err := validateSingleImage(image, requireDigest, cfgRegistries, grantRegistries); err != nil {
				return err
			}
		}
		if baseImage != emptyStr {
			if err := validateSingleImage(baseImage, requireDigest, cfgRegistries, grantRegistries); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateSingleImage(image string, requireDigest bool, cfgRegistries, grantRegistries []string) error {
	if requireDigest {
		if err := ValidateDigestImageRef(image); err != nil {
			return err
		}
	} else if strings.ContainsAny(image, " \t\r\n") {
		return &broker.ConstraintViolationError{
			Constraint: "image",
			Detail:     "image reference must not contain whitespace",
		}
	}

	host := RegistryHost(image)
	if len(cfgRegistries) > 0 && !containsFold(cfgRegistries, host) {
		return &broker.ConstraintViolationError{
			Constraint: "registry",
			Detail:     fmt.Sprintf("registry %q is not in adapter allowed_registries", host),
		}
	}
	if len(grantRegistries) > 0 && !containsFold(grantRegistries, host) {
		return &broker.ConstraintViolationError{
			Constraint: "registry",
			Detail:     fmt.Sprintf("registry %q is not in grant allowed_registries", host),
		}
	}
	return nil
}

func validateMounts(args map[string]any, cfgRoots, grantRoots []string) error {
	mounts, err := extractBindMounts(args)
	if err != nil {
		return err
	}
	if len(mounts) == 0 {
		return nil
	}

	for _, m := range mounts {
		if err := validateHostPath(m.Source, "bind_mount", cfgRoots, grantRoots, true); err != nil {
			return err
		}
	}
	return nil
}

func validateBuildPaths(args map[string]any, cfgRoots, grantRoots []string) error {
	ctxDir := buildContextDir(args)
	if ctxDir == emptyStr {
		return &broker.ConstraintViolationError{
			Constraint: "context_dir",
			Detail:     "context_dir is required for container.build",
		}
	}
	requireRoots := len(cfgRoots) > 0 || len(grantRoots) > 0
	if err := validateHostPath(ctxDir, "context_dir", cfgRoots, grantRoots, requireRoots); err != nil {
		return err
	}
	if df := stringArg(args, ArgDockerfile); df != emptyStr {
		if containsTraversalSegment(df) {
			return &broker.ConstraintViolationError{
				Constraint: "dockerfile",
				Detail:     fmt.Sprintf("dockerfile %q contains forbidden path traversal", df),
			}
		}
		if isForbiddenSocketPath(df) {
			return &broker.ConstraintViolationError{
				Constraint: "socket_mount",
				Detail:     fmt.Sprintf("dockerfile %q references a forbidden socket path", df),
			}
		}
	}
	return nil
}

func validateHostPath(rawPath, constraintName string, cfgRoots, grantRoots []string, requireRoots bool) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == emptyStr {
		return &broker.ConstraintViolationError{
			Constraint: constraintName,
			Detail:     "host path must not be empty",
		}
	}
	if isForbiddenSocketPath(trimmed) {
		return &broker.ConstraintViolationError{
			Constraint: "socket_mount",
			Detail:     fmt.Sprintf("mount source %q references a forbidden container/broker socket", trimmed),
		}
	}
	if containsTraversalSegment(trimmed) {
		return &broker.ConstraintViolationError{
			Constraint: constraintName,
			Detail:     fmt.Sprintf("path %q contains forbidden parent traversal (..)", trimmed),
		}
	}

	canonical, err := canonicalizeHostPath(trimmed)
	if err != nil {
		return &broker.ConstraintViolationError{
			Constraint: constraintName,
			Detail:     err.Error(),
		}
	}
	if isForbiddenSocketPath(canonical) {
		return &broker.ConstraintViolationError{
			Constraint: "socket_mount",
			Detail:     fmt.Sprintf("resolved path %q references a forbidden container/broker socket", canonical),
		}
	}

	if requireRoots && len(cfgRoots) == 0 && len(grantRoots) == 0 {
		return &broker.ConstraintViolationError{
			Constraint: constraintName,
			Detail:     fmt.Sprintf("bind mount %q refused: allowed_bind_roots is empty (fail-closed)", trimmed),
		}
	}
	if len(cfgRoots) > 0 && !pathWithinAnyRoot(canonical, cfgRoots) {
		return &broker.ConstraintViolationError{
			Constraint: constraintName,
			Detail:     fmt.Sprintf("path %q is outside adapter allowed_bind_roots", trimmed),
		}
	}
	if len(grantRoots) > 0 && !pathWithinAnyRoot(canonical, grantRoots) {
		return &broker.ConstraintViolationError{
			Constraint: constraintName,
			Detail:     fmt.Sprintf("path %q is outside grant allowed_bind_roots", trimmed),
		}
	}
	return nil
}

func isForbiddenSocketPath(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == emptyStr {
		return false
	}
	cleaned := strings.ToLower(filepath.ToSlash(filepath.Clean(raw)))
	for _, marker := range forbiddenSocketMarkers {
		if strings.Contains(lower, marker) || strings.Contains(cleaned, marker) {
			return true
		}
	}
	return false
}

func containsTraversalSegment(raw string) bool {
	normalized := strings.ReplaceAll(raw, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func canonicalizeHostPath(raw string) (string, error) {
	cleaned := filepath.Clean(raw)
	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return emptyStr, fmt.Errorf("resolve path %q: %w", raw, err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(absPath); evalErr == nil {
		return filepath.Clean(resolved), nil
	}
	return filepath.Clean(absPath), nil
}

func pathWithinAnyRoot(canonicalPath string, roots []string) bool {
	for _, root := range roots {
		trimmedRoot := strings.TrimSpace(root)
		if trimmedRoot == emptyStr {
			continue
		}
		canonRoot, err := canonicalizeHostPath(trimmedRoot)
		if err != nil {
			continue
		}
		if canonicalPath == canonRoot || strings.HasPrefix(canonicalPath, canonRoot+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func extractBindMounts(args map[string]any) ([]BindMountSpec, error) {
	var rawSpecs []string
	for _, key := range []string{ArgBindMount, ArgMount, ArgVolume} {
		if single := stringArg(args, key); single != emptyStr {
			rawSpecs = append(rawSpecs, single)
		}
	}
	for _, key := range []string{ArgBindMounts, ArgMounts, ArgVolumes} {
		rawSpecs = append(rawSpecs, stringSliceArg(args, key)...)
	}

	if len(rawSpecs) == 0 {
		return nil, nil
	}

	out := make([]BindMountSpec, 0, len(rawSpecs))
	for _, raw := range rawSpecs {
		spec, err := parseBindMountSpec(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, spec)
	}
	return out, nil
}

func parseBindMountSpec(raw string) (BindMountSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyStr {
		return BindMountSpec{}, &broker.ConstraintViolationError{
			Constraint: "bind_mount",
			Detail:     "bind mount specification must not be empty",
		}
	}
	parts := strings.Split(trimmed, ":")
	spec := BindMountSpec{
		Source: strings.TrimSpace(parts[0]),
		Raw:    trimmed,
	}
	if len(parts) >= 2 {
		spec.Target = strings.TrimSpace(parts[1])
	}
	if len(parts) >= 3 {
		mode := strings.ToLower(strings.TrimSpace(parts[2]))
		switch mode {
		case "ro":
			spec.ReadOnly = true
		case "rw", emptyStr:
			spec.ReadOnly = false
		default:
			return BindMountSpec{}, &broker.ConstraintViolationError{
				Constraint: "bind_mount",
				Detail:     fmt.Sprintf("unsupported bind mount option %q in %q (allowed: ro, rw)", mode, trimmed),
			}
		}
	}
	if len(parts) > 3 {
		return BindMountSpec{}, &broker.ConstraintViolationError{
			Constraint: "bind_mount",
			Detail:     fmt.Sprintf("invalid bind mount syntax %q", trimmed),
		}
	}
	return spec, nil
}

func buildContextDir(args map[string]any) string {
	if v := stringArg(args, ArgContextDir); v != emptyStr {
		return v
	}
	return stringArg(args, ArgContext)
}

func isSupportedCapability(capName string) bool {
	switch strings.TrimSpace(capName) {
	case CapabilityContainerPull, CapabilityContainerBuild, CapabilityContainerRun:
		return true
	default:
		return false
	}
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLowerHex := c >= 'a' && c <= 'f'
		isUpperHex := c >= 'A' && c <= 'F'
		if !isDigit && !isLowerHex && !isUpperHex {
			return false
		}
	}
	return true
}

func containsFold(list []string, want string) bool {
	w := strings.ToLower(strings.TrimSpace(want))
	for _, item := range list {
		if strings.ToLower(strings.TrimSpace(item)) == w {
			return true
		}
	}
	return false
}

func stringArg(args map[string]any, key string) string {
	if args == nil {
		return emptyStr
	}
	v, ok := args[key]
	if !ok || v == nil {
		return emptyStr
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func boolArg(args map[string]any, key string) bool {
	if args == nil {
		return false
	}
	v, ok := args[key]
	if !ok || v == nil {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(t))
		return err == nil && b
	default:
		return false
	}
}

func boolConstraint(constraints map[string]any, key string) bool {
	if constraints == nil {
		return false
	}
	v, ok := constraints[key]
	if !ok || v == nil {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(t))
		return err == nil && b
	default:
		return false
	}
}

func stringSliceArg(args map[string]any, key string) []string {
	if args == nil {
		return nil
	}
	return toStringSlice(args[key])
}

func stringSliceConstraint(constraints map[string]any, key string) []string {
	if constraints == nil {
		return nil
	}
	return toStringSlice(constraints[key])
}

func toStringSlice(raw any) []string {
	if raw == nil {
		return nil
	}
	switch t := raw.(type) {
	case []string:
		out := make([]string, 0, len(t))
		for _, s := range t {
			if trimmed := strings.TrimSpace(s); trimmed != emptyStr {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, elem := range t {
			s := strings.TrimSpace(fmt.Sprint(elem))
			if s != emptyStr && s != "<nil>" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if trimmed := strings.TrimSpace(t); trimmed != emptyStr {
			return []string{trimmed}
		}
		return nil
	default:
		return nil
	}
}

func stringMapArg(args map[string]any, key string) map[string]string {
	if args == nil {
		return nil
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	switch t := raw.(type) {
	case map[string]string:
		out := make(map[string]string, len(t))
		for k, v := range t {
			if tk := strings.TrimSpace(k); tk != emptyStr {
				out[tk] = v
			}
		}
		return out
	case map[string]any:
		out := make(map[string]string, len(t))
		for k, v := range t {
			if tk := strings.TrimSpace(k); tk != emptyStr && v != nil {
				out[tk] = fmt.Sprint(v)
			}
		}
		return out
	default:
		return nil
	}
}
