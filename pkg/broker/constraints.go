package broker

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	constraintRequireDigest     = "require_digest"
	constraintAllowedRegistries = "allowed_registries"
	constraintForbidPrivileged  = "forbid_privileged"
	constraintAllowedBindRoots  = "allowed_bind_roots"
	constraintMaxOutputBytes    = "max_output_bytes"

	argImage      = "image"
	argPrivileged = "privileged"
	argBindMount  = "bind_mount"
	argBindMounts = "bind_mounts"
)

// ConstraintViolationError names which constraint failed for adversarial testability.
type ConstraintViolationError struct {
	Constraint string
	Detail     string
}

func (e *ConstraintViolationError) Error() string {
	if e == nil {
		return "constraint violation"
	}
	if strings.TrimSpace(e.Detail) == emptyValue {
		return fmt.Sprintf("constraint violation: %s", e.Constraint)
	}
	return fmt.Sprintf("constraint violation (%s): %s", e.Constraint, e.Detail)
}

// ValidateConstraints checks request args against grant constraints. Deny-by-default for
// known dangerous flags when the matching forbid_* constraint is enabled.
func ValidateConstraints(constraints map[string]any, args map[string]any) error {
	if len(constraints) == 0 {
		return nil
	}
	image := stringArg(args, argImage)

	if boolConstraint(constraints, constraintRequireDigest) {
		if image == emptyValue {
			return &ConstraintViolationError{Constraint: "digest", Detail: "image is required when require_digest is set"}
		}
		if !strings.Contains(image, "@sha256:") {
			return &ConstraintViolationError{Constraint: "digest", Detail: "image must reference a digest (@sha256:...), not a tag"}
		}
	}

	if regs := stringSliceConstraint(constraints, constraintAllowedRegistries); len(regs) > 0 {
		if image == emptyValue {
			return &ConstraintViolationError{Constraint: "registry", Detail: "image is required for registry allowlist checks"}
		}
		host := registryHost(image)
		if !stringInFold(regs, host) {
			return &ConstraintViolationError{
				Constraint: "registry",
				Detail:     fmt.Sprintf("registry %q is not on the allowlist", host),
			}
		}
	}

	if boolConstraint(constraints, constraintForbidPrivileged) {
		if boolArg(args, argPrivileged) {
			return &ConstraintViolationError{Constraint: "privileged", Detail: "privileged mode is forbidden by grant constraints"}
		}
	}

	if roots := stringSliceConstraint(constraints, constraintAllowedBindRoots); len(roots) > 0 {
		for _, mount := range bindMountArgs(args) {
			if !pathUnderRoots(mount, roots) {
				return &ConstraintViolationError{
					Constraint: "bind",
					Detail:     fmt.Sprintf("bind mount %q is outside allowed roots", mount),
				}
			}
		}
	}

	return nil
}

// MaxOutputFromConstraints returns the tighter of defaultMax and grant max_output_bytes.
func MaxOutputFromConstraints(constraints map[string]any, defaultMax int) int {
	if defaultMax <= 0 {
		defaultMax = DefaultMaxOutputBytes
	}
	raw, ok := constraints[constraintMaxOutputBytes]
	if !ok || raw == nil {
		return defaultMax
	}
	n, err := asPositiveInt(raw)
	if err != nil || n <= 0 {
		return defaultMax
	}
	if n < defaultMax {
		return n
	}
	return defaultMax
}

func stringArg(args map[string]any, key string) string {
	if args == nil {
		return emptyValue
	}
	v, ok := args[key]
	if !ok || v == nil {
		return emptyValue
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

func stringSliceConstraint(constraints map[string]any, key string) []string {
	v, ok := constraints[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case []string:
		out := make([]string, 0, len(t))
		for _, s := range t {
			if trimmed := strings.TrimSpace(s); trimmed != emptyValue {
				out = append(out, trimmed)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, elem := range t {
			s := strings.TrimSpace(fmt.Sprint(elem))
			if s != emptyValue && s != "<nil>" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func bindMountArgs(args map[string]any) []string {
	var mounts []string
	if single := stringArg(args, argBindMount); single != emptyValue {
		mounts = append(mounts, single)
	}
	if args == nil {
		return mounts
	}
	raw, ok := args[argBindMounts]
	if !ok || raw == nil {
		return mounts
	}
	switch t := raw.(type) {
	case []string:
		for _, s := range t {
			if trimmed := strings.TrimSpace(s); trimmed != emptyValue {
				mounts = append(mounts, trimmed)
			}
		}
	case []any:
		for _, elem := range t {
			s := strings.TrimSpace(fmt.Sprint(elem))
			if s != emptyValue && s != "<nil>" {
				mounts = append(mounts, s)
			}
		}
	}
	return mounts
}

func registryHost(image string) string {
	img := strings.TrimSpace(image)
	if img == emptyValue {
		return emptyValue
	}
	// Strip digest / tag path focus on host/name.
	if at := strings.Index(img, "@"); at >= 0 {
		img = img[:at]
	}
	if slash := strings.Index(img, "/"); slash >= 0 {
		host := img[:slash]
		if strings.Contains(host, ".") || strings.Contains(host, ":") || host == "localhost" {
			return host
		}
	}
	return "docker.io"
}

func stringInFold(list []string, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	for _, item := range list {
		if strings.ToLower(strings.TrimSpace(item)) == want {
			return true
		}
	}
	return false
}

func pathUnderRoots(mount string, roots []string) bool {
	clean := path.Clean("/" + strings.TrimSpace(mount))
	if !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	for _, root := range roots {
		r := path.Clean("/" + strings.TrimSpace(root))
		if clean == r || strings.HasPrefix(clean, r+"/") {
			return true
		}
	}
	return false
}

func asPositiveInt(v any) (int, error) {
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
		n, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0, errfmt.Newf("parse int").Wrap(err)
		}
		return n, nil
	default:
		return 0, errfmt.Errorf("unsupported numeric type %T", v)
	}
}
