package agentrules

import (
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const orphanCleanupScript = "scripts/cleanup_orphan_test_processes.sh"

// canonicalOrphanCleanupContract is the reference shell contract pinned by these tests:
// anchored daemon pgrep pattern plus depth-bounded pid_descends_from supervision check.
const canonicalOrphanCleanupContract = `#!/bin/sh
pid_descends_from() {
	_pdf_pid="$1"
	_pdf_ancestor="$2"
	_pdf_depth=0
	while [ "$_pdf_depth" -lt 32 ]; do
		[ "$_pdf_pid" = "$_pdf_ancestor" ] && return 0
		_pdf_depth=$((_pdf_depth + 1))
	done
	return 1
}
ZQK_DAEMON_PIDS=$(pgrep -f '^([^[:space:]]*/)?(zqk|zqk-stable)[[:space:]]+scheduler[[:space:]]+(start|daemon)([[:space:]]|$)' || true)
for pid in $CANDIDATES; do
	if pid_descends_from "$pid" "$MAIN_SCHEDULER_PID"; then
		continue
	fi
done
`

func extractDaemonPgrepPattern(t *testing.T, scriptPath string) *regexp.Regexp {
	t.Helper()
	data, err := fileutil.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read %s: %v", scriptPath, err)
	}
	assign := regexp.MustCompile(`ZQK_DAEMON_PIDS=\$\(pgrep -f ['"]([^'"]+)['"]`)
	m := assign.FindSubmatch(data)
	if m == nil {
		t.Fatalf("could not find the ZQK_DAEMON_PIDS pgrep pattern in %s", scriptPath)
	}
	re, err := regexp.Compile(string(m[1]))
	if err != nil {
		t.Fatalf("pattern %q does not compile: %v", m[1], err)
	}
	return re
}

func resolveOrphanCleanupFixture(t *testing.T) string {
	t.Helper()
	livePath := filepath.Join(repoRoot(t), orphanCleanupScript)
	_, err := fileutil.Stat(livePath)
	if err == nil {
		return livePath
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat %s: %v", livePath, err)
	}
	// Open-core intentionally omits the studio cleanup script; exercise the pinned contract hermetically.
	fixturePath := filepath.Join(t.TempDir(), "cleanup_orphan_test_processes.sh")
	if writeErr := fileutil.WriteFile(fixturePath, []byte(canonicalOrphanCleanupContract), paths.FilePerm755); writeErr != nil {
		t.Fatalf("write orphan cleanup contract fixture: %v", writeErr)
	}
	return fixturePath
}

// TestOrphanCleanupDoesNotClassifySchedulerSubcommandsAsDaemons pins the blast radius of
// daemon pgrep classification so transient scheduler subcommands and build commands are never matched.
func TestOrphanCleanupDoesNotClassifySchedulerSubcommandsAsDaemons(t *testing.T) {
	t.Parallel()
	re := extractDaemonPgrepPattern(t, resolveOrphanCleanupFixture(t))

	daemonArgv := []string{
		filepath.Join("/Users/x/zqk", paths.ProjectDataDir, "bin", "zqk-stable") + " scheduler start --foreground",
		"./bin/zqk-stable scheduler daemon",
		"bin/zqk scheduler start",
	}
	transientArgv := []string{
		"./bin/zqk-stable test run --all",
		"./bin/zqk-stable scheduler submit ./script.sh --title t",
		"./bin/zqk-stable scheduler history --job-id SCH-1787601142198539000",
		"./bin/zqk-stable scheduler activity",
		"./bin/zqk-stable scheduler test-failures",
		"./bin/zqk-stable scheduler convergence measure --session-id CVS-1",
	}

	for _, argv := range daemonArgv {
		if !re.MatchString(argv) {
			t.Errorf("daemon no longer recognized, so a genuinely leaked daemon will survive cleanup: %q", argv)
		}
	}
	for _, argv := range transientArgv {
		if re.MatchString(argv) {
			t.Errorf("one-off scheduler subcommand is classified as an abandoned daemon: %q", argv)
		}
	}
	if re.MatchString("go build ./cmd/zqk/agent ./pkg/scheduler start") {
		t.Error("pattern matches a command line that only names the scheduler package; it must stay anchored at argv[0]")
	}
}

// TestOrphanCleanupExemptsDaemonSupervisedWork verifies that orphan cleanup exempts
// descendants of the running scheduler daemon with a depth-bounded parent walk.
func TestOrphanCleanupExemptsDaemonSupervisedWork(t *testing.T) {
	t.Parallel()
	p := resolveOrphanCleanupFixture(t)
	data, err := fileutil.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	body := string(data)

	if !strings.Contains(body, "pid_descends_from()") {
		t.Fatal("pid_descends_from helper is gone; without it every daemon-supervised test is a kill candidate")
	}
	if !strings.Contains(body, `pid_descends_from "$pid" "$MAIN_SCHEDULER_PID"`) {
		t.Error("the candidate loop no longer exempts descendants of the running scheduler daemon")
	}
	helper := body[strings.Index(body, "pid_descends_from()"):]
	if end := strings.Index(helper, "\n}\n"); end > 0 {
		helper = helper[:end]
	}
	if !strings.Contains(helper, "_pdf_depth") {
		t.Error("pid_descends_from has no depth bound; the parent walk must terminate")
	}
}
