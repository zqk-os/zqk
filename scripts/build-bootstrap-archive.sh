#!/usr/bin/env sh
# Builds the bootstrap archive from .zqk/specs, .zqk/cli/specs, and scripts/scheduler_jobs (maintenance templates) for embedding.
# Run via: make bootstrap-archive
# REQ-9009: Build process creates bootstrap archive.
# REQ-9011: Manifest provides traceability for bundled files.
set -e
export LC_ALL=C
REPO_ROOT="${1:-$(git rev-parse --show-toplevel 2>/dev/null || pwd)}"
REPO_ROOT="$(cd "$REPO_ROOT" && pwd)"
if [ -d "${REPO_ROOT}/.zqk/specs" ]; then
	INTERNAL_DIR="${REPO_ROOT}/.zqk/specs"
else
	echo "Error: specs source directory not found (.zqk/specs)" >&2
	exit 1
fi
CLI_SPECS_DIR="${REPO_ROOT}/.zqk/cli/specs"
SCRIPTS_SCHEDULER_JOBS_DIR="${REPO_ROOT}/scripts/scheduler_jobs"
ARCHIVE_DIR="${REPO_ROOT}/pkg/bootstrap/archive"
ARCHIVE="${ARCHIVE_DIR}/bootstrap.tar.gz"
MANIFEST="${ARCHIVE_DIR}/manifest.txt"

mkdir -p "$ARCHIVE_DIR"
ARCHIVE_TMP="$(mktemp "${ARCHIVE_DIR}/.bootstrap.tar.gz.XXXXXX")"
MANIFEST_TMP="$(mktemp "${ARCHIVE_DIR}/.manifest.txt.XXXXXX")"
# Staging: _internal at root, cli_specs under cli_specs/, scripts/scheduler_jobs under scripts/ for extract mapping
STAGING="$(mktemp -d "${TMPDIR:-/tmp}/zqk-bootstrap-staging.XXXXXX")"
trap 'rm -rf "$STAGING"; rm -f "$ARCHIVE_TMP" "$MANIFEST_TMP"' EXIT

# macOS: avoid copying AppleDouble sidecars; COPYFILE_DISABLE also suppresses creating new ones during cp.
export COPYFILE_DISABLE=1

cp -r "$INTERNAL_DIR"/* "$STAGING/" 2>/dev/null || true
if [ -d "$CLI_SPECS_DIR" ]; then
	mkdir -p "$STAGING/cli_specs"
	cp -r "$CLI_SPECS_DIR"/* "$STAGING/cli_specs/" 2>/dev/null || true
fi
# Pack lifecycles and specs (work, org, agent, qa, decision, etc.)
if [ -d "${REPO_ROOT}/packs" ]; then
	for pack_dir in "${REPO_ROOT}/packs"/*; do
		if [ -d "$pack_dir" ]; then
			pack_name="$(basename "$pack_dir")"
			if [ -d "${pack_dir}/lifecycles" ]; then
				mkdir -p "$STAGING/lifecycles/${pack_name}"
				cp "${pack_dir}/lifecycles"/*.yaml "$STAGING/lifecycles/${pack_name}/" 2>/dev/null || true
				cp "${pack_dir}/lifecycles"/*.yaml "$STAGING/lifecycles/" 2>/dev/null || true
			fi
			if [ -d "${pack_dir}/specs" ]; then
				mkdir -p "$STAGING/objects/${pack_name}"
				cp "${pack_dir}/specs"/*.yaml "$STAGING/objects/${pack_name}/" 2>/dev/null || true
				cp "${pack_dir}/specs"/*.yaml "$STAGING/objects/" 2>/dev/null || true
			fi
		fi
	done
fi

# Maintenance job templates so init --with-maintenance-jobs works in greenfield (no repo scripts to copy from)
if [ -d "$SCRIPTS_SCHEDULER_JOBS_DIR" ]; then
	mkdir -p "$STAGING/scripts/scheduler_jobs"
	cp -r "$SCRIPTS_SCHEDULER_JOBS_DIR"/*.yaml "$STAGING/scripts/scheduler_jobs/" 2>/dev/null || true
	# Exclude project-specific jobs from embedded binary bootstrap archive (ships with core repo, not binary)
	rm -f "$STAGING/scripts/scheduler_jobs/pre_commit_lint.yaml"
fi
# Default policy pack templates (seeded by system init)
DEFAULT_POLICIES_DIR="${REPO_ROOT}/scripts/default_policies"
if [ -d "$DEFAULT_POLICIES_DIR" ]; then
	mkdir -p "$STAGING/scripts/default_policies"
	cp -r "$DEFAULT_POLICIES_DIR"/* "$STAGING/scripts/default_policies/" 2>/dev/null || true
fi
# Community default personas + agent_skills + prompt_templates (seeded by system init)
for pack in default_personas default_agent_skills default_prompt_templates; do
	SRC="${REPO_ROOT}/scripts/${pack}"
	if [ -d "$SRC" ]; then
		mkdir -p "$STAGING/scripts/${pack}"
		cp -r "$SRC"/* "$STAGING/scripts/${pack}/" 2>/dev/null || true
	fi
done
# Cleanup config: extract to .zqk/cleanup/config.yaml so SCH-cleanup job has single-track input after init
if [ -f "${INTERNAL_DIR}/configs/cleanup_config.yaml" ]; then
	mkdir -p "$STAGING/cleanup_config"
	cp "${INTERNAL_DIR}/configs/cleanup_config.yaml" "$STAGING/cleanup_config/config.yaml"
fi
# Onboarding roadmap templates (priority plan, workstream, requirements, criteria, test cases, backlog items, zql seed)
ONBOARDING_DIR="${REPO_ROOT}/scripts/onboarding_roadmap"
if [ -d "$ONBOARDING_DIR" ]; then
	mkdir -p "$STAGING/scripts/onboarding_roadmap"
	cp "$ONBOARDING_DIR"/*.yaml "$ONBOARDING_DIR"/*.zql "$ONBOARDING_DIR"/*.md "$STAGING/scripts/onboarding_roadmap/" 2>/dev/null || true
fi

# Drop any AppleDouble sidecars that were already in the source tree (COPYFILE_DISABLE does not remove existing ._ files).
find "$STAGING" -name '._*' -delete 2>/dev/null || true

# Open-core / community hygiene: never embed Studio live process instances.
# Specs/lifecycles/configs stay; instance-shaped trees and demo BLI YAML go.
rm -rf \
	"$STAGING/backlog_item" \
	"$STAGING/backlog" \
	"$STAGING/accounts" \
	"$STAGING/convergence_sessions" \
	"$STAGING/organizations" \
	"$STAGING/keystore" \
	"$STAGING/mcp_sessions" \
	"$STAGING/scheduler_jobs" \
	"$STAGING/audit" \
	"$STAGING/change_journal" \
	"$STAGING/metrics" \
	2>/dev/null || true
find "$STAGING" \( \
	-name 'BLI-*.yaml' -o \
	-name 'CVS-*.yaml' -o \
	-name 'ORG-*.yaml' -o \
	-name 'ACC-*.yaml' \
	\) -type f -delete 2>/dev/null || true

# Seed impermeability scrub (community archive): drop CAP/MMORCH/orchestrate/TPM
# operator ontology and ghost/admin-only CLI specs before embed.
# Fragments align with pkg/bootstrap/community_denylist.go.
SEED_DENY_FRAGMENTS='
print_cursor_paste_applescript
print_ide_paste_applescript
paste_applescript
record_cvs_orchestrate_run
paste_cursor
zqk_cursor
cap_night_duty
cap_background
mmorch
orchestrate_command
orchestrate_batch
tpm_orchestration
/agent/orchestrate
cli_specs/healthchk
cli_specs/utility
cli_specs/system/validate/
cli_specs/mcp/svc/
cli_specs/daemon/service_cleanup_legacy
cli_specs/daemon/service_install
cli_specs/daemon/service_status
cli_specs/daemon/service_uninstall
cli_specs/graph/join_command
cli_specs/new/object_spec_kind
cli_specs/new/root_command
cli_specs/root/version_command
cli_specs/vendor/cursor/cursor_command
cli_specs/vendor/vendor_command
'
for frag in $SEED_DENY_FRAGMENTS; do
	find "$STAGING" -type f -ipath "*${frag}*" -print -delete 2>/dev/null || true
done
# Remove directories emptied by denylist scrubbing (e.g. cli_specs/healthchk, cli_specs/system/validate).
find "$STAGING" -depth -type d -empty -delete 2>/dev/null || true

# A commit-derived default makes committing the archive invalidate it immediately
# when HEAD advances. Release builders may override this standard fixed epoch.
SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-946684800}"
case "$SOURCE_DATE_EPOCH" in
	''|*[!0-9]*)
		echo "Error: SOURCE_DATE_EPOCH must be a non-negative integer (got '$SOURCE_DATE_EPOCH')" >&2
		exit 1
		;;
esac
TOUCH_TS="$(date -u -r "$SOURCE_DATE_EPOCH" '+%Y%m%d%H%M.%S' 2>/dev/null || date -u -d "@$SOURCE_DATE_EPOCH" '+%Y%m%d%H%M.%S' 2>/dev/null || date -u '+%Y%m%d%H%M.%S')"
find "$STAGING" -exec touch -h -t "$TOUCH_TS" {} + 2>/dev/null || true

unset GZIP 2>/dev/null || true
# Strip macOS BSD tar extended attributes (e.g. LIBARCHIVE.xattr.com.apple.provenance)
# so Linux GNU tar does not emit unknown-header warnings when extracting the archive.
TAR_EXTRA_FLAGS=""
if (cd "$STAGING" && tar --no-xattrs --no-mac-metadata -cf /dev/null . >/dev/null 2>&1); then
	TAR_EXTRA_FLAGS="--no-xattrs --no-mac-metadata"
fi
# shellcheck disable=SC2086
(cd "$STAGING" && find . | sort | tar $TAR_EXTRA_FLAGS --no-recursion -cf - -T - | gzip -n > "$ARCHIVE_TMP")
# Traceability: list all paths in the archive (REQ-9011)
tar tzf "$ARCHIVE_TMP" | sort > "$MANIFEST_TMP"
chmod 0644 "$ARCHIVE_TMP" "$MANIFEST_TMP"
mv "$ARCHIVE_TMP" "$ARCHIVE"
mv "$MANIFEST_TMP" "$MANIFEST"
ENTRY_COUNT="$(wc -l < "$MANIFEST" | tr -d ' ')"
echo "Created $ARCHIVE (${ENTRY_COUNT} entries) and $MANIFEST"

# Fail-closed: refuse to leave a denylist-contaminated community seed on disk.
if [ -x "${REPO_ROOT}/scripts/open-core/check-bootstrap-seed-impermeability.sh" ]; then
	sh "${REPO_ROOT}/scripts/open-core/check-bootstrap-seed-impermeability.sh" "$REPO_ROOT"
elif [ -f "${REPO_ROOT}/scripts/open-core/check-bootstrap-seed-impermeability.sh" ]; then
	sh "${REPO_ROOT}/scripts/open-core/check-bootstrap-seed-impermeability.sh" "$REPO_ROOT"
fi

