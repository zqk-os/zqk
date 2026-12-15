#!/usr/bin/env bash
# check-community-ambient-teardown-bounded.sh — temp-epoch ambient must not leak.
#
# Boots an isolated greenfield cell, ensures the ambient daemon is up, then
# tears it down with `ambient stop` and `daemon recycle --stop-only` before
# removing the temp tree. Fail-closes unless:
#   1) unified daemon supervision (`zqk daemon status` / `zqk ambient status`)
#      and legacy `.zqk/state/ambient/daemon.pid` report ambient live before
#      teardown and stopped/cleared after teardown,
#   2) no ambient or overseer process remains bound to the temp WORK path,
#   3) rm -rf of the temp WORK path succeeds (dir gone).
#
# Usage:
#   bash scripts/open-core/check-community-ambient-teardown-bounded.sh [candidate-root] [zqk-bin]
#   ZQK_BIN=/path/to/zqk bash scripts/open-core/check-community-ambient-teardown-bounded.sh [candidate-root]
#
# TRACK: OPEN_CORE_PUBLIC_RELEASE_HYGIENE — stranger ambient teardown residual
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT="${1:-}"
ARG_BIN="${2:-}"
if [ -z "$ROOT" ]; then
	ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
else
	ROOT="$(CDPATH= cd -- "$ROOT" && pwd)"
fi

say() { printf '%s\n' "$*"; }
fail() { say "FAIL: $*" >&2; exit 1; }

bin_supports_init() {
	local cand="$1"
	[ -x "$cand" ] || return 1
	"$cand" init --help >/dev/null 2>&1 || "$cand" system init --help >/dev/null 2>&1
}

resolve_bin() {
	local cand="$1"
	[ -n "$cand" ] || return 1
	[ -x "$cand" ] || return 1
	(CDPATH= cd -- "$(dirname "$cand")" && printf '%s/%s\n' "$(pwd)" "$(basename "$cand")")
}

TEST_ZQK=""
if [ -n "$ARG_BIN" ]; then
	TEST_ZQK="$(resolve_bin "$ARG_BIN" || true)"
fi
if [ -z "$TEST_ZQK" ] && [ -n "${ZQK_BIN:-}" ]; then
	TEST_ZQK="$(resolve_bin "$ZQK_BIN" || true)"
fi
if [ -z "$TEST_ZQK" ] && bin_supports_init "${ROOT}/bin/zqk"; then
	TEST_ZQK="$(resolve_bin "${ROOT}/bin/zqk")"
fi
[ -n "$TEST_ZQK" ] || fail "no community-capable zqk binary (pass [zqk-bin] or set ZQK_BIN)"
bin_supports_init "$TEST_ZQK" || fail "binary lacks init / system init: $TEST_ZQK"
"$TEST_ZQK" ambient stop --help >/dev/null 2>&1 || fail "binary lacks ambient stop: $TEST_ZQK"

HAS_DAEMON_STATUS=0
if "$TEST_ZQK" daemon status --help >/dev/null 2>&1; then
	HAS_DAEMON_STATUS=1
fi
HAS_DAEMON_RECYCLE=0
if "$TEST_ZQK" daemon recycle --help >/dev/null 2>&1; then
	HAS_DAEMON_RECYCLE=1
fi
HAS_AMBIENT_STATUS=0
if "$TEST_ZQK" ambient status --help >/dev/null 2>&1; then
	HAS_AMBIENT_STATUS=1
fi

say "# community ambient teardown bounded (stranger temp-epoch)"
say "root=$ROOT binary=$TEST_ZQK"

run_bounded() {
	_secs=$1
	shift
	if command -v perl >/dev/null 2>&1; then
		perl -e 'alarm int(shift); exec @ARGV' -- "$_secs" "$@"
	else
		"$@"
	fi
}

WORK="$(mktemp -d "${TMPDIR:-/tmp}/zqk-amb-teardown.XXXXXX")"
PROJECT="$WORK/project"
LEGACY_PID_FILE="$PROJECT/.zqk/state/ambient/daemon.pid"
DAEMON_STATE_DIR="$PROJECT/.zqk/state/daemon"
CLEANED=0

extract_pid_from_daemon_status_json() {
	local json_payload="$1"
	local target_name="$2"
	if command -v python3 >/dev/null 2>&1; then
		python3 -c '
import json, sys
target = sys.argv[1]
raw = sys.stdin.read().strip()
if not raw:
    sys.exit(0)
try:
    data = json.loads(raw)
except Exception:
    sys.exit(0)
daemons = data.get("daemons") if isinstance(data, dict) else None
if not isinstance(daemons, list):
    sys.exit(0)
for item in daemons:
    if not isinstance(item, dict):
        continue
    if item.get("name") != target:
        continue
    pid = item.get("pid")
    state = str(item.get("actual_state") or "").lower()
    if isinstance(pid, int) and pid > 0 and state.startswith("running"):
        print(pid)
        sys.exit(0)
' "$target_name" <<<"$json_payload" 2>/dev/null || true
	fi
}

extract_overseer_running_from_daemon_status_json() {
	local json_payload="$1"
	if command -v python3 >/dev/null 2>&1; then
		python3 -c '
import json, sys
raw = sys.stdin.read().strip()
if not raw:
    sys.exit(0)
try:
    data = json.loads(raw)
except Exception:
    sys.exit(0)
if isinstance(data, dict):
    running = bool(data.get("overseer_running"))
    status = str(data.get("overseer_status") or "").lower()
    if running or status == "running":
        print("running")
' <<<"$json_payload" 2>/dev/null || true
	fi
}

extract_pid_from_ambient_status_json() {
	local json_payload="$1"
	if command -v python3 >/dev/null 2>&1; then
		python3 -c '
import json, sys
raw = sys.stdin.read().strip()
if not raw:
    sys.exit(0)
try:
    data = json.loads(raw)
except Exception:
    sys.exit(0)
if isinstance(data, dict):
    pid = data.get("pid")
    status = str(data.get("status") or "").lower()
    if isinstance(pid, int) and pid > 0 and status == "running":
        print(pid)
' <<<"$json_payload" 2>/dev/null || true
	fi
}

probe_ambient_pid() {
	local proj="$1"
	local bin="$2"
	local pid=""
	local out=""

	if [ "$HAS_DAEMON_STATUS" = "1" ]; then
		out="$(
			cd "$proj"
			unset ZQK_CURRENT_ROOT 2>/dev/null || true
			export ZQK_PROJECT_ROOT="$proj"
			export HOME="${WORK}/home"
			export ZQK_HOME="${WORK}/home"
			run_bounded 15 "$bin" daemon status -f json 2>/dev/null || true
		)"
		pid="$(extract_pid_from_daemon_status_json "$out" "ambient" || true)"
		if [ -n "$pid" ]; then
			printf '%s\n' "$pid"
			return 0
		fi
	fi

	if [ "$HAS_AMBIENT_STATUS" = "1" ]; then
		out="$(
			cd "$proj"
			unset ZQK_CURRENT_ROOT 2>/dev/null || true
			export ZQK_PROJECT_ROOT="$proj"
			export HOME="${WORK}/home"
			export ZQK_HOME="${WORK}/home"
			run_bounded 15 "$bin" ambient status --json 2>/dev/null || true
		)"
		pid="$(extract_pid_from_ambient_status_json "$out" || true)"
		if [ -n "$pid" ]; then
			printf '%s\n' "$pid"
			return 0
		fi
	fi

	if [ -f "$LEGACY_PID_FILE" ]; then
		pid="$(tr -d '[:space:]' <"$LEGACY_PID_FILE" || true)"
		if [ -n "$pid" ]; then
			printf '%s\n' "$pid"
			return 0
		fi
	fi
	return 0
}

probe_overseer_running() {
	local proj="$1"
	local bin="$2"
	local out=""
	if [ "$HAS_DAEMON_STATUS" != "1" ]; then
		return 0
	fi
	out="$(
		cd "$proj"
		unset ZQK_CURRENT_ROOT 2>/dev/null || true
		export ZQK_PROJECT_ROOT="$proj"
		export HOME="${WORK}/home"
		export ZQK_HOME="${WORK}/home"
		run_bounded 15 "$bin" daemon status -f json 2>/dev/null || true
	)"
	extract_overseer_running_from_daemon_status_json "$out" || true
}

stop_temp_ambient() {
	local proj="$1"
	local bin="$2"
	[ -d "$proj" ] || return 0
	(
		cd "$proj"
		unset ZQK_CURRENT_ROOT 2>/dev/null || true
		export ZQK_PROJECT_ROOT="$proj"
		export HOME="${WORK}/home"
		export ZQK_HOME="${WORK}/home"
		run_bounded 20 "$bin" ambient stop >/dev/null 2>&1 || true
		if [ "$HAS_DAEMON_RECYCLE" = "1" ]; then
			run_bounded 20 "$bin" daemon recycle --stop-only >/dev/null 2>&1 || true
		fi
	)
	sleep 0.2
}

cleanup() {
	if [ "$CLEANED" = "1" ]; then
		return 0
	fi
	stop_temp_ambient "$PROJECT" "$TEST_ZQK"
	pkill -f "$WORK" >/dev/null 2>&1 || true
	sleep 0.1
	chmod -R u+w "$WORK" >/dev/null 2>&1 || true
	rm -rf "$WORK" >/dev/null 2>&1 || true
}
trap cleanup EXIT

mkdir -p "$PROJECT" "$WORK/home"
(
	cd "$PROJECT"
	unset ZQK_PROJECT_ROOT ZQK_CURRENT_ROOT ZQK_ENABLE_STUDIO_PACK_TOOLS ZQK_STUDIO_DOGFOOD 2>/dev/null || true
	export HOME="$WORK/home"
	export ZQK_HOME="$WORK/home"
	if "$TEST_ZQK" init --help >/dev/null 2>&1; then
		run_bounded 45 "$TEST_ZQK" init >/dev/null
	else
		run_bounded 45 "$TEST_ZQK" system init >/dev/null
	fi
	# init configures overseer daemon registry; ensure ambient has a live target for teardown
	if "$TEST_ZQK" ambient ensure --help >/dev/null 2>&1; then
		run_bounded 30 "$TEST_ZQK" ambient ensure >/dev/null 2>&1 || true
	fi
)

PID_BEFORE=""
for _attempt in 1 2 3 4 5 6 7 8 9 10; do
	PID_BEFORE="$(probe_ambient_pid "$PROJECT" "$TEST_ZQK" || true)"
	if [ -n "$PID_BEFORE" ] && kill -0 "$PID_BEFORE" >/dev/null 2>&1; then
		break
	fi
	sleep 0.25
done

[ -n "$PID_BEFORE" ] || fail "expected live ambient daemon after init/ensure (checked daemon status, ambient status, and $LEGACY_PID_FILE)"
if ! kill -0 "$PID_BEFORE" >/dev/null 2>&1; then
	fail "ambient pid=$PID_BEFORE is not a live process before teardown"
fi
if [ -d "$DAEMON_STATE_DIR" ]; then
	say "daemon_state_dir=$DAEMON_STATE_DIR"
fi
say "ambient_live pid=$PID_BEFORE"

stop_temp_ambient "$PROJECT" "$TEST_ZQK"

if [ -f "$LEGACY_PID_FILE" ]; then
	fail "legacy daemon.pid still present after teardown: $LEGACY_PID_FILE"
fi
if kill -0 "$PID_BEFORE" >/dev/null 2>&1; then
	fail "ambient pid $PID_BEFORE still alive after teardown"
fi
PID_AFTER="$(probe_ambient_pid "$PROJECT" "$TEST_ZQK" || true)"
if [ -n "$PID_AFTER" ]; then
	fail "ambient daemon still reported running after teardown (pid=$PID_AFTER)"
fi
OVERSEER_AFTER="$(probe_overseer_running "$PROJECT" "$TEST_ZQK" || true)"
if [ "$OVERSEER_AFTER" = "running" ]; then
	fail "daemon overseer still reported running after teardown"
fi
if pgrep -f "$WORK" >/dev/null 2>&1; then
	fail "process(es) still bound to temp WORK after teardown: $WORK"
fi
say "ambient_stopped"

chmod -R u+w "$WORK" >/dev/null 2>&1 || true
rm -rf "$WORK"
CLEANED=1
if [ -e "$WORK" ]; then
	fail "temp WORK still exists after rm -rf (likely FD/daemon hold): $WORK"
fi

say "PASS: ambient teardown — stop clears supervision/pid; temp epoch removable"
say "AMBIENT_TEARDOWN_RESULT ok"
