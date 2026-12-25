package paths

import (
	"path/filepath"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ObjectSpecDomainDirs are the on-disk buckets under object specs (studio layout).
// Community kernels may keep specs flat beside these names. Lifecycles use the same buckets.
var ObjectSpecDomainDirs = []string{
	"dna", "kernel", "pm", "qa", "agent", "platform",
	"work", "org", "decision", "display", "evolution",
	"interface", "library", "metric", "pipeline", "release",
	"vocabulary", "workflow", "code-eval",
}

// domainFiles is keyed by dir+\0+fileName (closed spec/lifecycle tree).
var (
	domainFiles            stampmemo.Table[string]
	domainExistingDirs     stampmemo.Table[[]string]
	domainFileLastHitPaths sync.Map // key (dir+"\x00"+fileName) -> last existing path
)

// existingDomainDirs returns the subset of ObjectSpecDomainDirs that currently exist under dir,
// memoized by dir's own mtime stamp (creating/removing a subdirectory updates dir's mtime).
func existingDomainDirs(dir string) []string {
	if dir == "" {
		return nil
	}
	dirStamp := stampmemo.Of(dir)
	if dirStamp == 0 {
		return nil
	}
	dirs, loadErr := domainExistingDirs.Load(dir, dirStamp, func() ([]string, error) {
		entries, err := fileutil.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		present := make(map[string]struct{}, len(entries))
		for _, e := range entries {
			if e.IsDir() {
				present[e.Name()] = struct{}{}
			}
		}
		out := make([]string, 0, len(present))
		for _, domain := range ObjectSpecDomainDirs {
			if _, ok := present[domain]; ok {
				out = append(out, domain)
			}
		}
		return out, nil
	})
	if loadErr != nil {
		return nil
	}
	return dirs
}

// existingDomainPathCandidates lists flat then existing domain-bucket paths for fileName under dir.
func existingDomainPathCandidates(dir, fileName string) []string {
	if dir == "" || fileName == "" {
		return nil
	}
	domains := existingDomainDirs(dir)
	out := make([]string, 0, 1+len(domains))
	out = append(out, filepath.Join(dir, fileName))
	for _, domain := range domains {
		out = append(out, filepath.Join(dir, domain, fileName))
	}
	return out
}

// ObjectSpecFileName is the YAML filename for an object kind spec.
func ObjectSpecFileName(kind string) string {
	if kind == "" {
		return ""
	}
	return kind + YAMLExtension
}

// DomainPathCandidates lists flat then domain-bucket paths for fileName under dir.
func DomainPathCandidates(dir, fileName string) []string {
	if dir == "" || fileName == "" {
		return nil
	}
	out := make([]string, 0, 1+len(ObjectSpecDomainDirs))
	out = append(out, filepath.Join(dir, fileName))
	for _, domain := range ObjectSpecDomainDirs {
		out = append(out, filepath.Join(dir, domain, fileName))
	}
	return out
}

// ObjectSpecPathCandidates lists flat then domain-bucket paths for a kind spec.
func ObjectSpecPathCandidates(specsDir, kind string) []string {
	return DomainPathCandidates(specsDir, ObjectSpecFileName(kind))
}

// DomainTreeStamp is the newest mtime of dir and its existing domain buckets.
// Adding a file in kernel/ does not bump dir's mtime; stamp the existing buckets too.
func DomainTreeStamp(dir string) stampmemo.Stamp {
	if dir == "" {
		return 0
	}
	dirStamp := stampmemo.Of(dir)
	if dirStamp == 0 {
		return 0
	}
	domains := existingDomainDirs(dir)
	if len(domains) == 0 {
		return dirStamp
	}
	cands := make([]string, 0, len(domains))
	for _, domain := range domains {
		cands = append(cands, filepath.Join(dir, domain))
	}
	return stampmemo.Combine(dirStamp, stampmemo.OfAll(cands...))
}

// FindDomainFile returns the first existing candidate for fileName under dir.
// Missing files are "". Only existing domain subdirectories are statted so hot lookups
// avoid 20 os.Stat syscalls per call while preserving immediate create/delete visibility.
func FindDomainFile(dir, fileName string) string {
	if dir == "" || fileName == "" {
		return ""
	}
	key := dir + "\x00" + fileName
	flatPath := filepath.Join(dir, fileName)
	if prev, ok := domainFileLastHitPaths.Load(key); ok {
		if prevPath, isStr := prev.(string); isStr && prevPath != "" {
			if prevPath == flatPath {
				if stampmemo.Of(prevPath) != 0 {
					return prevPath
				}
			} else if stampmemo.Of(prevPath) != 0 && stampmemo.Of(flatPath) == 0 {
				if hit, okFast := verifyDomainFastHit(dir, fileName, prevPath); okFast {
					return hit
				}
			}
		}
	}
	if stampmemo.Of(dir) == 0 {
		domainFileLastHitPaths.Delete(key)
		return ""
	}
	cands := existingDomainPathCandidates(dir, fileName)
	hit, err := domainFiles.Load(key, stampmemo.OfAll(cands...), func() (string, error) {
		return stampmemo.FirstExisting(cands), nil
	})
	if err != nil {
		fileutil.ObserveSwallowedError(err)
		hit = ""
	}
	if hit != "" {
		domainFileLastHitPaths.Store(key, hit)
	} else {
		domainFileLastHitPaths.Delete(key)
	}
	return hit
}

// verifyDomainFastHit checks only existing domain directories ordered ahead of prevPath
// so a newly created higher-priority domain file still shadows prevPath immediately.
func verifyDomainFastHit(dir, fileName, prevPath string) (string, bool) {
	domains := existingDomainDirs(dir)
	for _, domain := range domains {
		cand := filepath.Join(dir, domain, fileName)
		if cand == prevPath {
			return prevPath, true
		}
		if stampmemo.Of(cand) != 0 {
			return cand, true
		}
	}
	return "", false
}

// FindObjectSpecFile returns the first existing candidate for kind under specsDir.
func FindObjectSpecFile(specsDir, kind string) (string, error) {
	if specsDir == "" || kind == "" {
		return "", errfmt.Errorf("object spec %s not found", kind)
	}
	if hit := FindDomainFile(specsDir, ObjectSpecFileName(kind)); hit != "" {
		return hit, nil
	}
	return "", errfmt.Errorf("object spec %s not found", kind)
}

// FindLifecycleFile returns the first existing {kind}_lifecycle.yaml under dir.
func FindLifecycleFile(dir, kind string) string {
	if kind == "" {
		return ""
	}
	return FindDomainFile(dir, kind+"_lifecycle.yaml")
}
