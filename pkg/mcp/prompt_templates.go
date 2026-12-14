package mcp

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// PromptIDBootTPMOrchestrator is the canonical CAS prompt_template ID for TPM boot orchestration.
	PromptIDBootTPMOrchestrator = "PROMPT-BOOT-TPM-ORCHESTRATOR"
	// PromptIDFanoutSubagentWorker is the canonical CAS prompt_template ID for isolated subagent workers.
	PromptIDFanoutSubagentWorker = "PROMPT-FANOUT-SUBAGENT-WORKER"

	defaultPromptTemplatesDirName = "default_prompt_templates"
	defaultPromptScriptsDirName   = "scripts"
	promptStatusArchived          = "archived"
	promptStatusDeprecated        = "deprecated"
	promptStatusRetired           = "retired"
)

var canonicalBootPromptSeedFiles = []struct {
	id       string
	filename string
}{
	{id: PromptIDBootTPMOrchestrator, filename: "prompt_boot_tpm_orchestrator.yaml"},
	{id: PromptIDFanoutSubagentWorker, filename: "prompt_fanout_subagent_worker.yaml"},
}

type casPromptTemplate struct {
	ID          string `yaml:"id"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	Status      string `yaml:"status"`
	PromptBody  string `yaml:"prompt_body"`
}

// listCASPromptTemplates discovers active CAS prompt_template objects and canonical boot/fan-out
// seed templates so MCP clients (Antigravity, Cursor, Claude Code) can invoke them in one click.
func (s *Server) listCASPromptTemplates(ctx context.Context) []Prompt {
	byID := make(map[string]casPromptTemplate)

	// 1. Load canonical boot/fan-out seed files from project root (fallback when CAS is unseeded).
	for _, tmpl := range s.loadCanonicalSeedPromptTemplates() {
		byID[tmpl.ID] = tmpl
	}

	// 2. Overlay active prompt_template objects from CAS storage (CAS always takes precedence).
	for _, tmpl := range s.loadStoredPromptTemplates(ctx) {
		byID[tmpl.ID] = tmpl
	}

	if len(byID) == 0 {
		return nil
	}

	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	prompts := make([]Prompt, 0, len(ids))
	for _, id := range ids {
		tmpl := byID[id]
		desc := strings.TrimSpace(tmpl.Title)
		if desc == emptyValue {
			desc = strings.TrimSpace(tmpl.Description)
		}
		if desc == emptyValue {
			desc = id
		}
		prompts = append(prompts, Prompt{
			Name:        id,
			Description: desc,
		})
	}
	return prompts
}

// resolveCASPromptTemplate resolves a prompt_template body by ID from CAS storage first,
// then falls back to canonical boot/fan-out seed templates under scripts/default_prompt_templates.
func (s *Server) resolveCASPromptTemplate(ctx context.Context, name string) (string, bool) {
	targetID := strings.TrimSpace(name)
	if targetID == emptyValue {
		return emptyValue, false
	}

	for _, tmpl := range s.loadStoredPromptTemplates(ctx) {
		if tmpl.ID == targetID {
			return tmpl.PromptBody, true
		}
	}

	for _, tmpl := range s.loadCanonicalSeedPromptTemplates() {
		if tmpl.ID == targetID {
			return tmpl.PromptBody, true
		}
	}

	return emptyValue, false
}

func (s *Server) loadStoredPromptTemplates(ctx context.Context) []casPromptTemplate {
	if s.storageProvider == nil {
		return nil
	}
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}

	secCtx := s.getPromptSecurityContext()
	filter := map[string]any{
		objects.FieldKeyKind: objects.KindPromptTemplate,
	}
	resultAny, err := s.storageProvider.List(ctx, secCtx, pkgctx.NewStorageContext(), filter)
	if err != nil {
		return nil
	}

	adapter := AdaptStorageResult(resultAny)
	if adapter == nil || len(adapter.Objects) == 0 {
		return nil
	}

	out := make([]casPromptTemplate, 0, len(adapter.Objects))
	for _, obj := range adapter.Objects {
		id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
		body := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyPromptBody))
		status := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
		if id == emptyValue || body == emptyValue || isInactivePromptStatus(status) {
			continue
		}
		out = append(out, casPromptTemplate{
			ID:          id,
			Title:       strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle)),
			Description: strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDescription)),
			Status:      status,
			PromptBody:  body,
		})
	}
	return out
}

func (s *Server) loadCanonicalSeedPromptTemplates() []casPromptTemplate {
	projectRoot := strings.TrimSpace(s.GetProjectRoot())
	if projectRoot == emptyValue {
		return nil
	}

	seedDir := filepath.Join(projectRoot, defaultPromptScriptsDirName, defaultPromptTemplatesDirName)
	out := make([]casPromptTemplate, 0, len(canonicalBootPromptSeedFiles))
	for _, seed := range canonicalBootPromptSeedFiles {
		seedPath := filepath.Join(seedDir, seed.filename)
		data, err := fileutil.ReadFile(seedPath)
		if err != nil {
			continue
		}
		var tmpl casPromptTemplate
		if err := yaml.Unmarshal(data, &tmpl); err != nil {
			continue
		}
		tmpl.ID = strings.TrimSpace(tmpl.ID)
		tmpl.PromptBody = strings.TrimSpace(tmpl.PromptBody)
		tmpl.Status = strings.ToLower(strings.TrimSpace(tmpl.Status))
		if tmpl.ID == emptyValue {
			tmpl.ID = seed.id
		}
		if tmpl.PromptBody == emptyValue || isInactivePromptStatus(tmpl.Status) {
			continue
		}
		out = append(out, tmpl)
	}
	return out
}

func (s *Server) getPromptSecurityContext() *pkgctx.SecurityContext {
	s.secCtxMu.RLock()
	raw := s.secCtx
	s.secCtxMu.RUnlock()

	if secCtx, ok := raw.(*pkgctx.SecurityContext); ok && secCtx != nil {
		return secCtx
	}
	return pkgctx.NewSystemSecurityContext()
}

func isInactivePromptStatus(status string) bool {
	switch status {
	case promptStatusArchived, promptStatusDeprecated, promptStatusRetired:
		return true
	default:
		return false
	}
}

func mergePrompts(base, extra []Prompt) []Prompt {
	merged := make([]Prompt, 0, len(base))
	indexByName := make(map[string]int, len(base))

	for _, p := range base {
		indexByName[p.Name] = len(merged)
		merged = append(merged, p)
	}
	for _, p := range extra {
		if idx, exists := indexByName[p.Name]; exists {
			merged[idx] = p
			continue
		}
		indexByName[p.Name] = len(merged)
		merged = append(merged, p)
	}
	return merged
}

func renderPromptTemplateBody(body string, args map[string]any) string {
	if len(args) == 0 {
		return body
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	rendered := body
	for _, k := range keys {
		val := fmt.Sprint(args[k])
		rendered = strings.ReplaceAll(rendered, "{{."+k+"}}", val)
		rendered = strings.ReplaceAll(rendered, "{{"+k+"}}", val)
	}
	return rendered
}
