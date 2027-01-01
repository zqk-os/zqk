package secretstore

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const macOSSecurityCLI = "security"

// DarwinKeychainStore stores secrets in the macOS Keychain via the `security`
// CLI without CGO.
type DarwinKeychainStore struct {
	service string
	runner  CmdRunner
}

// NewDarwinKeychainStore constructs a DarwinKeychainStore using pkg/execwrap.
func NewDarwinKeychainStore() *DarwinKeychainStore {
	return NewDarwinKeychainStoreWithRunner(ServiceName, execwrapRunner{})
}

// NewDarwinKeychainStoreWithRunner constructs a DarwinKeychainStore with an
// explicit service name and CmdRunner (for testing).
func NewDarwinKeychainStoreWithRunner(service string, runner CmdRunner) *DarwinKeychainStore {
	if service == "" {
		service = ServiceName
	}
	if runner == nil {
		runner = execwrapRunner{}
	}
	return &DarwinKeychainStore{
		service: service,
		runner:  runner,
	}
}

// Get retrieves the secret for key from macOS Keychain.
func (d *DarwinKeychainStore) Get(ctx context.Context, key string) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	stdout, stderr, err := d.runner.Run(ctx, "", macOSSecurityCLI,
		"find-generic-password", "-a", key, "-s", d.service, "-w",
	)
	if err != nil {
		sentinel := classifyDarwinError(err, stderr)
		return "", WrapError("get", key, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), sentinel)
	}
	return strings.TrimSuffix(stdout, "\n"), nil
}

// Set stores val under key in macOS Keychain, updating any existing entry.
func (d *DarwinKeychainStore) Set(ctx context.Context, key, val string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	_, stderr, err := d.runner.Run(ctx, "", macOSSecurityCLI,
		"add-generic-password", "-U", "-a", key, "-s", d.service, "-w", val,
	)
	if err != nil {
		return WrapError("set", key, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), nil, val)
	}
	return nil
}

// Delete removes key from macOS Keychain.
func (d *DarwinKeychainStore) Delete(ctx context.Context, key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	_, stderr, err := d.runner.Run(ctx, "", macOSSecurityCLI,
		"delete-generic-password", "-a", key, "-s", d.service,
	)
	if err != nil {
		sentinel := classifyDarwinError(err, stderr)
		return WrapError("delete", key, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), sentinel)
	}
	return nil
}

// List enumerates keys stored under the service in macOS Keychain matching prefix.
func (d *DarwinKeychainStore) List(ctx context.Context, prefix string) ([]string, error) {
	stdout, stderr, err := d.runner.Run(ctx, "", macOSSecurityCLI, "dump-keychain")
	if err != nil {
		return nil, WrapError("list", prefix, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), nil)
	}
	return parseDarwinDumpKeychain(stdout, d.service, prefix), nil
}

func classifyDarwinError(err error, stderr string) error {
	lower := strings.ToLower(stderr + " " + err.Error())
	if strings.Contains(lower, "could not be found") ||
		strings.Contains(lower, "exit status 44") ||
		strings.Contains(lower, "secitemnotfound") {
		return ErrSecretNotFound
	}
	return nil
}

func parseDarwinDumpKeychain(output, service, prefix string) []string {
	seen := make(map[string]struct{})
	var curAcct, curService string
	flush := func() {
		if curService == service && curAcct != "" {
			if prefix == "" || strings.HasPrefix(curAcct, prefix) {
				seen[curAcct] = struct{}{}
			}
		}
		curAcct = ""
		curService = ""
	}

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "keychain:") || strings.HasPrefix(line, "class:") {
			flush()
			continue
		}
		if val, ok := extractKeychainBlobAttr(line, `"acct"<blob>=`); ok {
			curAcct = val
		} else if val, ok := extractKeychainBlobAttr(line, `"svce"<blob>=`); ok {
			curService = val
		}
	}
	flush()
	return slices.Sorted(maps.Keys(seen))
}

func extractKeychainBlobAttr(line, attrPrefix string) (string, bool) {
	if !strings.HasPrefix(line, attrPrefix) {
		return "", false
	}
	val := strings.TrimSpace(strings.TrimPrefix(line, attrPrefix))
	if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
		return val[1 : len(val)-1], true
	}
	return val, true
}
