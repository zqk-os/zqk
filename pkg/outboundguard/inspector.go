package outboundguard

import (
	"bytes"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Machine-readable reason codes for outbound guard decisions.
const (
	ReasonAllowedLocal       = "allowed_local"
	ReasonAllowedPrivate     = "allowed_private"
	ReasonAllowedClean       = "allowed_clean"
	ReasonDenylistMatch      = "denylist_match"
	ReasonSecretMatch        = "secret_match"
	ReasonDynamicContent     = "dynamic_content_unresolvable"
	ReasonUnreadableFile     = "unreadable_payload_file"
	ReasonBinaryFile         = "unreadable_binary_payload"
	ReasonUnparseableCommand = "unparseable_command"
	ReasonDenylistMissing    = "denylist_missing"
	ReasonDenylistInvalid    = "denylist_invalid"
)

// EvaluationRequest describes a shell command to evaluate against the outbound guard.
type EvaluationRequest struct {
	CommandLine string
	Cwd         string
	ProjectRoot string
	Denylist    *Denylist // optional: if nil, loaded from ProjectRoot
	RecordAudit bool
}

// EvaluationResult captures the guard decision using only safe metadata (never matched values).
type EvaluationResult struct {
	Allowed          bool
	DestinationClass DestinationClass
	CommandWord      string
	Kind             OutboundKind
	PolicyID         string
	MatchedLabels    []string
	ReasonCode       string
}

// EvaluateCommand inspects a shell command line and enforces the project denylist,
// canonical secret patterns, and fail-closed invariants.
func EvaluateCommand(req EvaluationRequest) *EvaluationResult {
	dl, policyID, loadErr := resolveDenylistAndPolicy(req.Denylist, req.ProjectRoot)

	// Classify segments even if denylist failed to load so purely local commands stay unaffected.
	segments := ClassifyCommandLine(req.CommandLine, req.Cwd, req.ProjectRoot, dl)
	if len(segments) == 0 {
		return localAllowedResult("none", policyID)
	}

	if res := firstUnparseableResult(segments, policyID); res != nil {
		recordIfEnabled(req, res)
		return res
	}

	if !hasOutboundSegment(segments) {
		return localAllowedResult(segments[0].CommandWord, policyID)
	}

	// Fail closed for outbound calls when the denylist is missing or invalid.
	if loadErr != nil || dl == nil {
		firstOutbound := firstOutboundSegment(segments)
		res := denylistUnavailableResult(req.ProjectRoot, firstOutbound.CommandWord, firstOutbound.Kind, policyID)
		recordIfEnabled(req, res)
		return res
	}

	res := evaluateOutboundSegments(segments, dl, policyID)
	recordIfEnabled(req, res)
	return res
}

func resolveDenylistAndPolicy(dl *Denylist, projectRoot string) (*Denylist, string, error) {
	var loadErr error
	if dl == nil {
		dl, loadErr = LoadDenylist(projectRoot)
	}
	policyID := DefaultPolicyID
	if dl != nil && dl.PolicyID != "" {
		policyID = dl.PolicyID
	}
	return dl, policyID, loadErr
}

func localAllowedResult(cmdWord, policyID string) *EvaluationResult {
	return &EvaluationResult{
		Allowed:          true,
		DestinationClass: DestLocal,
		CommandWord:      cmdWord,
		Kind:             KindNone,
		PolicyID:         policyID,
		ReasonCode:       ReasonAllowedLocal,
	}
}

func firstUnparseableResult(segments []ClassifiedCommand, policyID string) *EvaluationResult {
	for _, seg := range segments {
		if seg.Unparseable {
			return blockedPublicResult(seg, policyID, seg.ReasonCode, seg.ReasonCode)
		}
	}
	return nil
}

func hasOutboundSegment(segments []ClassifiedCommand) bool {
	for _, seg := range segments {
		if seg.DestinationClass != DestLocal {
			return true
		}
	}
	return false
}

func denylistUnavailableResult(projectRoot, cmdWord string, kind OutboundKind, policyID string) *EvaluationResult {
	reason := ReasonDenylistInvalid
	if !DenylistExists(projectRoot) {
		reason = ReasonDenylistMissing
	}
	return &EvaluationResult{
		Allowed:          false,
		DestinationClass: DestPublic,
		CommandWord:      cmdWord,
		Kind:             kind,
		PolicyID:         policyID,
		MatchedLabels:    []string{reason},
		ReasonCode:       reason,
	}
}

func evaluateOutboundSegments(segments []ClassifiedCommand, dl *Denylist, policyID string) *EvaluationResult {
	var lastOutbound ClassifiedCommand
	for _, seg := range segments {
		if seg.DestinationClass == DestLocal {
			continue
		}
		lastOutbound = seg
		if seg.DestinationClass == DestPrivate {
			continue
		}
		if segRes := inspectPublicSegment(seg, dl, policyID); !segRes.Allowed {
			return segRes
		}
	}

	reason := ReasonAllowedClean
	if lastOutbound.DestinationClass == DestPrivate {
		reason = ReasonAllowedPrivate
	}
	return &EvaluationResult{
		Allowed:          true,
		DestinationClass: lastOutbound.DestinationClass,
		CommandWord:      lastOutbound.CommandWord,
		Kind:             lastOutbound.Kind,
		PolicyID:         policyID,
		ReasonCode:       reason,
	}
}

// EvaluateWebTool evaluates a non-shell web search or web fetch tool call (e.g. WebSearch, WebFetch)
// against `any`-scoped denylist rules and canonical secret patterns.
func EvaluateWebTool(toolName, destination, payload, projectRoot string, dl *Denylist, recordAudit bool) *EvaluationResult {
	dl, policyID, loadErr := resolveDenylistAndPolicy(dl, projectRoot)

	if loadErr != nil || dl == nil {
		res := denylistUnavailableResult(projectRoot, toolName, KindQuery, policyID)
		recordAuditDecision(projectRoot, recordAudit, res)
		return res
	}

	if destination != "" && dl.IsPrivateDestination(destination) {
		res := &EvaluationResult{
			Allowed:          true,
			DestinationClass: DestPrivate,
			CommandWord:      toolName,
			Kind:             KindQuery,
			PolicyID:         policyID,
			ReasonCode:       ReasonAllowedPrivate,
		}
		recordAuditDecision(projectRoot, recordAudit, res)
		return res
	}

	combined := payload
	if destination != "" {
		combined = destination + "\n" + payload
	}
	labels, reasonCode := scanContentForLabels(combined, KindQuery, dl)
	if len(labels) > 0 {
		res := &EvaluationResult{
			Allowed:          false,
			DestinationClass: DestPublic,
			CommandWord:      toolName,
			Kind:             KindQuery,
			PolicyID:         policyID,
			MatchedLabels:    labels,
			ReasonCode:       reasonCode,
		}
		recordAuditDecision(projectRoot, recordAudit, res)
		return res
	}

	res := &EvaluationResult{
		Allowed:          true,
		DestinationClass: DestPublic,
		CommandWord:      toolName,
		Kind:             KindQuery,
		PolicyID:         policyID,
		ReasonCode:       ReasonAllowedClean,
	}
	recordAuditDecision(projectRoot, recordAudit, res)
	return res
}

func firstOutboundSegment(segments []ClassifiedCommand) ClassifiedCommand {
	for _, seg := range segments {
		if seg.DestinationClass != DestLocal {
			return seg
		}
	}
	return segments[0]
}

func blockedPublicResult(seg ClassifiedCommand, policyID, reasonCode string, labels ...string) *EvaluationResult {
	return &EvaluationResult{
		Allowed:          false,
		DestinationClass: DestPublic,
		CommandWord:      seg.CommandWord,
		Kind:             seg.Kind,
		PolicyID:         policyID,
		MatchedLabels:    labels,
		ReasonCode:       reasonCode,
	}
}

func hasDynamicExpansion(seg ClassifiedCommand) bool {
	for _, tok := range seg.Tokens {
		if tok.hasDynamicExpansion {
			return true
		}
	}
	for _, hd := range seg.Heredocs {
		if !hd.quoted && containsUnescapedShellExpansion(hd.body) {
			return true
		}
	}
	for _, hs := range seg.Herestrings {
		if hs.hasDynamicExpansion {
			return true
		}
	}
	return false
}

func appendSegmentInlineContent(seg ClassifiedCommand, contentBuf *strings.Builder) {
	for _, a := range seg.Args {
		contentBuf.WriteString(a)
		contentBuf.WriteByte('\n')
	}
	if seg.Destination != "" {
		contentBuf.WriteString(seg.Destination)
		contentBuf.WriteByte('\n')
	}
	for _, hd := range seg.Heredocs {
		contentBuf.WriteString(hd.body)
		contentBuf.WriteByte('\n')
	}
	for _, hs := range seg.Herestrings {
		contentBuf.WriteString(hs.value)
		contentBuf.WriteByte('\n')
	}
}

func appendPayloadFiles(seg ClassifiedCommand, fileRefs []string, policyID string, contentBuf *strings.Builder) *EvaluationResult {
	for _, ref := range fileRefs {
		fullPath := ref
		if !filepath.IsAbs(fullPath) && seg.EffectiveWorkingDir != "" {
			fullPath = filepath.Join(seg.EffectiveWorkingDir, fullPath)
		}
		data, err := fileutil.ReadFile(fullPath)
		if err != nil {
			return blockedPublicResult(seg, policyID, ReasonUnreadableFile, ReasonUnreadableFile)
		}
		if isLikelyBinary(data) {
			return blockedPublicResult(seg, policyID, ReasonBinaryFile, ReasonBinaryFile)
		}
		contentBuf.Write(data)
		contentBuf.WriteByte('\n')
	}
	return nil
}

func inspectPublicSegment(seg ClassifiedCommand, dl *Denylist, policyID string) *EvaluationResult {
	// 1. Fail closed if any token, unquoted heredoc, or herestring contains dynamic expansion.
	if hasDynamicExpansion(seg) {
		return blockedPublicResult(seg, policyID, ReasonDynamicContent, ReasonDynamicContent)
	}

	// 2. Collect payload sources: inline args, resolved destination, heredocs, herestrings, and body files.
	var contentBuf strings.Builder
	appendSegmentInlineContent(seg, &contentBuf)

	fileRefs, readsStdin := extractPayloadFileRefs(seg.CommandWord, seg.Args)

	// Fail closed if the outbound command reads stdin from a pipe (not a statically known heredoc/herestring).
	if readsStdin && seg.HasPipedStdin && len(seg.Heredocs) == 0 && len(seg.Herestrings) == 0 {
		return blockedPublicResult(seg, policyID, ReasonDynamicContent, ReasonDynamicContent)
	}

	// 3. Read and validate all referenced payload/body files (fail closed on missing/unreadable/binary).
	if blocked := appendPayloadFiles(seg, fileRefs, policyID, &contentBuf); blocked != nil {
		return blocked
	}

	// 4. Scan aggregated payload against denylist rules (scoped by Kind) and canonical secret patterns.
	labels, reasonCode := scanContentForLabels(contentBuf.String(), seg.Kind, dl)
	if len(labels) > 0 {
		return blockedPublicResult(seg, policyID, reasonCode, labels...)
	}

	return &EvaluationResult{
		Allowed:          true,
		DestinationClass: DestPublic,
		CommandWord:      seg.CommandWord,
		Kind:             seg.Kind,
		PolicyID:         policyID,
		ReasonCode:       ReasonAllowedClean,
	}
}

// scanContentForLabels checks content against project denylist rules and canonical secretpatterns.Definitions.
// Returns deduplicated labels only — never matched secret or proprietary values.
func scanContentForLabels(content string, kind OutboundKind, dl *Denylist) ([]string, string) {
	seen := make(map[string]struct{})
	var labels []string
	hasDenylist := false
	hasSecret := false

	if dl != nil {
		for _, lbl := range dl.MatchLabels(content, kind) {
			if _, ok := seen[lbl]; !ok {
				seen[lbl] = struct{}{}
				labels = append(labels, lbl)
				hasDenylist = true
			}
		}
	}

	for _, def := range secretpatterns.Definitions {
		if def.Regex == nil {
			continue
		}
		if def.Regex.MatchString(content) {
			lbl := "secret:" + def.ID
			if _, ok := seen[lbl]; !ok {
				seen[lbl] = struct{}{}
				labels = append(labels, lbl)
				hasSecret = true
			}
		}
	}

	if hasDenylist {
		return labels, ReasonDenylistMatch
	}
	if hasSecret {
		return labels, ReasonSecretMatch
	}
	return nil, ReasonAllowedClean
}

// extractPayloadFileRefs locates file paths referenced by outbound upload/body flags and reports whether stdin ("-") is read.
func extractPayloadFileRefs(cmdWord string, args []string) (files []string, readsStdin bool) {
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		if ref == "-" {
			readsStdin = true
			return
		}
		files = append(files, ref)
	}

	switch cmdWord {
	case "gh", "glab":
		extractForgePayloadFileRefs(args, addRef)
	case "curl":
		extractCurlPayloadFileRefs(args, addRef)
	case "wget":
		extractWgetPayloadFileRefs(args, addRef)
	}

	return files, readsStdin
}

func extractForgePayloadFileRefs(args []string, addRef func(string)) {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--body-file" || a == "--notes-file" || a == "--input":
			if i+1 < len(args) {
				addRef(args[i+1])
				i++
			}
		case strings.HasPrefix(a, "--body-file="):
			addRef(strings.TrimPrefix(a, "--body-file="))
		case strings.HasPrefix(a, "--notes-file="):
			addRef(strings.TrimPrefix(a, "--notes-file="))
		case strings.HasPrefix(a, "--input="):
			addRef(strings.TrimPrefix(a, "--input="))
		case a == "-F":
			if i+1 < len(args) {
				addForgeFieldRef(args[i+1], addRef)
				i++
			}
		case strings.HasPrefix(a, "-F") && len(a) > 2 && !strings.HasPrefix(a, "--"):
			addForgeFieldRef(a[2:], addRef)
		}
	}
}

func addForgeFieldRef(val string, addRef func(string)) {
	// `gh api -F key=@file` vs `gh issue create -F body.md`
	if eq := strings.IndexByte(val, '='); eq >= 0 {
		rhs := val[eq+1:]
		if strings.HasPrefix(rhs, "@") {
			addRef(rhs[1:])
		}
		return
	}
	addRef(val)
}

func extractCurlPayloadFileRefs(args []string, addRef func(string)) {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-d" || a == "--data" || a == "--data-binary" || a == "--data-urlencode" || a == "--data-ascii" || a == "--json":
			if i+1 < len(args) {
				val := args[i+1]
				i++
				if strings.HasPrefix(val, "@") {
					addRef(val[1:])
				}
			}
		case strings.HasPrefix(a, "-d@"):
			addRef(strings.TrimPrefix(a, "-d@"))
		case strings.HasPrefix(a, "--data=@"):
			addRef(strings.TrimPrefix(a, "--data=@"))
		case strings.HasPrefix(a, "--data-binary=@"):
			addRef(strings.TrimPrefix(a, "--data-binary=@"))
		case strings.HasPrefix(a, "--data-urlencode=@"):
			addRef(strings.TrimPrefix(a, "--data-urlencode=@"))
		case strings.HasPrefix(a, "--data-ascii=@"):
			addRef(strings.TrimPrefix(a, "--data-ascii=@"))
		case strings.HasPrefix(a, "--json=@"):
			addRef(strings.TrimPrefix(a, "--json=@"))
		case a == "-T" || a == "--upload-file":
			if i+1 < len(args) {
				addRef(args[i+1])
				i++
			}
		case strings.HasPrefix(a, "--upload-file="):
			addRef(strings.TrimPrefix(a, "--upload-file="))
		case a == "-F" || a == "--form":
			if i+1 < len(args) {
				extractCurlFormFileRef(args[i+1], addRef)
				i++
			}
		case strings.HasPrefix(a, "--form="):
			extractCurlFormFileRef(strings.TrimPrefix(a, "--form="), addRef)
		}
	}
}

func extractWgetPayloadFileRefs(args []string, addRef func(string)) {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--post-file" || a == "--body-file":
			if i+1 < len(args) {
				addRef(args[i+1])
				i++
			}
		case strings.HasPrefix(a, "--post-file="):
			addRef(strings.TrimPrefix(a, "--post-file="))
		case strings.HasPrefix(a, "--body-file="):
			addRef(strings.TrimPrefix(a, "--body-file="))
		}
	}
}

func extractCurlFormFileRef(val string, addRef func(string)) {
	eq := strings.IndexByte(val, '=')
	if eq < 0 || eq+1 >= len(val) {
		return
	}
	rhs := val[eq+1:]
	// Strip optional ;type=... metadata.
	if semi := strings.IndexByte(rhs, ';'); semi >= 0 {
		rhs = rhs[:semi]
	}
	if strings.HasPrefix(rhs, "@") || strings.HasPrefix(rhs, "<") {
		addRef(rhs[1:])
	}
}

func isLikelyBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(sample)
}

func recordIfEnabled(req EvaluationRequest, res *EvaluationResult) {
	recordAuditDecision(req.ProjectRoot, req.RecordAudit, res)
}

func recordAuditDecision(projectRoot string, enabled bool, res *EvaluationResult) {
	if !enabled || res == nil {
		return
	}
	if err := RecordAudit(projectRoot, auditEntryFromResult(res)); err != nil {
		logging.LogSwallowedError(err)
	}
}

func auditEntryFromResult(res *EvaluationResult) AuditEntry {
	decision := "allow"
	if !res.Allowed {
		decision = "block"
	}
	return AuditEntry{
		Decision:         decision,
		DestinationClass: res.DestinationClass,
		CommandWord:      res.CommandWord,
		Kind:             res.Kind,
		PolicyID:         res.PolicyID,
		MatchedLabels:    res.MatchedLabels,
		ReasonCode:       res.ReasonCode,
	}
}
