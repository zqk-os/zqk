// Package packagereadme generates and verifies pkg/README.md and internal/README.md
// package catalog indexes so documentation cannot drift from the live filesystem.
package packagereadme

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// TargetPkg is the public packages catalog under pkg/.
	TargetPkg = "pkg"
	// TargetInternal is the internal packages catalog under internal/.
	TargetInternal = "internal"

	defaultModulePath = "github.com/zqk-os/zqk"
	descMaxLen        = 130
	readmeDescMinLen  = 20
	goDocMinLen       = 20
)

// DriftFinding reports a stale catalog README relative to the live tree.
type DriftFinding struct {
	Target  string
	Path    string
	Message string
}

// SyncOptions controls catalog rewrite behavior.
type SyncOptions struct {
	Targets          []string
	DryRun           bool
	ExtraWriteGuards []string
}

// SyncResult summarizes sync / dry-run outcomes.
type SyncResult struct {
	DryRun      bool
	Updated     []string
	WouldUpdate []string
	Unchanged   []string
}

type packageInfo struct {
	Name        string
	ImportPath  string
	ImplCount   int
	TestCount   int
	Subpkgs     []string
	HasReadme   bool
	Description string
}

// NormalizeTargets returns the catalog targets to process.
func NormalizeTargets(targets []string) ([]string, error) {
	if len(targets) == 0 {
		return []string{TargetPkg, TargetInternal}, nil
	}
	out := make([]string, 0, len(targets))
	seen := map[string]struct{}{}
	for _, raw := range targets {
		t := strings.TrimSpace(raw)
		if t == "" || t == "all" {
			for _, def := range []string{TargetPkg, TargetInternal} {
				if _, ok := seen[def]; !ok {
					seen[def] = struct{}{}
					out = append(out, def)
				}
			}
			continue
		}
		if t != TargetPkg && t != TargetInternal {
			return nil, errfmt.Errorf("unknown package README catalog target %q (expected: pkg, internal, or all)", t)
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out, nil
}

// GenerateIndex renders the catalog README content for target ("pkg" or "internal").
func GenerateIndex(repoRoot, target string) (string, error) {
	if target != TargetPkg && target != TargetInternal {
		return "", errfmt.Errorf("unknown package README catalog target %q", target)
	}
	baseDir := filepath.Join(repoRoot, target)
	info, err := fileutil.Stat(baseDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	if !info.IsDir() {
		return "", errfmt.Errorf("%s is not a directory", baseDir)
	}

	importPrefix := modulePathFromGoMod(repoRoot) + "/" + target
	infos, err := collectCatalogPackageInfos(baseDir, importPrefix)
	if err != nil {
		return "", err
	}
	return renderCatalogIndex(target, importPrefix, infos), nil
}

func collectCatalogPackageInfos(baseDir, importPrefix string) ([]packageInfo, error) {
	entries, err := fileutil.ReadDir(baseDir)
	if err != nil {
		return nil, err
	}
	var subdirs []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(baseDir, e.Name())
		if isSymlinkPath(full) {
			continue
		}
		subdirs = append(subdirs, e.Name())
	}
	sort.Strings(subdirs)

	var infos []packageInfo
	for _, name := range subdirs {
		pi, inspErr := inspectPackage(baseDir, name, importPrefix)
		if inspErr != nil {
			return nil, inspErr
		}
		if pi.ImplCount > 0 || pi.TestCount > 0 || len(pi.Subpkgs) > 0 || pi.HasReadme {
			infos = append(infos, pi)
		}
	}
	return infos, nil
}

func catalogIndexTitles(target string) (title, sectionTitle string) {
	title = "Packages Directory"
	sectionTitle = "Packages Index"
	if target == TargetInternal {
		return "Internal Packages Directory", "Internal Packages Index"
	}
	return title, sectionTitle
}

func formatCatalogSubpkgsCol(subpkgs []string) string {
	if len(subpkgs) == 0 {
		return "-"
	}
	if len(subpkgs) > 3 {
		return strings.Join(subpkgs[:2], ", ") + fmt.Sprintf(", +%d more", len(subpkgs)-2)
	}
	return strings.Join(subpkgs, ", ")
}

func writeCatalogIndexTable(b *strings.Builder, infos []packageInfo) {
	b.WriteString("| Package | Import Path | Files | Tests | Subpackages | README | Description |\n")
	b.WriteString("|---------|-------------|-------|-------|-------------|--------|-------------|\n")
	for _, pi := range infos {
		pkgLink := fmt.Sprintf("[%s](./%s/)", pi.Name, pi.Name)
		importPath := "`" + pi.ImportPath + "`"
		filesCol := fmt.Sprintf("%d+%d", pi.ImplCount, pi.TestCount)
		testsCol := fmt.Sprintf("%d", pi.TestCount)
		readmeCol := strutil.GlyphFailureEmoji + " -"
		if pi.HasReadme {
			readmeCol = fmt.Sprintf(strutil.GlyphSuccessEmoji+" [README](./%s/README.md)", pi.Name)
		}
		fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s | %s |\n",
			pkgLink, importPath, filesCol, testsCol, formatCatalogSubpkgsCol(pi.Subpkgs), readmeCol, pi.Description)
	}
}

func writeCatalogStructureTree(b *strings.Builder, target string, infos []packageInfo) {
	b.WriteString("\n## Package Structure\n\n```\n")
	b.WriteString(target + "/\n")
	for _, pi := range infos {
		descHint := ""
		if pi.Description != "" {
			hint := pi.Description
			hintRunes := []rune(hint)
			if len(hintRunes) > 60 {
				hint = string(hintRunes[:60])
			}
			descHint = "          # " + hint
		}
		b.WriteString("├── " + pi.Name + "/" + descHint + "\n")
		for _, s := range pi.Subpkgs {
			b.WriteString("│   └── " + s + "/\n")
		}
	}
	b.WriteString("```\n")
}

func renderCatalogIndex(target, importPrefix string, infos []packageInfo) string {
	isInternal := target == TargetInternal
	title, sectionTitle := catalogIndexTitles(target)

	var b strings.Builder
	b.WriteString("# " + title + "\n\n")
	b.WriteString("**Status**: Active  \n")
	b.WriteString("**Last Updated**: AUTO-GENERATED - Do not edit manually\n\n")
	b.WriteString("This directory contains Go packages for the ZQK project. Each package is a modular component with a defined boundary and contract.\n\n")
	b.WriteString("**" + strutil.GlyphWarning + " This README is auto-generated. To update it, run:**\n")
	b.WriteString("```bash\n")
	b.WriteString("./scripts/open-core/generate-code-readme-index.sh " + target + "\n")
	b.WriteString("```\n\n")
	b.WriteString("## " + sectionTitle + "\n\n")
	writeCatalogIndexTable(&b, infos)
	writeCatalogStructureTree(&b, target, infos)
	b.WriteString("\n## Usage\n\n")
	b.WriteString("Import packages using their canonical import path:\n\n```go\n")
	examplePkg := "agentfeed"
	if isInternal {
		examplePkg = "codegen"
	}
	fmt.Fprintf(&b, "import %q\n", importPrefix+"/"+examplePkg)
	b.WriteString("```\n\n## Related Documentation\n\n")
	b.WriteString("- [Project README](../README.md) - Project overview\n")
	b.WriteString("- [Architecture Docs](../docs/architecture/) - System architecture\n")
	b.WriteString("- [Verifiable Decomposition Spine](../docs/architecture/VERIFIABLE_DECOMPOSITION_SPINE.md) - Done-gates and contracts\n\n")
	b.WriteString("---\n\n")
	b.WriteString("*This README was auto-generated. Packages are discovered dynamically from the file system.*\n")
	return b.String()
}

// DetectDrift compares on-disk catalog READMEs against regenerated content.
func DetectDrift(repoRoot string, targets []string) ([]DriftFinding, error) {
	normalized, err := NormalizeTargets(targets)
	if err != nil {
		return nil, err
	}
	var findings []DriftFinding
	for _, target := range normalized {
		baseDir := filepath.Join(repoRoot, target)
		if _, statErr := fileutil.Stat(baseDir); fileutil.IsNotExist(statErr) {
			continue
		}
		expected, genErr := GenerateIndex(repoRoot, target)
		if genErr != nil {
			return nil, genErr
		}
		if expected == "" {
			continue
		}
		rel := filepath.ToSlash(filepath.Join(target, "README.md"))
		path := filepath.Join(repoRoot, target, "README.md")
		current, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			if fileutil.IsNotExist(readErr) {
				findings = append(findings, DriftFinding{
					Target:  target,
					Path:    rel,
					Message: fmt.Sprintf("missing %s; run %s", rel, paths.CLIUsage("system", "sync-package-readme-index", "--target", target)),
				})
				continue
			}
			return nil, readErr
		}
		if string(current) != expected {
			findings = append(findings, DriftFinding{
				Target:  target,
				Path:    rel,
				Message: fmt.Sprintf("stale package catalog %s; run %s", rel, paths.CLIUsage("system", "sync-package-readme-index", "--target", target)),
			})
		}
	}
	return findings, nil
}

// Sync rewrites catalog READMEs to match the live package tree.
func Sync(repoRoot string, opts SyncOptions) (*SyncResult, error) {
	targets, err := NormalizeTargets(opts.Targets)
	if err != nil {
		return nil, err
	}

	var planned []string
	for _, target := range targets {
		planned = append(planned, filepath.Join(repoRoot, target, "README.md"))
	}
	planned = append(planned, opts.ExtraWriteGuards...)
	if err := ValidateWriteTargets(repoRoot, planned); err != nil {
		return nil, err
	}

	res := &SyncResult{DryRun: opts.DryRun}
	for _, target := range targets {
		baseDir := filepath.Join(repoRoot, target)
		if _, statErr := fileutil.Stat(baseDir); fileutil.IsNotExist(statErr) {
			continue
		}
		expected, genErr := GenerateIndex(repoRoot, target)
		if genErr != nil {
			return nil, genErr
		}
		if expected == "" {
			continue
		}
		rel := filepath.ToSlash(filepath.Join(target, "README.md"))
		path := filepath.Join(repoRoot, target, "README.md")
		current, readErr := fileutil.ReadFile(path)
		if readErr != nil && !fileutil.IsNotExist(readErr) {
			return nil, readErr
		}
		if readErr == nil && string(current) == expected {
			res.Unchanged = append(res.Unchanged, rel)
			continue
		}
		if opts.DryRun {
			res.WouldUpdate = append(res.WouldUpdate, rel)
			continue
		}
		if err := fileutil.WriteFileAtomic(path, []byte(expected), paths.FilePerm600); err != nil {
			return nil, errfmt.Newf("write %s", rel).Wrap(err)
		}
		res.Updated = append(res.Updated, rel)
	}
	return res, nil
}

func ValidateWriteTargets(repoRoot string, writeTargets []string) error {
	credPath := filepath.Clean(paths.CredentialsPath(repoRoot))
	for _, target := range writeTargets {
		clean := filepath.Clean(target)
		if clean == credPath {
			return errfmt.Errorf("refusing to clobber project credentials at %s", credPath)
		}
		if isREADMERelated(clean) && isSymlinkPath(clean) {
			return errfmt.Errorf("refusing write to symlinked README target %s", clean)
		}
	}
	return nil
}

func isREADMERelated(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return base == "readme.md" || base == "readme" || strings.HasPrefix(base, "readme.")
}

func isSymlinkPath(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

func modulePathFromGoMod(repoRoot string) string {
	data, err := fileutil.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		return defaultModulePath
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			mod := strings.TrimSpace(strings.TrimPrefix(line, "module "))
			if mod != "" {
				return mod
			}
		}
	}
	return defaultModulePath
}

func inspectPackage(baseDir, pkgName, importPrefix string) (packageInfo, error) {
	pkgDir := filepath.Join(baseDir, pkgName)
	entries, err := fileutil.ReadDir(pkgDir)
	if err != nil {
		return packageInfo{}, err
	}

	var implFiles, testFiles, subpkgs []string
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(pkgDir, name)
		if appledouble.SkipPathInTreeWalk(full) || strings.HasPrefix(name, "._") {
			continue
		}
		if isSymlinkPath(full) {
			continue
		}
		if e.IsDir() {
			if strings.HasPrefix(name, ".") {
				continue
			}
			hasGo, subErr := dirHasGoFiles(full)
			if subErr != nil {
				return packageInfo{}, subErr
			}
			if hasGo {
				subpkgs = append(subpkgs, name)
			}
			continue
		}
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		if strings.HasSuffix(name, "_test.go") {
			testFiles = append(testFiles, name)
		} else {
			implFiles = append(implFiles, name)
		}
	}
	sort.Strings(subpkgs)

	readmePath := filepath.Join(pkgDir, "README.md")
	hasReadme := false
	if st, stErr := fileutil.Stat(readmePath); stErr == nil && st.Mode().IsRegular() && !isSymlinkPath(readmePath) {
		hasReadme = true
	}

	desc := ""
	if hasReadme {
		if readmeDesc := extractReadmeDescription(readmePath); len(readmeDesc) > readmeDescMinLen {
			desc = readmeDesc
		}
	}
	if desc == "" {
		if fb, ok := packageFallbackDescriptions[pkgName]; ok {
			desc = fb
		}
	}
	if desc == "" {
		if goComment := extractGoDocComment(pkgDir); len(goComment) > goDocMinLen {
			desc = goComment
		}
	}
	if desc == "" {
		desc = fmt.Sprintf("%s component and domain abstractions for ZQK Core.", strings.Title(pkgName)) //nolint:staticcheck // match Python .title() for synthesized fallback
	}
	desc = sanitizeDescription(desc)

	return packageInfo{
		Name:        pkgName,
		ImportPath:  importPrefix + "/" + pkgName,
		ImplCount:   len(implFiles),
		TestCount:   len(testFiles),
		Subpkgs:     subpkgs,
		HasReadme:   hasReadme,
		Description: desc,
	}, nil
}

func dirHasGoFiles(dir string) (bool, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(dir, name)
		if e.IsDir() || appledouble.SkipPathInTreeWalk(full) || strings.HasPrefix(name, "._") || isSymlinkPath(full) {
			continue
		}
		if strings.HasSuffix(name, ".go") {
			return true, nil
		}
	}
	return false, nil
}

func sanitizeDescription(desc string) string {
	desc = htmlTagRe.ReplaceAllString(desc, "")
	desc = strings.ReplaceAll(desc, "|", "/")
	desc = strings.ReplaceAll(desc, "\n", " ")
	desc = strings.TrimSpace(desc)
	runes := []rune(desc)
	if len(runes) > descMaxLen {
		trimmed := strings.TrimRight(string(runes[:descMaxLen-3]), " ")
		desc = trimmed + "..."
	}
	return desc
}

var htmlTagRe = regexp.MustCompile(`(?i)</?[a-zA-Z0-9]+[^>]*>`)

func extractReadmeDescription(readmePath string) string {
	data, err := fileutil.ReadFile(readmePath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") ||
			strings.HasPrefix(line, "**") ||
			strings.HasPrefix(line, "[!") ||
			strings.HasPrefix(line, "```") ||
			strings.HasPrefix(line, "---") ||
			strings.HasPrefix(line, "|") ||
			strings.HasPrefix(line, "Status:") {
			continue
		}
		clean := htmlTagRe.ReplaceAllString(line, "")
		clean = markdownLinkRe.ReplaceAllString(clean, "$1")
		clean = strings.ReplaceAll(clean, "`", "")
		clean = strings.TrimSpace(clean)
		if len(clean) > 15 {
			return clean
		}
	}
	return ""
}

var markdownLinkRe = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)

var packageDeclRe = regexp.MustCompile(`(?s)(?:/\*[\s\S]*?\*/|(?://[^\n]*\n)+)\s*package\s+([a-zA-Z0-9_]+)`)

func extractGoDocComment(pkgDir string) string {
	entries, err := fileutil.ReadDir(pkgDir)
	if err != nil {
		return ""
	}
	var goFiles []string
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(pkgDir, name)
		if e.IsDir() || appledouble.SkipPathInTreeWalk(full) || strings.HasPrefix(name, "._") || isSymlinkPath(full) {
			continue
		}
		if strings.HasSuffix(name, ".go") {
			goFiles = append(goFiles, name)
		}
	}
	sort.Strings(goFiles)
	if len(goFiles) == 0 {
		return ""
	}

	var candidates []string
	for _, f := range goFiles {
		if f == "doc.go" {
			candidates = append(candidates, f)
		}
	}
	for _, f := range goFiles {
		if !strings.HasSuffix(f, "_test.go") && f != "doc.go" {
			candidates = append(candidates, f)
		}
	}
	for _, f := range goFiles {
		if strings.HasSuffix(f, "_test.go") {
			candidates = append(candidates, f)
		}
	}

	for _, fname := range candidates {
		data, readErr := fileutil.ReadFile(filepath.Join(pkgDir, fname))
		if readErr != nil {
			continue
		}
		m := packageDeclRe.FindStringSubmatch(string(data))
		if m == nil {
			continue
		}
		rawComment := m[0]
		if idx := strings.LastIndex(rawComment, "package"); idx >= 0 {
			rawComment = rawComment[:idx]
		}
		rawComment = strings.TrimSpace(rawComment)
		var lines []string
		for _, line := range strings.Split(rawComment, "\n") {
			line = strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "//"):
				lines = append(lines, strings.TrimSpace(line[2:]))
			case strings.HasPrefix(line, "/*"):
				lines = append(lines, strings.TrimSpace(line[2:]))
			case strings.HasSuffix(line, "*/"):
				lines = append(lines, strings.TrimSpace(strings.TrimSuffix(line, "*/")))
			case strings.HasPrefix(line, "*"):
				lines = append(lines, strings.TrimSpace(line[1:]))
			default:
				lines = append(lines, line)
			}
		}
		var kept []string
		for _, l := range lines {
			if l == "" ||
				strings.HasPrefix(l, "BLI-") ||
				strings.HasPrefix(l, "PRI-") ||
				strings.HasPrefix(l, "Copyright") ||
				strings.HasPrefix(l, "SPDX") ||
				strings.HasPrefix(l, "Code generated") ||
				strings.HasPrefix(l, "+build") ||
				strings.HasPrefix(l, "//go:build") ||
				strings.HasPrefix(l, "go:build") ||
				strings.HasPrefix(l, "/*go:build") {
				continue
			}
			kept = append(kept, l)
		}
		clean := strings.Join(kept, " ")
		clean = packagePrefixRe.ReplaceAllString(clean, "")
		clean = htmlTagRe.ReplaceAllString(clean, "")
		clean = strings.TrimSpace(clean)
		if clean == "" {
			continue
		}
		runes := []rune(clean)
		runes[0] = unicode.ToUpper(runes[0])
		return string(runes)
	}
	return ""
}

var packagePrefixRe = regexp.MustCompile(`(?i)^package\s+[a-zA-Z0-9_]+\s+(?:provides\s+|implements\s+|defines\s+|is\s+|contains\s+)?`)
