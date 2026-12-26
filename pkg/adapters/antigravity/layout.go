package antigravity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// VendorID is the stable adapter name returned by InboxAdapter.Vendor.
	VendorID = "antigravity"

	// systemGeneratedDir is Antigravity CLI's per-conversation generated-state folder.
	systemGeneratedDir = ".system_generated"
	messagesDir        = "messages"
	undeliveredDir     = "undelivered"
)

// ConversationRootFromTranscript walks ancestors of an Antigravity transcript
// until it finds a ".system_generated" directory, then returns that directory's
// parent (the conversation / brain folder).
func ConversationRootFromTranscript(transcriptPath string) (string, error) {
	p := filepath.Clean(strings.TrimSpace(transcriptPath))
	if p == "" || p == "." {
		return "", fmt.Errorf("antigravity: empty transcript path")
	}
	for {
		dir := filepath.Dir(p)
		if dir == p {
			return "", fmt.Errorf("antigravity: transcript is not under %s: %s", systemGeneratedDir, transcriptPath)
		}
		if filepath.Base(dir) == systemGeneratedDir {
			return filepath.Dir(dir), nil
		}
		p = dir
	}
}

// IsBrainTranscript reports whether path sits under an Antigravity
// ".system_generated" conversation tree.
func IsBrainTranscript(path string) bool {
	_, err := ConversationRootFromTranscript(path)
	return err == nil
}

// ConversationID is the Antigravity conversation folder name (opaque vendor id).
func ConversationID(conversationRoot string) string {
	trimmed := strings.TrimSpace(conversationRoot)
	if trimmed == "" {
		return ""
	}
	base := filepath.Base(trimmed)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

func undeliveredInboxDir(conversationRoot string) string {
	return filepath.Join(conversationRoot, systemGeneratedDir, messagesDir, undeliveredDir)
}

func globBrainTranscripts() []string {
	home, err := fileutil.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	pattern := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "*", systemGeneratedDir, "logs", "transcript.jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return nil
	}
	return matches
}

// ResolveActiveTranscript returns the path to the active Antigravity transcript.
// It checks the AG_TRANSCRIPT_PATH environment variable first, and if unset,
// searches the default Antigravity brain directory for the most recently modified transcript.
func ResolveActiveTranscript() string {
	if p := zqkenv.AGTranscriptPath().Get(); p != "" {
		if _, err := fileutil.Stat(p); err == nil {
			return p
		}
	}

	matches, newestPath, newestTime := initialBrainTranscriptSearch()
	if len(matches) == 0 {
		return ""
	}
	for _, m := range matches {
		info, err := fileutil.Stat(m)
		if err != nil {
			continue
		}
		if newestPath == "" || info.ModTime().After(newestTime) {
			newestPath = m
			newestTime = info.ModTime()
		}
	}
	return newestPath
}

// ResolveActiveTranscriptForProject returns the most recently modified Antigravity
// transcript whose conversation workspace matches projectRoot, or "" if none match (#2715).
// Never falls back to conversations belonging to other projects on the machine.
func ResolveActiveTranscriptForProject(projectRoot string) string {
	canonRoot := canonicalizeWorkspacePath(projectRoot)
	if canonRoot == "" {
		return ""
	}

	if p := zqkenv.AGTranscriptPath().Get(); p != "" {
		if _, err := fileutil.Stat(p); err == nil {
			convRoot, convErr := ConversationRootFromTranscript(p)
			if convErr != nil {
				logging.LogSwallowedError(convErr)
			}
			matched, hasWorkspaceMeta := conversationWorkspaceMatch(convRoot, p, canonRoot)
			if matched || !hasWorkspaceMeta {
				return p
			}
			return ""
		}
	}

	matches, newestPath, newestTime := initialBrainTranscriptSearch()
	if len(matches) == 0 {
		return ""
	}
	for _, m := range matches {
		convRoot, err := ConversationRootFromTranscript(m)
		if err != nil {
			continue
		}
		matched, _ := conversationWorkspaceMatch(convRoot, m, canonRoot)
		if !matched {
			continue
		}
		info, err := fileutil.Stat(m)
		if err != nil {
			continue
		}
		if newestPath == "" || info.ModTime().After(newestTime) {
			newestPath = m
			newestTime = info.ModTime()
		}
	}
	return newestPath
}

func canonicalizeWorkspacePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

var workspacePathJSONKeys = []string{
	"workspace",
	"workspace_path",
	"workspaceRoot",
	"workspace_root",
	"project_root",
	"projectRoot",
	"cwd",
	"repo_root",
	"working_directory",
}

func conversationWorkspaceMatch(convRoot, transcriptPath, canonProjectRoot string) (matched bool, hasWorkspaceMeta bool) {
	if convRoot != "" {
		metaFiles := []string{
			filepath.Join(convRoot, "metadata.json"),
			filepath.Join(convRoot, "conversation.json"),
			filepath.Join(convRoot, "workspace.json"),
			filepath.Join(convRoot, systemGeneratedDir, "metadata.json"),
		}
		for _, mf := range metaFiles {
			raw, err := fileutil.ReadFile(mf)
			if err != nil {
				continue
			}
			var obj map[string]any
			if json.Unmarshal(raw, &obj) != nil || obj == nil {
				continue
			}
			paths := extractWorkspacePathsFromMap(obj)
			if len(paths) > 0 {
				hasWorkspaceMeta = true
				for _, p := range paths {
					if canonicalizeWorkspacePath(p) == canonProjectRoot {
						return true, true
					}
				}
			}
		}
	}

	if transcriptPath != "" {
		f, err := fileutil.Open(transcriptPath)
		if err == nil {
			defer func() {
				if closeErr := f.Close(); closeErr != nil {
					logging.LogSwallowedError(closeErr)
				}
			}()
			scanner := bufio.NewScanner(f)
			const maxHeaderLines = 64
			for lineCount := 0; lineCount < maxHeaderLines && scanner.Scan(); lineCount++ {
				var entry map[string]any
				if json.Unmarshal(scanner.Bytes(), &entry) != nil || entry == nil {
					continue
				}
				paths := extractWorkspacePathsFromMap(entry)
				if len(paths) > 0 {
					hasWorkspaceMeta = true
					for _, p := range paths {
						if canonicalizeWorkspacePath(p) == canonProjectRoot {
							return true, true
						}
					}
				}
			}
		}
	}
	return false, hasWorkspaceMeta
}

func extractWorkspacePathsFromMap(obj map[string]any) []string {
	var out []string
	for _, key := range workspacePathJSONKeys {
		if v := objects.GetString(obj, key); strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	if wsList, ok := obj["workspaces"].([]any); ok {
		for _, item := range wsList {
			switch v := item.(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					out = append(out, v)
				}
			case map[string]any:
				out = append(out, extractWorkspacePathsFromMap(v)...)
			}
		}
	}
	return out
}

func initialBrainTranscriptSearch() (matches []string, newestPath string, newestTime time.Time) {
	return globBrainTranscripts(), "", time.Time{}
}
