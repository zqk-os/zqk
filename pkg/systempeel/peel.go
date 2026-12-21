package systempeel

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// LargeFileReport describes a source file exceeding a lines-of-code threshold.
type LargeFileReport struct {
	RelativePath string `json:"relative_path"`
	LinesOfCode  int    `json:"lines_of_code"`
	BaseName     string `json:"base_name"`
}

// PeeledCommandMetadata captures the modularity metrics of a peeled system command.
type PeeledCommandMetadata struct {
	Name        string            `json:"name"`
	PackagePath string            `json:"package_path"`
	LinesOfCode int               `json:"lines_of_code"`
	Subcommands []string          `json:"subcommands,omitempty"`
	LargeFiles  []LargeFileReport `json:"large_files,omitempty"`
}

// SystemInspector provides structural inspection into cmd/zqk/system modularity.
type SystemInspector struct {
	RootDir string
}

// NewSystemInspector creates a new SystemInspector rooted at rootDir.
func NewSystemInspector(rootDir string) *SystemInspector {
	return &SystemInspector{RootDir: rootDir}
}

type goFileInfo struct {
	baseName string
	relPath  string
	loc      int
}

func (si *SystemInspector) scanGoFiles(pkgRelPath string) ([]goFileInfo, error) {
	if si == nil {
		return nil, fmt.Errorf("system inspector is nil")
	}
	fullPath := filepath.Join(si.RootDir, pkgRelPath)
	entries, err := fileutil.ReadDir(fullPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read package dir %s: %w", fullPath, err)
	}

	var files []goFileInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		filePath := filepath.Join(fullPath, entry.Name())
		content, err := fileutil.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("failed to read file %s: %w", filePath, err)
		}
		lines := strings.Split(string(content), "\n")
		files = append(files, goFileInfo{
			baseName: entry.Name(),
			relPath:  filepath.Join(pkgRelPath, entry.Name()),
			loc:      len(lines),
		})
	}
	return files, nil
}

// InspectSystemPackage scans a system package directory and calculates file counts and LOC.
func (si *SystemInspector) InspectSystemPackage(pkgRelPath string) (*PeeledCommandMetadata, error) {
	files, err := si.scanGoFiles(pkgRelPath)
	if err != nil {
		return nil, err
	}

	totalLOC := 0
	var subcommands []string
	var largeFiles []LargeFileReport

	for _, f := range files {
		totalLOC += f.loc
		base := strings.TrimSuffix(f.baseName, ".go")
		subcommands = append(subcommands, base)

		if f.loc > 1000 {
			largeFiles = append(largeFiles, LargeFileReport{
				RelativePath: f.relPath,
				LinesOfCode:  f.loc,
				BaseName:     f.baseName,
			})
		}
	}

	sort.Slice(largeFiles, func(i, j int) bool {
		return largeFiles[i].LinesOfCode > largeFiles[j].LinesOfCode
	})

	return &PeeledCommandMetadata{
		Name:        filepath.Base(pkgRelPath),
		PackagePath: pkgRelPath,
		LinesOfCode: totalLOC,
		Subcommands: subcommands,
		LargeFiles:  largeFiles,
	}, nil
}

// FindFilesExceedingThreshold finds all Go files in pkgRelPath with LOC > maxLOC.
func (si *SystemInspector) FindFilesExceedingThreshold(pkgRelPath string, maxLOC int) ([]LargeFileReport, error) {
	files, err := si.scanGoFiles(pkgRelPath)
	if err != nil {
		return nil, err
	}

	var results []LargeFileReport
	for _, f := range files {
		if f.loc > maxLOC {
			results = append(results, LargeFileReport{
				RelativePath: f.relPath,
				LinesOfCode:  f.loc,
				BaseName:     f.baseName,
			})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].LinesOfCode > results[j].LinesOfCode
	})

	return results, nil
}

// PeeledComponentRegistry maintains registered modular system components.
type PeeledComponentRegistry struct {
	mu         sync.RWMutex
	components map[string]*PeeledCommandMetadata
}

// Global registry instance.
var globalRegistry = &PeeledComponentRegistry{
	components: make(map[string]*PeeledCommandMetadata),
}

// GetGlobalRegistry returns the shared component registry.
func GetGlobalRegistry() *PeeledComponentRegistry {
	return globalRegistry
}

func clonePeeledMetadata(meta *PeeledCommandMetadata) *PeeledCommandMetadata {
	if meta == nil {
		return nil
	}
	cp := *meta
	if meta.Subcommands != nil {
		cp.Subcommands = append([]string(nil), meta.Subcommands...)
	}
	if meta.LargeFiles != nil {
		cp.LargeFiles = append([]LargeFileReport(nil), meta.LargeFiles...)
	}
	return &cp
}

// Register registers metadata for a peeled component.
func (r *PeeledComponentRegistry) Register(name string, meta *PeeledCommandMetadata) {
	if r == nil || meta == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.components == nil {
		r.components = make(map[string]*PeeledCommandMetadata)
	}
	r.components[name] = clonePeeledMetadata(meta)
}

// Get retrieves a defensive copy of metadata for a peeled component.
func (r *PeeledComponentRegistry) Get(name string) (*PeeledCommandMetadata, bool) {
	if r == nil {
		return nil, false
	}
	return concurrency.WithRLocked2(&r.mu, func() (*PeeledCommandMetadata, bool) {
		meta, ok := r.components[name]
		if !ok || meta == nil {
			return nil, false
		}
		return clonePeeledMetadata(meta), true
	})
}

// List returns defensive copies of all registered components sorted by name.
func (r *PeeledComponentRegistry) List() []*PeeledCommandMetadata {
	if r == nil {
		return nil
	}
	return concurrency.WithRLocked(&r.mu, func() []*PeeledCommandMetadata {
		var list []*PeeledCommandMetadata
		for _, comp := range r.components {
			if comp != nil {
				list = append(list, clonePeeledMetadata(comp))
			}
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].Name < list[j].Name
		})
		return list
	})
}

// AttachPeeledCommand binds a dynamically peeled command to a parent Cobra command tree.
func AttachPeeledCommand(parent *cobra.Command, cmd *cobra.Command) {
	if parent != nil && cmd != nil {
		parent.AddCommand(cmd)
	}
}
