package secretstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const linuxSecretToolCLI = "secret-tool"

// LinuxSecretToolStore stores secrets in the Linux Secret Service (D-Bus)
// via the `secret-tool` CLI.
type LinuxSecretToolStore struct {
	service string
	runner  CmdRunner
}

// NewLinuxSecretToolStore constructs a LinuxSecretToolStore using pkg/execwrap.
func NewLinuxSecretToolStore() *LinuxSecretToolStore {
	return NewLinuxSecretToolStoreWithRunner(ServiceName, execwrapRunner{})
}

// NewLinuxSecretToolStoreWithRunner constructs a LinuxSecretToolStore with an
// explicit service name and CmdRunner (for testing).
func NewLinuxSecretToolStoreWithRunner(service string, runner CmdRunner) *LinuxSecretToolStore {
	if service == "" {
		service = ServiceName
	}
	if runner == nil {
		runner = execwrapRunner{}
	}
	return &LinuxSecretToolStore{
		service: service,
		runner:  runner,
	}
}

// Get retrieves the secret for key via `secret-tool lookup`.
func (l *LinuxSecretToolStore) Get(ctx context.Context, key string) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	stdout, stderr, err := l.runner.Run(ctx, "", linuxSecretToolCLI,
		"lookup", "service", l.service, "key", key,
	)
	if err != nil {
		return "", WrapError("get", key, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), ErrSecretNotFound)
	}
	val := strings.TrimSuffix(stdout, "\n")
	if val == "" {
		return "", WrapError("get", key, ErrSecretNotFound, ErrSecretNotFound)
	}
	return val, nil
}

// Set stores val under key via `secret-tool store`, passing the secret over stdin.
func (l *LinuxSecretToolStore) Set(ctx context.Context, key, val string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	_, stderr, err := l.runner.Run(ctx, val, linuxSecretToolCLI,
		"store", "--label", key, "service", l.service, "key", key,
	)
	if err != nil {
		return WrapError("set", key, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), nil, val)
	}
	return nil
}

// Delete removes key via `secret-tool clear`.
func (l *LinuxSecretToolStore) Delete(ctx context.Context, key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	_, stderr, err := l.runner.Run(ctx, "", linuxSecretToolCLI,
		"clear", "service", l.service, "key", key,
	)
	if err != nil {
		return WrapError("delete", key, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), nil)
	}
	return nil
}

// List enumerates keys stored under the service via `secret-tool search --all`.
func (l *LinuxSecretToolStore) List(ctx context.Context, prefix string) ([]string, error) {
	stdout, stderr, err := l.runner.Run(ctx, "", linuxSecretToolCLI,
		"search", "--all", "service", l.service,
	)
	if err != nil {
		if strings.TrimSpace(stdout) == "" && strings.TrimSpace(stderr) == "" {
			return []string{}, nil
		}
		return nil, WrapError("list", prefix, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr)), nil)
	}
	return parseSecretToolSearch(stdout, prefix), nil
}

func parseSecretToolSearch(output, prefix string) []string {
	seen := make(map[string]struct{})
	const attrPrefix = "attribute.key = "
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, attrPrefix) {
			continue
		}
		key := strings.TrimSpace(strings.TrimPrefix(line, attrPrefix))
		if key != "" && (prefix == "" || strings.HasPrefix(key, prefix)) {
			seen[key] = struct{}{}
		}
	}
	return sortedKeySet(seen)
}

func sortedKeySet(seen map[string]struct{}) []string {
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
