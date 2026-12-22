// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	flagProjectRoot   = "--project-root"
	flagProjectRootEq = "--project-root="
	flagRoot          = "--root"
	flagRootEq        = "--root="
	binSubdirName     = "bin"
)

// CleanProjectRootForMatch normalizes a project root path for exact identity comparisons.
func CleanProjectRootForMatch(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned != string(filepath.Separator) {
		cleaned = strings.TrimRight(cleaned, string(filepath.Separator))
	}
	return cleaned
}

// TokenizeCommandLine splits a command line string into tokens, respecting single and double quotes.
func TokenizeCommandLine(cmdLine string) []string {
	scan := &strutil.CommandLineScanner{}

	for i := 0; i < len(cmdLine); i++ {
		c := cmdLine[i]
		switch {
		case c == '\'' && !scan.InDoubleQuote:
			scan.InSingleQuote = !scan.InSingleQuote
			scan.InToken = true
		case c == '"' && !scan.InSingleQuote:
			scan.InDoubleQuote = !scan.InDoubleQuote
			scan.InToken = true
		case (c == ' ' || c == '\t' || c == '\n' || c == '\r') && !scan.InSingleQuote && !scan.InDoubleQuote:
			if scan.InToken {
				scan.Tokens = append(scan.Tokens, scan.Current.String())
				scan.Current.Reset()
				scan.InToken = false
			}
		default:
			scan.Current.WriteByte(c)
			scan.InToken = true
		}
	}
	if scan.InToken {
		scan.Tokens = append(scan.Tokens, scan.Current.String())
	}
	return scan.Tokens
}

// extractExplicitProjectRoot parses explicit project root identity from command line tokens
// (--project-root <path>, --project-root=<path>, --root <path>, --root=<path>, or
// <ENV_PROJECT_ROOT>=<path>). Explicit CLI flags take precedence over environment prefixes.
func extractExplicitProjectRoot(tokens []string) (string, bool) {
	envPrefix := zqkenv.ProjectRoot().Name() + "="
	var envVal string

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if strings.HasPrefix(tok, flagProjectRootEq) {
			if val := strings.TrimPrefix(tok, flagProjectRootEq); val != "" {
				return CleanProjectRootForMatch(val), true
			}
		}
		if tok == flagProjectRoot && i+1 < len(tokens) {
			if val := tokens[i+1]; val != "" {
				return CleanProjectRootForMatch(val), true
			}
		}
		if strings.HasPrefix(tok, flagRootEq) {
			if val := strings.TrimPrefix(tok, flagRootEq); val != "" {
				return CleanProjectRootForMatch(val), true
			}
		}
		if tok == flagRoot && i+1 < len(tokens) {
			if val := tokens[i+1]; val != "" {
				return CleanProjectRootForMatch(val), true
			}
		}
		if envVal == "" && strings.HasPrefix(tok, envPrefix) {
			if val := strings.TrimPrefix(tok, envPrefix); val != "" {
				envVal = val
			}
		}
	}
	if envVal != "" {
		return CleanProjectRootForMatch(envVal), true
	}
	return "", false
}

// CmdLineBelongsToProjectRoot reports whether cmdLine is a process containing requiredSubcmd
// (when non-empty) strictly scoped to projectRoot. It uses exact token/path matching — never
// substring matching — so sibling prefixes (/x/proj vs /x/proj-2) and ancestor roots
// ($HOME vs $HOME/proj) never collide.
func CmdLineBelongsToProjectRoot(cmdLine, requiredSubcmd, projectRoot string) bool {
	normRoot := CleanProjectRootForMatch(projectRoot)
	if normRoot == "" {
		return false
	}
	if requiredSubcmd != "" && !strings.Contains(cmdLine, requiredSubcmd) {
		return false
	}
	tokens := TokenizeCommandLine(cmdLine)
	if len(tokens) == 0 {
		return false
	}

	// Explicit project root flag or env var is authoritative.
	if explicitRoot, ok := extractExplicitProjectRoot(tokens); ok {
		return explicitRoot == normRoot
	}

	// Fallback: match exact binary location <root>/bin/<exe> (skipping leading KEY=VAL env prefixes).
	expectedBinDir := filepath.Join(normRoot, binSubdirName)
	for _, tok := range tokens {
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, string(filepath.Separator)) {
			continue
		}
		cleanExe := filepath.Clean(tok)
		return filepath.Dir(cleanExe) == expectedBinDir
	}
	return false
}
