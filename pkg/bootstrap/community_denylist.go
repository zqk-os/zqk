package bootstrap

import "strings"

// communityBootstrapDenylist path fragments excluded from community bootstrap extract
// (core-backlog / REQ seed impermeability). Matched case-insensitively against archive
// entry paths. Covers CAP/MMORCH/orchestrate/TPM operator ontology that must not land
// in a stranger init seed.
//
// Keep CI script scripts/open-core/check-bootstrap-seed-impermeability.sh in sync when extending.
var communityBootstrapDenylist = []string{
	"print_cursor_paste_applescript",
	"print_ide_paste_applescript",
	"paste_applescript",
	"record_cvs_orchestrate_run",
	"paste_cursor",
	"zqk_cursor",
	"cap_night_duty",
	"cap_background",
	"mmorch",
	"orchestrate_command",
	"orchestrate_batch",
	"tpm_orchestration",
	"/agent/orchestrate",
	"cli_specs/healthchk",
	"cli_specs/utility",
	"cli_specs/system/validate/",
	"cli_specs/mcp/svc/",
	"cli_specs/daemon/service_cleanup_legacy",
	"cli_specs/daemon/service_install",
	"cli_specs/daemon/service_status",
	"cli_specs/daemon/service_uninstall",
	"cli_specs/graph/join_command",
	"cli_specs/new/object_spec_kind",
	"cli_specs/new/root_command",
	"cli_specs/root/version_command",
	"cli_specs/vendor/cursor/cursor_command",
	"cli_specs/vendor/vendor_command",
}

func shouldExcludeCommunityCommandSpec(archivePath string) bool {
	lower := strings.ToLower(archivePath)
	for _, frag := range communityBootstrapDenylist {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

// CommunityBootstrapDenylist returns a copy of path fragments scrubbed from
// community-edition bootstrap extract (for CI / docs inventory).
func CommunityBootstrapDenylist() []string {
	out := make([]string, len(communityBootstrapDenylist))
	copy(out, communityBootstrapDenylist)
	return out
}
