// Package secretstore provides a unified, zero-CGO credential storage abstraction
// backed by OS keychains (macOS Keychain, Linux Secret Service) with an
// Argon2id + AES-256-GCM encrypted local vault fallback and project-scoped keys.
package secretstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	// ServiceName is the default OS keychain service identifier for ZQK secrets.
	ServiceName = "zqk.secretstore"

	// RedactedPlaceholder is the string emitted whenever a secret value is
	// formatted, marshaled, or scrubbed from an error message.
	RedactedPlaceholder = "[REDACTED]"

	keyRootPrefix = "zqk"
)

var (
	// ErrSecretNotFound is returned when a requested secret key does not exist.
	ErrSecretNotFound = errors.New("secret not found")

	// ErrInvalidKey is returned when a secret key violates project-scoped naming rules.
	ErrInvalidKey = errors.New("invalid secret key")

	// ErrVaultLocked is returned when the encrypted vault cannot be unlocked
	// because the passphrase is missing or incorrect.
	ErrVaultLocked = errors.New("secret vault is locked or passphrase is invalid")

	// ErrBackendUnavailable is returned when an OS keychain backend is not usable.
	ErrBackendUnavailable = errors.New("secret store backend unavailable")
)

// Store defines the backend contract for reading, writing, deleting, and
// listing project-scoped secrets.
type Store interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, val string) error
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix string) ([]string, error)
}

// SecretValue wraps a sensitive string so accidental logging, fmt formatting,
// or JSON/text marshaling always emits RedactedPlaceholder.
type SecretValue struct {
	value string
}

// NewSecretValue constructs a SecretValue from a raw secret string.
func NewSecretValue(val string) SecretValue {
	return SecretValue{value: val}
}

// Expose returns the underlying secret string. Callers must not log or
// include the returned value in error messages.
func (s SecretValue) Expose() string {
	return s.value
}

// IsEmpty reports whether the secret value is empty.
func (s SecretValue) IsEmpty() bool {
	return s.value == ""
}

// String implements fmt.Stringer and always returns RedactedPlaceholder.
func (s SecretValue) String() string {
	if s.value == "" {
		return ""
	}
	return RedactedPlaceholder
}

// GoString implements fmt.GoStringer and always returns RedactedPlaceholder.
func (s SecretValue) GoString() string {
	if s.value == "" {
		return `""`
	}
	return RedactedPlaceholder
}

// MarshalText implements encoding.TextMarshaler and redacts the secret.
func (s SecretValue) MarshalText() ([]byte, error) {
	return []byte(s.String()), nil
}

// MarshalJSON implements json.Marshaler and redacts the secret.
func (s SecretValue) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// RedactedError wraps an operation error while scrubbing any known secret
// values from its message and preserving sentinel error matching via Unwrap.
type RedactedError struct {
	Op       string
	Key      string
	Sentinel error
	Message  string
}

// Error implements error without ever exposing scrubbed secret values.
func (e *RedactedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Key != "" {
		return fmt.Sprintf("secretstore %s %q: %s", e.Op, e.Key, e.Message)
	}
	return fmt.Sprintf("secretstore %s: %s", e.Op, e.Message)
}

// Unwrap returns the underlying sentinel error when present.
func (e *RedactedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Sentinel
}

// WrapError builds a RedactedError for an operation, replacing any occurrences
// of secrets in err.Error() with RedactedPlaceholder.
func WrapError(op, key string, err error, sentinel error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := RedactString(err.Error(), secrets...)
	return &RedactedError{
		Op:       op,
		Key:      key,
		Sentinel: sentinel,
		Message:  msg,
	}
}

// RedactString replaces every non-empty secret in input with RedactedPlaceholder.
func RedactString(input string, secrets ...string) string {
	out := input
	for _, secret := range secrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, RedactedPlaceholder)
		}
	}
	return out
}
