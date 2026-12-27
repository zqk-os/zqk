package objects

import (
	"fmt"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/stampmemo"
)

// BuiltinLifecycleRefPrefix marks a Lifecycle.Location served from the binary
// rather than a project file.
const BuiltinLifecycleRefPrefix = "builtin:"

var (
	builtinBaseLifecycleMu  sync.RWMutex
	builtinBaseLifecycleSrc func() ([]byte, error)
)

// SetBuiltinBaseLifecycleSource registers the shipped base_object lifecycle YAML.
// The loader reads it only when no base_object_lifecycle.yaml exists on disk, so
// inherit_base kinds still resolve in a project tree that lost the file.
// A nil src removes the registration.
func SetBuiltinBaseLifecycleSource(src func() ([]byte, error)) {
	builtinBaseLifecycleMu.Lock()
	builtinBaseLifecycleSrc = src
	builtinBaseLifecycleMu.Unlock()
}

func builtinBaseLifecycleSource() func() ([]byte, error) {
	builtinBaseLifecycleMu.RLock()
	defer builtinBaseLifecycleMu.RUnlock()
	return builtinBaseLifecycleSrc
}

func baseLifecycleFileName() string {
	return fmt.Sprintf("%s_lifecycle.yaml", KindBaseObject)
}

// parseLifecycleOrBuiltin parses path. When path is a missing base_object
// lifecycle and a built-in source is registered, it parses the built-in copy.
func parseLifecycleOrBuiltin(path string) (*Lifecycle, error) {
	if filepath.Base(path) != baseLifecycleFileName() || stampmemo.Of(path) != 0 {
		return parseLifecycleFile(path)
	}
	src := builtinBaseLifecycleSource()
	if src == nil {
		return parseLifecycleFile(path)
	}
	data, err := src()
	if err != nil {
		return nil, errfmt.Errorf("lifecycle file %s is missing and the built-in base lifecycle failed to load: %w", path, err)
	}
	var lifecycle Lifecycle
	if err := yaml.Unmarshal(data, &lifecycle); err != nil {
		return nil, errfmt.Errorf("failed to parse built-in base lifecycle: %w", err)
	}
	lifecycle.Location = BuiltinLifecycleRefPrefix + baseLifecycleFileName()
	return &lifecycle, nil
}
