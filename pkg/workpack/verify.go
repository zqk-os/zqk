package workpack

import (
	"fmt"
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	verifiedSpecs map[string]string
	verifyErr     error
)

// kindsWithoutLifecycle are work-graph mixins. They are not instantiable and have no lifecycle file.
var kindsWithoutLifecycle = map[string]struct{}{
	objects.KindWorkInterval:  {},
	objects.KindWorkUnit:      {},
	objects.KindOccupancy:     {},
	objects.KindRemainingOpen: {},
}

// VerifiedSpec returns the spec path recorded when this pack was verified.
func VerifiedSpec(kind string) (string, bool) {
	stateMu.RLock()
	defer stateMu.RUnlock()
	if verifiedSpecs == nil {
		return "", false
	}
	path, ok := verifiedSpecs[kind]
	return path, ok
}

// VerifyError is the last verification failure. It is nil after a successful Enable.
func VerifyError() error {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return verifyErr
}

func verifyOwnedKinds() (map[string]string, error) {
	root, err := moduleRoot()
	if err != nil {
		return nil, err
	}
	return verifyKindFiles(root, Kinds(), SpecDir, LifecycleDir)
}

func verifyKindFiles(root string, kinds []string, specRel, lifecycleRel string) (map[string]string, error) {
	recorded := make(map[string]string, len(kinds))
	for _, kind := range kinds {
		specPath := filepath.Join(root, specRel, kind+".yaml")
		if _, err := fileutil.Stat(specPath); err != nil {
			return nil, fmt.Errorf("work pack kind %s spec: %w", kind, err)
		}
		if _, skip := kindsWithoutLifecycle[kind]; !skip {
			lifecyclePath := filepath.Join(root, lifecycleRel, kind+"_lifecycle.yaml")
			if _, err := fileutil.Stat(lifecyclePath); err != nil {
				return nil, fmt.Errorf("work pack kind %s lifecycle: %w", kind, err)
			}
		}
		recorded[kind] = specPath
	}
	return recorded, nil
}

var workpackGetwd = fileutil.Getwd

func moduleRoot() (string, error) {
	return fileutil.ResolveModuleRootWith("", "github.com/zqk-os/zqk", workpackGetwd, nil)
}
