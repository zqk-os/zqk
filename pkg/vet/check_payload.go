package vet

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CheckPayload verifies required files, forbidden files, sensitive files, and pattern leaks.
func CheckPayload(root string, cfg *GatesConfig) ([]Finding, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	pl := cfg.Payload
	var findings []Finding
	findings = append(findings, checkPayloadArtifacts(root, pl)...)
	findings = append(findings, checkPayloadGoMod(root, pl.RequiredModulePath)...)
	findings = append(findings, checkPayloadSensitiveFiles(root, pl.SensitivePatterns)...)
	findings = append(findings, checkPayloadProhibitedPatterns(root, pl)...)
	return findings, nil
}

func checkPayloadArtifacts(root string, pl PayloadConfig) []Finding {
	var findings []Finding
	for _, req := range pl.RequiredArtifacts {
		fullPath := filepath.Join(root, req)
		if fi, err := fileutil.Stat(fullPath); err != nil || fi.IsDir() {
			findings = append(findings, Finding{
				CheckID:  "payload/required-artifact-missing",
				Suite:    "payload",
				File:     req,
				Message:  "required public artifact missing",
				Severity: SeverityError,
			})
		}
	}
	for _, forb := range pl.ForbiddenArtifacts {
		fullPath := filepath.Join(root, forb)
		if _, err := fileutil.Stat(fullPath); err == nil {
			findings = append(findings, Finding{
				CheckID:  "payload/forbidden-artifact-present",
				Suite:    "payload",
				File:     forb,
				Message:  "forbidden or unconfigured public artifact present",
				Severity: SeverityError,
			})
		}
	}
	return findings
}

func checkPayloadGoMod(root, reqMod string) []Finding {
	if reqMod == "" {
		reqMod = "github.com/zqk-os/zqk"
	}
	goModBytes, err := fileutil.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || goModDeclaresModule(string(goModBytes), reqMod) {
		return nil
	}
	return []Finding{{
		CheckID:  "payload/invalid-module-path",
		Suite:    "payload",
		File:     "go.mod",
		Message:  "go.mod does not declare module " + reqMod,
		Severity: SeverityError,
	}}
}

func checkPayloadSensitiveFiles(root string, configured []string) []Finding {
	sensitivePatterns := configured
	if len(sensitivePatterns) == 0 {
		sensitivePatterns = []string{
			".zqk/process/**", "docs/process/**",
			".zqk/keystore/**", ".zqk/state/**", "config/zqk-local.yaml",
			"*.pem", "*.key", "*.p12", "*.pfx",
		}
	}
	sensitiveFiles, err := checkSensitiveTrackedFiles(root, sensitivePatterns)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	var findings []Finding
	for _, f := range sensitiveFiles {
		findings = append(findings, Finding{
			CheckID:  "payload/sensitive-file-tracked",
			Suite:    "payload",
			File:     f,
			Message:  "sensitive/private runtime material tracked in git repository",
			Severity: SeverityError,
		})
	}
	return findings
}

func checkPayloadProhibitedPatterns(root string, pl PayloadConfig) []Finding {
	globalGrepExempts := pl.GlobalGrepExemptions
	if len(globalGrepExempts) == 0 {
		globalGrepExempts = []string{"pkg/vet/*", "config/gates.yaml"}
	}

	var findings []Finding
	for _, r := range pl.ProhibitedPatterns {
		pathspecs := buildPayloadPathspecs(r, globalGrepExempts)
		matches, err := runGitGrep(root, r.Pattern, pathspecs)
		if err != nil {
			logging.LogSwallowedError(err)
			continue
		}
		for _, m := range matches {
			findings = append(findings, Finding{
				CheckID:  "payload/" + r.ID,
				Suite:    "payload",
				File:     m.File,
				Line:     m.Line,
				Message:  r.Message + " [" + m.Content + "]",
				Severity: SeverityError,
			})
		}
	}
	return findings
}

func buildPayloadPathspecs(r TokenRule, globalExempts []string) []string {
	var pathspecs []string
	for _, sc := range r.Scope {
		if sc == "**" || sc == "*" {
			pathspecs = append(pathspecs, ".")
		} else {
			pathspecs = append(pathspecs, sc)
		}
	}
	if len(pathspecs) == 0 {
		pathspecs = []string{"."}
	}
	for _, ex := range r.Exemptions {
		pathspecs = append(pathspecs, ":!"+ex)
	}
	for _, ex := range globalExempts {
		pathspecs = append(pathspecs, ":!"+ex)
	}
	return pathspecs
}

func goModDeclaresModule(content, reqMod string) bool {
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "//") {
			continue
		}
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "module" {
			mod := strings.Trim(fields[1], `"`)
			return mod == reqMod
		}
	}
	return false
}

func checkSensitiveTrackedFiles(root string, patterns []string) ([]string, error) {
	args := []string{"-C", root, "ls-files", "-z", "--"}
	args = append(args, patterns...)
	cmd := execwrap.Command("git", args...)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		logging.LogSwallowedError(err)
		return nil, nil
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}
