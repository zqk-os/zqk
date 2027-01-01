package secretstore

import (
	"context"
	"sort"
	"strings"
	"sync"
)

// MemoryStore is an in-memory Store implementation intended for unit tests
// and ephemeral runtime injection.
type MemoryStore struct {
	mu      sync.RWMutex
	secrets map[string]string
}

// NewMemoryStore constructs an empty, thread-safe MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		secrets: make(map[string]string),
	}
}

// Get returns the secret stored at key or ErrSecretNotFound.
func (m *MemoryStore) Get(_ context.Context, key string) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	val, ok := m.secrets[key]
	if !ok {
		return "", WrapError("get", key, ErrSecretNotFound, ErrSecretNotFound)
	}
	return val, nil
}

func (m *MemoryStore) writeKey(key string, fn func() error) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return fn()
}

// Set stores val under key.
func (m *MemoryStore) Set(_ context.Context, key, val string) error {
	return m.writeKey(key, func() error {
		m.secrets[key] = val
		return nil
	})
}

// Delete removes key from the store, returning ErrSecretNotFound if absent.
func (m *MemoryStore) Delete(_ context.Context, key string) error {
	return m.writeKey(key, func() error {
		if _, ok := m.secrets[key]; !ok {
			return WrapError("delete", key, ErrSecretNotFound, ErrSecretNotFound)
		}
		delete(m.secrets, key)
		return nil
	})
}

// List returns sorted keys matching prefix.
func (m *MemoryStore) List(_ context.Context, prefix string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0)
	for k := range m.secrets {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}
