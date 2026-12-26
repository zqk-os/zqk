// Package packrecord verifies an uploaded spec pack and records its specs
// so those kinds load as typed objects. Spec-only packs need no rebuild.
package packrecord

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	manifestName    = "kindpack.yaml"
	specSubdir      = "specs"
	lifecycleSubdir = "lifecycles"
	storeDirName    = "installed-packs"
	dirPerm         = paths.DirPerm755
	filePerm        = paths.FilePerm644
)

// Manifest is the pack's declaration of the kinds it owns.
type Manifest struct {
	Name  string   `yaml:"name"`
	Kinds []string `yaml:"kinds"`
}

type verifiedPack struct {
	manifest Manifest
	specData map[string][]byte
	lifeData map[string][]byte
}

// Install verifies src and copies the formal specs into the project store.
// The same process can load the new kinds immediately.
func Install(src, projectRoot string) (Manifest, error) {
	vp, err := verify(src)
	if err != nil {
		return Manifest{}, err
	}
	if err := strutil.ErrorOnBlank(projectRoot, "pack record: project root is empty"); err != nil {
		return Manifest{}, err
	}
	dest := recordDir(projectRoot, vp.manifest.Name)
	if _, err := fileutil.Stat(dest); err == nil {
		return Manifest{}, fmt.Errorf("pack record: %s is already recorded", vp.manifest.Name)
	}
	if err := writeVerified(dest, vp); err != nil {
		if remErr := fileutil.RemoveAll(dest); remErr != nil {
			logging.LogSwallowedError(remErr)
		}
		return Manifest{}, err
	}
	if err := register(dest); err != nil {
		return Manifest{}, err
	}
	return vp.manifest, nil
}

// Load registers every recorded pack under the project root.
func Load(projectRoot string) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	store := filepath.Join(projectRoot, paths.ProjectDataDir, storeDirName)
	buckets, err := fileutil.ReadDir(store)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("pack record: %w", err)
	}
	for _, bucket := range buckets {
		if !bucket.IsDir() {
			continue
		}
		packs, err := fileutil.ReadDir(filepath.Join(store, bucket.Name()))
		if err != nil {
			return fmt.Errorf("pack record: %w", err)
		}
		for _, pack := range packs {
			if !pack.IsDir() {
				continue
			}
			dir := filepath.Join(store, bucket.Name(), pack.Name())
			if _, err := fileutil.Stat(filepath.Join(dir, manifestName)); err != nil {
				continue
			}
			if err := register(dir); err != nil {
				return err
			}
		}
	}
	return nil
}

func verify(src string) (verifiedPack, error) {
	data, err := fileutil.ReadFile(filepath.Join(src, manifestName))
	if err != nil {
		return verifiedPack{}, fmt.Errorf("pack record: %w", err)
	}
	var manifest Manifest
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		return verifiedPack{}, fmt.Errorf("pack record: manifest: %w", err)
	}
	if err := validName(manifest.Name); err != nil {
		return verifiedPack{}, err
	}
	if len(manifest.Kinds) == 0 {
		return verifiedPack{}, fmt.Errorf("pack record: %s declares no kinds", manifest.Name)
	}
	seen := make(map[string]struct{}, len(manifest.Kinds))
	specBytes := make(map[string][]byte, len(manifest.Kinds))
	lifeBytes := make(map[string][]byte, len(manifest.Kinds))
	for _, kind := range manifest.Kinds {
		if err := validName(kind); err != nil {
			return verifiedPack{}, fmt.Errorf("pack record: kind %q: %w", kind, err)
		}
		if _, ok := seen[kind]; ok {
			return verifiedPack{}, fmt.Errorf("pack record: duplicate kind %s", kind)
		}
		seen[kind] = struct{}{}
		specPath := filepath.Join(src, specSubdir, kind+".yaml")
		specData, err := fileutil.ReadFile(specPath)
		if err != nil {
			return verifiedPack{}, fmt.Errorf("pack record: kind %s spec: %w", kind, err)
		}
		var spec struct {
			Ontology string `yaml:"ontology"`
		}
		if err := yaml.Unmarshal(specData, &spec); err != nil {
			return verifiedPack{}, fmt.Errorf("pack record: kind %s spec: %w", kind, err)
		}
		if spec.Ontology != kind {
			return verifiedPack{}, fmt.Errorf("pack record: kind %s spec ontology is %q", kind, spec.Ontology)
		}
		lifePath := filepath.Join(src, lifecycleSubdir, kind+"_lifecycle.yaml")
		lifeData, err := fileutil.ReadFile(lifePath)
		if err != nil {
			return verifiedPack{}, fmt.Errorf("pack record: kind %s lifecycle: %w", kind, err)
		}
		var life map[string]any
		if err := yaml.Unmarshal(lifeData, &life); err != nil || len(life) == 0 {
			return verifiedPack{}, fmt.Errorf("pack record: kind %s lifecycle is not a spec", kind)
		}
		specBytes[kind] = specData
		lifeBytes[kind] = lifeData
	}
	return verifiedPack{
		manifest: manifest,
		specData: specBytes,
		lifeData: lifeBytes,
	}, nil
}

func writeVerified(dest string, vp verifiedPack) error {
	if err := fileutil.MkdirAll(filepath.Join(dest, specSubdir), dirPerm); err != nil {
		return err
	}
	if err := fileutil.MkdirAll(filepath.Join(dest, lifecycleSubdir), dirPerm); err != nil {
		return err
	}
	encoded, err := yaml.Marshal(vp.manifest)
	if err != nil {
		return err
	}
	if err := fileutil.WriteFile(filepath.Join(dest, manifestName), encoded, filePerm); err != nil {
		return err
	}
	for _, kind := range vp.manifest.Kinds {
		specName := kind + ".yaml"
		if err := fileutil.WriteFile(filepath.Join(dest, specSubdir, specName), vp.specData[kind], filePerm); err != nil {
			return err
		}
		lifeName := kind + "_lifecycle.yaml"
		if err := fileutil.WriteFile(filepath.Join(dest, lifecycleSubdir, lifeName), vp.lifeData[kind], filePerm); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dest string) error {
	in, err := fileutil.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := in.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()
	out, err := fileutil.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		if closeErr := out.Close(); closeErr != nil {
			return errors.Join(err, closeErr)
		}
		return err
	}
	return out.Close()
}

func register(dir string) error {
	objects.AddSpecRoot(filepath.Join(dir, specSubdir))
	objects.AddLifecycleRoot(filepath.Join(dir, lifecycleSubdir))
	return nil
}

func recordDir(projectRoot, name string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, storeDirName, bucket(name), name)
}

func bucket(name string) string {
	if name == "" {
		return ""
	}
	return name[:1]
}

func validName(name string) error {
	if name == "" || len(name) > 63 {
		return fmt.Errorf("pack record: name %q is empty or too long", name)
	}
	for i, r := range name {
		if r == '-' {
			if i == 0 {
				return fmt.Errorf("pack record: name %q must start with a letter", name)
			}
			continue
		}
		isASCIILower := r >= 'a' && r <= 'z'
		isASCIIDigit := r >= '0' && r <= '9'
		if !isASCIILower {
			if isASCIIDigit && i > 0 {
				continue
			}
			return fmt.Errorf("pack record: name %q must be ASCII lowercase letters, digits, and hyphens", name)
		}
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("pack record: name %q is not a single path segment", name)
	}
	return nil
}
