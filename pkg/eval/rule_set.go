package eval

import (
	"errors"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// RuleNoRawOSCalls is the bare fast_path rule enforcing POL-CODE-006 on Go targets.
const RuleNoRawOSCalls = "no_raw_os_calls"

var (
	// ErrEmptyRuleSet reports a template that declares neither fast_path rules nor rubric_items,
	// which would otherwise score every target 5.0 without checking anything.
	ErrEmptyRuleSet = errors.New("eval template declares no rules")
	// ErrUnknownFastPathRule reports a fast_path rule name the engine does not implement.
	ErrUnknownFastPathRule = errors.New("unknown fast_path rule")
	// ErrInvalidFastPathRule reports a blank fast_path entry or a known rule with a missing or malformed argument.
	ErrInvalidFastPathRule = errors.New("invalid fast_path rule")
)

// SupportedFastPathRules lists the fast_path rule forms the engine implements.
func SupportedFastPathRules() []string {
	return []string{
		RuleNoRawOSCalls,
		CheckTypeTextPresent + ":<pattern>",
		CheckTypeTextAbsent + ":<pattern>",
		CheckTypeLineLimit + ":<positive int>",
		CheckTypeWordLimit + ":<positive int>",
		CheckTypeNewFileMatching + ":<glob>",
		CheckTypeFileUnchanged + ":<path>[:<sha256>]",
	}
}

// ValidateRuleSet rejects unknown, blank, or malformed fast_path rules and templates with no rules at all.
func ValidateRuleSet(tmpl *EvalTemplate) error {
	if tmpl == nil {
		return errfmt.Errorf("eval template cannot be nil")
	}
	for i, raw := range tmpl.FastPath.Rules {
		if err := validateFastPathRule(raw); err != nil {
			return errfmt.Errorf("fast_path.rules[%d]: %w", i, err)
		}
	}
	return requireRuleSet(tmpl)
}

func requireRuleSet(tmpl *EvalTemplate) error {
	if len(tmpl.RubricItems) > 0 {
		return nil
	}
	for _, raw := range tmpl.FastPath.Rules {
		if strings.TrimSpace(raw) != "" {
			return nil
		}
	}
	return errfmt.Errorf("%w: template %s must declare at least one fast_path rule or rubric item (supported fast_path rules: %s)",
		ErrEmptyRuleSet, tmpl.TemplateID, strings.Join(SupportedFastPathRules(), ", "))
}

func validateFastPathRule(raw string) error {
	rule := strings.TrimSpace(raw)
	if rule == "" {
		return errfmt.Errorf("%w: entry is blank", ErrInvalidFastPathRule)
	}
	if rule == RuleNoRawOSCalls {
		return nil
	}
	parts := strings.SplitN(rule, ":", 2)
	name := strings.TrimSpace(parts[0])
	arg := ""
	if len(parts) == 2 {
		arg = strings.TrimSpace(parts[1])
	}
	switch name {
	case CheckTypeTextPresent, CheckTypeTextAbsent, CheckTypeNewFileMatching:
		if arg == "" {
			return errfmt.Errorf("%w %q: %s requires a non-empty argument", ErrInvalidFastPathRule, rule, name)
		}
	case CheckTypeFileUnchanged:
		if target := strings.SplitN(arg, ":", 2)[0]; strings.TrimSpace(target) == "" {
			return errfmt.Errorf("%w %q: %s requires a target path", ErrInvalidFastPathRule, rule, name)
		}
	case CheckTypeLineLimit, CheckTypeWordLimit:
		if n, err := strconv.Atoi(arg); err != nil || n <= 0 {
			return errfmt.Errorf("%w %q: %s requires a positive integer", ErrInvalidFastPathRule, rule, name)
		}
	default:
		return errfmt.Errorf("%w %q (supported: %s)", ErrUnknownFastPathRule, rule, strings.Join(SupportedFastPathRules(), ", "))
	}
	return nil
}
