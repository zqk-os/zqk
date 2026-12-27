package specorigination

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/validation"
)

// idPrefixPattern matches registered ID prefixes such as BLI- or POL-CODE-.
var idPrefixPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]*(-[A-Z0-9]+)*-$`)

// preflightRegistration refuses a non-dry-run origination before any config, index, or
// trigger write: the authored spec must validate (unless validation is explicitly soft) and
// the kind must resolve to well-formed ID prefixes that no other kind owns.
func preflightRegistration(ctx context.Context, s *State) error {
	if s.Opts.DryRun {
		return nil
	}
	if s.Spec == nil {
		return errfmt.Errorf("SPEC_ORIGIN_COMMIT: spec is nil")
	}
	kind := s.Opts.Ontology
	if !s.Opts.SkipFinalizeValidation {
		loader := s.Loader
		if loader == nil {
			loader = objects.NewSpecLoader(s.Opts.ProjectRoot)
		}
		if errs := objects.ValidateLoadedSpec(ctx, loader, authoredFieldValidationSpec(s.Spec), nil); len(errs) > 0 {
			return refuseRegistration(kind, errfmt.Errorf("spec validation failed (%d): %s", len(errs), formatSpecValidationErrors(errs)))
		}
	}
	if err := checkRegistrationIDPrefixes(s.Opts.ProjectRoot, kind, s.Spec.IDPrefixes); err != nil {
		return refuseRegistration(kind, err)
	}
	return nil
}

func refuseRegistration(kind string, cause error) error {
	return errfmt.Errorf("refusing to register %s: %w; nothing was registered (fix %s and re-run)",
		kind, cause, filepath.Join(paths.ProcessInternalObjectSpecsDir, kind+".yaml"))
}

// checkRegistrationIDPrefixes resolves the prefixes objects of kind will be minted with
// (declared in the spec, else the explicit or inferred id_prefixes_config entry) and fails
// when none resolve, one is malformed, or one is already registered to another kind.
func checkRegistrationIDPrefixes(projectRoot, kind string, declared []string) error {
	cfgPath := filepath.Join(projectRoot, paths.ProcessInternalConfigsDir, paths.IdPrefixesConfigFile)
	cfg, err := validation.LoadIDPrefixesConfig(cfgPath)
	if err != nil {
		return errfmt.Errorf("fail-closed: load id_prefixes: %w", err)
	}
	prefixes := declared
	if len(prefixes) == 0 {
		prefixes = cfg.GetPrefixesForKind(kind)
	}
	if len(prefixes) == 0 {
		return errfmt.Errorf("kind %s has no ID prefix; declare id_prefixes in the spec (for example id_prefixes: [%q]) so objects of this kind can be created",
			kind, objects.SuggestKindIDPrefix(kind))
	}
	for _, prefix := range prefixes {
		if !idPrefixPattern.MatchString(prefix) {
			return errfmt.Errorf("invalid id prefix %q: must match %s (for example %q)", prefix, idPrefixPattern.String(), objects.SuggestKindIDPrefix(kind))
		}
		if owner := otherIDPrefixOwner(cfg.KindToPrefixes, kind, prefix); owner != "" {
			return errfmt.Errorf("id prefix %q is already registered to kind %q; choose a different id_prefixes value", prefix, owner)
		}
	}
	return nil
}

// otherIDPrefixOwner returns the first kind (sorted) other than kind that lists prefix, or "".
func otherIDPrefixOwner(kindToPrefixes map[string][]string, kind, prefix string) string {
	kinds := make([]string, 0, len(kindToPrefixes))
	for k := range kindToPrefixes {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		if k != kind && slices.Contains(kindToPrefixes[k], prefix) {
			return k
		}
	}
	return ""
}

// formatSpecValidationErrors renders one entry per distinct field/message pair, listing the
// checklist items behind it (the spec validator reports a missing checklist once per item).
func formatSpecValidationErrors(errs []objects.ValidationError) string {
	var order []string
	missing := map[string][]string{}
	for _, e := range errs {
		msg := e.Message
		if e.Field != "" {
			msg = e.Field + ": " + msg
		}
		if _, seen := missing[msg]; !seen {
			order = append(order, msg)
			missing[msg] = nil
		}
		if e.MissingItem != "" {
			missing[msg] = append(missing[msg], e.MissingItem)
		}
	}
	parts := make([]string, 0, len(order))
	for _, msg := range order {
		if items := missing[msg]; len(items) > 0 {
			msg += " (missing: " + strings.Join(items, ", ") + ")"
		}
		parts = append(parts, msg)
	}
	return strings.Join(parts, "; ")
}
