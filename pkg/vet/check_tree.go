package vet

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CheckTreePolice inspects the repo tree for forbidden paths, files, archive leaks, and script references.
func CheckTreePolice(root string, cfg *GatesConfig) ([]Finding, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	tp := cfg.TreePolice
	var findings []Finding
	findings = append(findings, checkTreeForbiddenEntries(root, tp)...)
	findings = append(findings, checkTreeArchivedDocs(root, tp)...)
	findings = append(findings, checkTreeExtraScripts(root, tp)...)
	findings = append(findings, checkTreeForbiddenScriptRefs(root, tp)...)
	findings = append(findings, checkTreeDocHygiene(root)...)
	return findings, nil
}

func checkTreeForbiddenEntries(root string, tp TreePoliceConfig) []Finding {
	var findings []Finding
	for _, relPath := range tp.ForbiddenPaths {
		fullPath := filepath.Join(root, relPath)
		if _, err := fileutil.Stat(fullPath); err == nil {
			findings = append(findings, Finding{
				CheckID:  "tree/forbidden-path",
				Suite:    "tree_police",
				File:     relPath,
				Message:  "forbidden path present in public tree",
				Severity: SeverityError,
			})
		}
	}
	for _, relFile := range tp.ForbiddenFiles {
		fullFile := filepath.Join(root, relFile)
		if _, err := fileutil.Stat(fullFile); err == nil {
			findings = append(findings, Finding{
				CheckID:  "tree/forbidden-file",
				Suite:    "tree_police",
				File:     relFile,
				Message:  "forbidden file present in repository",
				Severity: SeverityError,
			})
		}
	}
	return findings
}

func checkTreeArchivedDocs(root string, tp TreePoliceConfig) []Finding {
	docDirs := tp.ArchivedDocDirs
	if len(docDirs) == 0 {
		docDirs = []string{"docs"}
	}
	docNames := tp.ArchivedDocNames
	if len(docNames) == 0 {
		docNames = []string{"archive", "_archive"}
	}
	docNameSet := make(map[string]struct{}, len(docNames))
	for _, n := range docNames {
		docNameSet[n] = struct{}{}
	}

	var findings []Finding
	for _, dir := range docDirs {
		dirPath := filepath.Join(root, dir)
		fi, err := fileutil.Stat(dirPath)
		if err != nil || !fi.IsDir() {
			continue
		}
		walkErr := filepath.WalkDir(dirPath, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				logging.LogSwallowedError(err)
				return nil
			}
			if _, ok := docNameSet[d.Name()]; ok {
				findings = append(findings, Finding{
					CheckID:  "tree/archived-docs",
					Suite:    "tree_police",
					File:     relPathOrFallback(root, path),
					Message:  "archived docs must not be present in public candidate docs",
					Severity: SeverityError,
				})
			}
			return nil
		})
		if walkErr != nil {
			logging.LogSwallowedError(walkErr)
		}
	}
	return findings
}

func checkTreeExtraScripts(root string, tp TreePoliceConfig) []Finding {
	if len(tp.AllowedScripts) == 0 && len(tp.AllowedScriptPrefixes) == 0 {
		return nil
	}
	scriptsDir := filepath.Join(root, "scripts")
	fi, err := fileutil.Stat(scriptsDir)
	if err != nil || !fi.IsDir() {
		return nil
	}

	var findings []Finding
	walkErr := filepath.WalkDir(scriptsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			logging.LogSwallowedError(err)
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".sh") && !strings.HasSuffix(name, ".py") {
			return nil
		}
		rel := relPathOrFallback(root, path)
		if isAllowedScript(filepath.ToSlash(rel), name, tp.AllowedScripts, tp.AllowedScriptPrefixes) {
			return nil
		}
		findings = append(findings, Finding{
			CheckID:  "tree/extra-script",
			Suite:    "tree_police",
			File:     rel,
			Message:  "extra unapproved script present in scripts/ (must be in open-core or standard overlays)",
			Severity: SeverityError,
		})
		return nil
	})
	if walkErr != nil {
		logging.LogSwallowedError(walkErr)
	}
	return findings
}

func checkTreeForbiddenScriptRefs(root string, tp TreePoliceConfig) []Finding {
	grepExempts := tp.GrepExemptions
	if len(grepExempts) == 0 {
		grepExempts = []string{"scripts/open-core/police-community-tree.sh", "pkg/vet/*", "config/gates.yaml"}
	}
	pathspecs := make([]string, 0, len(grepExempts)+1)
	pathspecs = append(pathspecs, ".")
	for _, ex := range grepExempts {
		pathspecs = append(pathspecs, ":!"+ex)
	}

	var findings []Finding
	for _, pattern := range tp.ForbiddenScriptReferences {
		matches, err := runGitGrep(root, pattern, pathspecs)
		if err != nil {
			logging.LogSwallowedError(err)
			continue
		}
		for _, m := range matches {
			findings = append(findings, Finding{
				CheckID:  "tree/forbidden-script-ref",
				Suite:    "tree_police",
				File:     m.File,
				Line:     m.Line,
				Message:  "references prohibited studio script (" + pattern + "): " + m.Content,
				Severity: SeverityError,
			})
		}
	}
	return findings
}

func checkTreeDocHygiene(root string) []Finding {
	docScanRoots := []string{"docs", "pkg", "internal"}
	forbiddenPhrases := []string{"test content", "lorem ipsum"}

	var findings []Finding
	for _, sr := range docScanRoots {
		srPath := filepath.Join(root, sr)
		fi, err := fileutil.Stat(srPath)
		if err != nil || !fi.IsDir() {
			continue
		}
		walkErr := filepath.WalkDir(srPath, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				logging.LogSwallowedError(err)
				return nil
			}
			relSlash := filepath.ToSlash(relPathOrFallback(root, path))
			if d.IsDir() {
				if d.Name() == "docs" && (strings.HasPrefix(relSlash, "pkg/") || strings.HasPrefix(relSlash, "internal/")) {
					findings = append(findings, Finding{
						CheckID:  "tree/forbidden-pkg-docs-dir",
						Suite:    "tree_police",
						File:     relSlash,
						Message:  "unstructured docs directory inside package tree; package docs must reside in README.md",
						Severity: SeverityError,
					})
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), ".md") {
				findings = append(findings, auditTreeMarkdownFile(path, relSlash, d, forbiddenPhrases)...)
			}
			return nil
		})
		if walkErr != nil {
			logging.LogSwallowedError(walkErr)
		}
	}
	return findings
}

func auditTreeMarkdownFile(path, relSlash string, d fs.DirEntry, forbiddenPhrases []string) []Finding {
	if strings.Contains(relSlash, "quality/codebase_evaluation/") || strings.Contains(relSlash, "quality/cef-runs/") {
		return nil
	}

	info, err := d.Info()
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	if d.Type()&os.ModeSymlink != 0 {
		if targetInfo, err := fileutil.Stat(path); err == nil {
			info = targetInfo
		}
	}

	if info.Size() < 50 {
		return []Finding{{
			CheckID:  "tree/doc-stub",
			Suite:    "tree_police",
			File:     relSlash,
			Message:  fmt.Sprintf("documentation file is an unacceptable stub (%d bytes; min 50 bytes required)", info.Size()),
			Severity: SeverityError,
		}}
	}

	contentBytes, err := fileutil.ReadFile(path)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}

	var findings []Finding
	content := string(contentBytes)
	contentLower := strings.ToLower(content)
	for _, phrase := range forbiddenPhrases {
		if strings.Contains(contentLower, phrase) {
			findings = append(findings, Finding{
				CheckID:  "tree/doc-placeholder-rubbish",
				Suite:    "tree_police",
				File:     relSlash,
				Message:  fmt.Sprintf("documentation file contains forbidden placeholder rubbish %q", phrase),
				Severity: SeverityError,
			})
			break
		}
	}

	if strings.Contains(content, "TODO_OVERWRITE") || strings.Contains(content, "REPLACE_ME") {
		findings = append(findings, Finding{
			CheckID:  "tree/doc-unexpanded-template",
			Suite:    "tree_police",
			File:     relSlash,
			Message:  "documentation file contains unexpanded template markers (TODO_OVERWRITE / REPLACE_ME)",
			Severity: SeverityError,
		})
	}
	return findings
}

func isAllowedScript(relSlash, name string, allowedScripts, allowedPrefixes []string) bool {
	for _, s := range allowedScripts {
		if name == s || relSlash == s {
			return true
		}
	}
	for _, prefix := range allowedPrefixes {
		if strings.HasPrefix(relSlash, prefix) {
			return true
		}
	}
	return false
}

type grepMatch struct {
	File    string
	Line    int
	Content string
}

const (
	gitGrepScannerInitBuf = 64 * 1024
	gitGrepScannerMaxBuf  = 4 * 1024 * 1024
)

func runGitGrep(root, pattern string, pathspecs []string) ([]grepMatch, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, nil
	}
	args := []string{"-C", root, "grep", "-n", "-E", "-e", pattern, "--"}
	args = append(args, pathspecs...)
	cmd := execwrap.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		logging.LogSwallowedError(err)
	}
	if len(out) == 0 {
		return nil, nil
	}

	var matches []grepMatch
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, gitGrepScannerInitBuf), gitGrepScannerMaxBuf)
	for scanner.Scan() {
		line := scanner.Text()
		parts := strings.SplitN(line, ":", 3)
		if len(parts) >= 3 {
			lNum, parseErr := strconv.Atoi(parts[1])
			if parseErr != nil {
				logging.LogSwallowedError(parseErr)
			}
			matches = append(matches, grepMatch{
				File:    parts[0],
				Line:    lNum,
				Content: strings.TrimSpace(parts[2]),
			})
		}
	}
	return matches, nil
}
