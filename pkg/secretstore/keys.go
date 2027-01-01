package secretstore

import (
	"context"
	"fmt"
	"strings"
)

// KeyParts represents a validated project-scoped secret key of the form
// zqk/<project_id>/<namespace>/<name>.
type KeyParts struct {
	ProjectID string
	Namespace string
	Name      string
}

// Full returns the canonical normalized key string.
func (k KeyParts) Full() string {
	return fmt.Sprintf("%s/%s/%s/%s", keyRootPrefix, k.ProjectID, k.Namespace, k.Name)
}

// FormatKey builds and validates a canonical project-scoped key
// (zqk/<project_id>/<namespace>/<name>).
func FormatKey(projectID, namespace, name string) (string, error) {
	if err := validateSegment(projectID, "project_id"); err != nil {
		return "", err
	}
	if err := validateSegment(namespace, "namespace"); err != nil {
		return "", err
	}
	if err := validateNamePath(name); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/%s/%s/%s", keyRootPrefix, projectID, namespace, name), nil
}

// ParseKey validates a canonical key of the form
// zqk/<project_id>/<namespace>/<name> and returns its components.
func ParseKey(key string) (KeyParts, error) {
	if strings.TrimSpace(key) != key || key == "" {
		return KeyParts{}, fmt.Errorf("%w: key must be non-empty without surrounding whitespace", ErrInvalidKey)
	}
	parts := strings.SplitN(key, "/", 4)
	if len(parts) != 4 || parts[0] != keyRootPrefix {
		return KeyParts{}, fmt.Errorf("%w: expected zqk/<project_id>/<namespace>/<name>, got %q", ErrInvalidKey, key)
	}
	if err := validateSegment(parts[1], "project_id"); err != nil {
		return KeyParts{}, err
	}
	if err := validateSegment(parts[2], "namespace"); err != nil {
		return KeyParts{}, err
	}
	if err := validateNamePath(parts[3]); err != nil {
		return KeyParts{}, err
	}
	return KeyParts{
		ProjectID: parts[1],
		Namespace: parts[2],
		Name:      parts[3],
	}, nil
}

// ValidateKey verifies that key conforms to zqk/<project_id>/<namespace>/<name>.
func ValidateKey(key string) error {
	_, err := ParseKey(key)
	return err
}

// NormalizeKey converts either a relative key (<namespace>/<name>) or an
// already-scoped key (zqk/<project_id>/<namespace>/<name>) into canonical form
// for projectID, rejecting cross-project keys and malformed segments.
func NormalizeKey(projectID, rawKey string) (string, error) {
	if err := validateSegment(projectID, "project_id"); err != nil {
		return "", err
	}
	if strings.TrimSpace(rawKey) != rawKey || rawKey == "" {
		return "", fmt.Errorf("%w: key must be non-empty without surrounding whitespace", ErrInvalidKey)
	}
	if strings.HasPrefix(rawKey, keyRootPrefix+"/") {
		parts, err := ParseKey(rawKey)
		if err != nil {
			return "", err
		}
		if parts.ProjectID != projectID {
			return "", fmt.Errorf("%w: key project %q does not match %q", ErrInvalidKey, parts.ProjectID, projectID)
		}
		return parts.Full(), nil
	}
	sub := strings.SplitN(rawKey, "/", 2)
	if len(sub) != 2 {
		return "", fmt.Errorf("%w: expected <namespace>/<name>, got %q", ErrInvalidKey, rawKey)
	}
	return FormatKey(projectID, sub[0], sub[1])
}

// NormalizePrefix normalizes a listing prefix for projectID. An empty prefix
// lists all keys under zqk/<project_id>/.
func NormalizePrefix(projectID, prefix string) (string, error) {
	if err := validateSegment(projectID, "project_id"); err != nil {
		return "", err
	}
	if prefix == "" {
		return keyRootPrefix + "/" + projectID + "/", nil
	}
	if strings.TrimSpace(prefix) != prefix {
		return "", fmt.Errorf("%w: prefix must not contain surrounding whitespace", ErrInvalidKey)
	}
	if strings.Contains(prefix, "..") {
		return "", fmt.Errorf("%w: prefix must not contain '..'", ErrInvalidKey)
	}
	root := keyRootPrefix + "/" + projectID + "/"
	if strings.HasPrefix(prefix, keyRootPrefix+"/") {
		if !strings.HasPrefix(prefix, root) && prefix != keyRootPrefix+"/"+projectID {
			return "", fmt.Errorf("%w: prefix %q outside project %q", ErrInvalidKey, prefix, projectID)
		}
		if prefix == keyRootPrefix+"/"+projectID {
			return root, nil
		}
		return prefix, nil
	}
	return root + strings.TrimPrefix(prefix, "/"), nil
}

func validateSegment(seg, field string) error {
	if seg == "" || strings.TrimSpace(seg) != seg {
		return fmt.Errorf("%w: %s must be non-empty without whitespace", ErrInvalidKey, field)
	}
	if seg == "." || seg == ".." || strings.Contains(seg, "/") || strings.Contains(seg, "\\") {
		return fmt.Errorf("%w: %s contains invalid path characters", ErrInvalidKey, field)
	}
	return nil
}

func validateNamePath(name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return fmt.Errorf("%w: name must be non-empty without whitespace", ErrInvalidKey)
	}
	for _, seg := range strings.Split(name, "/") {
		if err := validateSegment(seg, "name"); err != nil {
			return err
		}
	}
	return nil
}

// ProjectScopedStore wraps a Store and automatically normalizes all keys and
// prefixes to a single projectID.
type ProjectScopedStore struct {
	projectID string
	inner     Store
}

// WithProjectScope returns a Store that enforces projectID key normalization.
func WithProjectScope(inner Store, projectID string) (*ProjectScopedStore, error) {
	if inner == nil {
		return nil, fmt.Errorf("%w: inner store must not be nil", ErrBackendUnavailable)
	}
	if err := validateSegment(projectID, "project_id"); err != nil {
		return nil, err
	}
	return &ProjectScopedStore{
		projectID: projectID,
		inner:     inner,
	}, nil
}

// Get retrieves the secret for key after normalizing it to the project scope.
func (s *ProjectScopedStore) Get(ctx context.Context, key string) (string, error) {
	norm, err := NormalizeKey(s.projectID, key)
	if err != nil {
		return "", err
	}
	return s.inner.Get(ctx, norm)
}

// Set stores val under key after normalizing it to the project scope.
func (s *ProjectScopedStore) Set(ctx context.Context, key, val string) error {
	norm, err := NormalizeKey(s.projectID, key)
	if err != nil {
		return err
	}
	return s.inner.Set(ctx, norm, val)
}

// Delete removes key after normalizing it to the project scope.
func (s *ProjectScopedStore) Delete(ctx context.Context, key string) error {
	norm, err := NormalizeKey(s.projectID, key)
	if err != nil {
		return err
	}
	return s.inner.Delete(ctx, norm)
}

// List returns all keys matching prefix within the project scope.
func (s *ProjectScopedStore) List(ctx context.Context, prefix string) ([]string, error) {
	normPrefix, err := NormalizePrefix(s.projectID, prefix)
	if err != nil {
		return nil, err
	}
	return s.inner.List(ctx, normPrefix)
}
