package agentfeed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPeerSeatsRefreshAndLivenessEdges(t *testing.T) {
	if IsPIDAlive(0) || IsPIDAlive(-5) {
		t.Fatal("expected non-positive PIDs to report not alive")
	}
	if !IsPIDAlive(os.Getpid()) {
		t.Fatal("expected current process PID to report alive")
	}

	// listSeatWorkerAlivePIDs empty root and missing dir
	if m, err := listSeatWorkerAlivePIDs("  "); err != nil || len(m) != 0 {
		t.Fatalf("expected empty map for blank root, got %v err=%v", m, err)
	}
	emptyRoot := t.TempDir()
	if m, err := listSeatWorkerAlivePIDs(emptyRoot); err != nil || len(m) != 0 {
		t.Fatalf("expected empty map for missing dir, got %v err=%v", m, err)
	}

	// listSeatWorkerAlivePIDs when seat_workers path is a file (ReadDir error)
	fileRoot := t.TempDir()
	meshDir := filepath.Join(fileRoot, paths.ProjectDataDir, paths.StateDir, "mesh")
	if err := fileutil.MkdirAll(meshDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir mesh: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(meshDir, "seat_workers"), []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if _, err := listSeatWorkerAlivePIDs(fileRoot); err == nil {
		t.Fatal("expected ReadDir error when seat_workers is a file")
	}

	// listSeatWorkerAlivePIDs filtering: subdir, non-alive suffix, bad json, wrong schema, blank agent, stale ts, live valid
	root := t.TempDir()
	swDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "mesh", "seat_workers")
	if err := fileutil.MkdirAll(filepath.Join(swDir, "nested"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	writeSW := func(name, content string) {
		t.Helper()
		if err := fileutil.WriteFile(filepath.Join(swDir, name), []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	writeSW("ignore.txt", "hi")
	writeSW("bad.alive.json", "{not-json")
	writeSW("wrongschema.alive.json", `{"schema":"other","agent_id":"a","pid":1,"updated_at":"2026-12-06T00:00:00Z"}`)
	writeSW("blankagent.alive.json", `{"schema":"`+SeatWorkerAliveSchema+`","agent_id":"","pid":1,"updated_at":"2026-12-06T00:00:00Z"}`)
	writeSW("stale.alive.json", `{"schema":"`+SeatWorkerAliveSchema+`","agent_id":"stale","pid":1,"updated_at":"2020-01-01T00:00:00Z"}`)
	if _, err := WriteSeatWorkerAlive(root, "peer-agent-live", "sess-1", time.Time{}); err != nil {
		t.Fatalf("WriteSeatWorkerAlive failed: %v", err)
	}
	got, err := listSeatWorkerAlivePIDs(root)
	if err != nil {
		t.Fatalf("listSeatWorkerAlivePIDs failed: %v", err)
	}
	if got["peer-agent-live"] != os.Getpid() {
		t.Fatalf("expected live pid %d for peer-agent-live, got %v", os.Getpid(), got)
	}

	// SavePeerSeats guards and defaults
	if err := SavePeerSeats("", PeerSeatsFile{}); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	saveRoot := t.TempDir()
	if err := SavePeerSeats(saveRoot, PeerSeatsFile{}); err != nil {
		t.Fatalf("SavePeerSeats with nil map/empty schema failed: %v", err)
	}
}

func TestRePrimeAndInFlightStateEdges(t *testing.T) {
	root := t.TempDir()

	if _, err := LoadAgentInFlightState(root, "  "); err == nil {
		t.Fatal("expected error for blank agentID in LoadAgentInFlightState")
	}
	if err := SaveAgentInFlightState(root, AgentInFlightState{}); err == nil {
		t.Fatal("expected error for blank agentID in SaveAgentInFlightState")
	}
	if err := RecordInFlightSteering(root, "", InFlightSteering{}); err == nil {
		t.Fatal("expected error for blank agentID in RecordInFlightSteering")
	}
	if _, err := ListInFlightSteering(root, ""); err == nil {
		t.Fatal("expected error for blank agentID in ListInFlightSteering")
	}

	// FormatInFlightGuidance empty and default sender
	if got := FormatInFlightGuidance(nil); got != "" {
		t.Fatalf("expected empty string for nil guidance, got %q", got)
	}
	formatted := FormatInFlightGuidance([]InFlightSteering{{EventID: "EV-1", Message: "keep going"}})
	if !strings.Contains(formatted, "from steering") {
		t.Fatalf("expected default sender 'steering', got %q", formatted)
	}

	// Save defaults + Load + RecordInFlightSteering dedup
	if err := SaveAgentInFlightState(root, AgentInFlightState{AgentID: "peer-agent-1"}); err != nil {
		t.Fatalf("SaveAgentInFlightState failed: %v", err)
	}
	if err := RecordInFlightSteering(root, "peer-agent-1", InFlightSteering{EventID: "EV-1", Message: "m1"}); err != nil {
		t.Fatalf("RecordInFlightSteering first failed: %v", err)
	}
	if err := RecordInFlightSteering(root, "peer-agent-1", InFlightSteering{EventID: "EV-1", Message: "m1-dup"}); err != nil {
		t.Fatalf("RecordInFlightSteering dup failed: %v", err)
	}
	st, err := LoadAgentInFlightState(root, "peer-agent-1")
	if err != nil || len(st.ActiveGuidance) != 1 {
		t.Fatalf("expected 1 deduped guidance item, got %d err=%v", len(st.ActiveGuidance), err)
	}

	// Malformed JSON in LoadAgentInFlightState & recovery in RecordInFlightSteering
	badPath := AgentInFlightStatePath(root, "peer-corrupt")
	if err := fileutil.EnsureDir(filepath.Dir(badPath)); err != nil {
		t.Fatalf("mkdir in_flight: %v", err)
	}
	if err := fileutil.WriteFile(badPath, []byte("{corrupt"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}
	if _, err := LoadAgentInFlightState(root, "peer-corrupt"); err == nil {
		t.Fatal("expected unmarshal error on corrupt in-flight state")
	}
	if err := RecordInFlightSteering(root, "peer-corrupt", InFlightSteering{EventID: "EV-2", Message: "recovered"}); err != nil {
		t.Fatalf("expected RecordInFlightSteering to recover from corrupt file, got %v", err)
	}

	// Directory at state path -> read error
	dirPath := AgentInFlightStatePath(root, "peer-dir")
	if err := fileutil.MkdirAll(dirPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dirPath: %v", err)
	}
	if _, err := LoadAgentInFlightState(root, "peer-dir"); err == nil {
		t.Fatal("expected read error when in-flight state path is a directory")
	}
}

func TestSeatWorkerHelpersAndDoctorSocketEdges(t *testing.T) {
	root := t.TempDir()

	if _, err := WriteSeatWorkerAlive(root, "  ", "", time.Now()); err == nil {
		t.Fatal("expected error for blank agentID in WriteSeatWorkerAlive")
	}
	if got := SeatAttemptKey("", "ATK-123"); got != "ATK-123" {
		t.Fatalf("expected taskID fallback ATK-123, got %q", got)
	}
	if _, err := RecordSeatEventAttempt(root, "peer-1", " "); err == nil {
		t.Fatal("expected error for blank eventID in RecordSeatEventAttempt")
	}
	if c := SeatEventAttemptCount(root, "peer-1", ""); c != 0 {
		t.Fatalf("expected 0 count for blank eventID, got %d", c)
	}
	if err := ClearSeatEventAttempts(root, "peer-1", "MISSING"); err != nil {
		t.Fatalf("expected nil error clearing missing event, got %v", err)
	}

	// Corrupt attempts ledger falls back to empty map
	attPath := SeatWorkerAttemptsPath(root, "peer-bad")
	if err := fileutil.EnsureDir(filepath.Dir(attPath)); err != nil {
		t.Fatalf("mkdir attempts dir: %v", err)
	}
	if err := fileutil.WriteFile(attPath, []byte("{bad"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad attempts: %v", err)
	}
	if m := readSeatEventAttempts(attPath); len(m) != 0 {
		t.Fatalf("expected empty map for corrupt attempts file, got %v", m)
	}

	// SeatWorkerAlive edge paths: missing, bad json, bad timestamp, maxAge<=0 default, dir read err
	if alive, _, err := SeatWorkerAlive(root, "no-such-seat", time.Minute); err != nil || alive {
		t.Fatalf("expected missing seat alive=false err=nil, got alive=%v err=%v", alive, err)
	}
	badAlive := SeatWorkerAlivePath(root, "bad-json")
	if err := fileutil.WriteFile(badAlive, []byte("{bad"), paths.FilePerm644); err != nil {
		t.Fatalf("write badAlive: %v", err)
	}
	if _, _, err := SeatWorkerAlive(root, "bad-json", time.Minute); err == nil {
		t.Fatal("expected unmarshal error on bad alive json")
	}
	badTS := SeatWorkerAlivePath(root, "bad-ts")
	if err := fileutil.WriteFile(badTS, []byte(`{"agent_id":"bad-ts","updated_at":"not-a-time"}`), paths.FilePerm644); err != nil {
		t.Fatalf("write badTS: %v", err)
	}
	if _, _, err := SeatWorkerAlive(root, "bad-ts", time.Minute); err == nil {
		t.Fatal("expected timestamp parse error")
	}
	if _, err := WriteSeatWorkerAlive(root, "ok-seat", "s1", time.Now().UTC()); err != nil {
		t.Fatalf("WriteSeatWorkerAlive ok-seat: %v", err)
	}
	if alive, _, err := SeatWorkerAlive(root, "ok-seat", 0); err != nil || !alive {
		t.Fatalf("expected alive=true with default maxAge, got alive=%v err=%v", alive, err)
	}
	dirAlive := SeatWorkerAlivePath(root, "dir-seat")
	if err := fileutil.MkdirAll(dirAlive, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dirAlive: %v", err)
	}
	if _, _, err := SeatWorkerAlive(root, "dir-seat", time.Minute); err == nil {
		t.Fatal("expected read error when alive path is directory")
	}

	// inspectPrivilegedWriterSocket missing socket path
	docRes := &DoctorResult{}
	inspectPrivilegedWriterSocket(root, docRes)

	// CompletePeerAckAwaits empty eventID guard
	if _, err := CompletePeerAckAwaits(root, "  ", "peer-1"); err == nil {
		t.Fatal("expected error for empty eventID in CompletePeerAckAwaits")
	}

	// Correspondence matching helpers
	if seatMatchesAgent(Seat{AgentID: ""}, "a") || seatMatchesAgent(Seat{AgentID: "a"}, "b") || !seatMatchesAgent(Seat{AgentID: "a"}, "a") {
		t.Fatal("unexpected seatMatchesAgent behavior")
	}
	if seatMatchesPersona(Seat{PersonaRef: ""}, "PER-1") || !seatMatchesPersona(Seat{PersonaRef: "PER-1"}, "PER-1") {
		t.Fatal("unexpected seatMatchesPersona behavior")
	}
	if !addressedToSeat(Seat{AgentID: "peer-1"}, map[string]any{JSONFieldToAgentID: "all"}, "hello") {
		t.Fatal("expected broadcast 'all' to address seat")
	}
	if !addressedToSeat(Seat{AgentID: "peer-1", RoleHints: []string{" ", "tpm"}}, map[string]any{}, "ATTN TPM please review") {
		t.Fatal("expected ATTN TPM to match role hint")
	}
	if addressedToSeat(Seat{AgentID: "peer-1", RoleHints: []string{"qa"}}, map[string]any{}, "ATTN TPM please review") {
		t.Fatal("expected ATTN TPM not to match qa seat")
	}
}

func TestLoadPeerSeatsAndOrchestratePlanEdges(t *testing.T) {
	if _, err := LoadPeerSeats("  "); err == nil {
		t.Fatal("expected error for blank root in LoadPeerSeats")
	}

	root := t.TempDir()
	seatsPath := paths.PeerSeatsPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(seatsPath)); err != nil {
		t.Fatalf("mkdir peer seats dir: %v", err)
	}
	// Empty JSON object -> defaults SchemaVersion="1" and non-nil Seats map
	if err := fileutil.WriteFile(seatsPath, []byte(`{}`), paths.FilePerm644); err != nil {
		t.Fatalf("write empty peer seats: %v", err)
	}
	f, err := LoadPeerSeats(root)
	if err != nil || f.SchemaVersion != "1" || f.Seats == nil {
		t.Fatalf("expected defaulted PeerSeatsFile, got %+v err=%v", f, err)
	}
	// Corrupt JSON
	if err := fileutil.WriteFile(seatsPath, []byte(`{bad`), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt peer seats: %v", err)
	}
	if _, err := LoadPeerSeats(root); err == nil {
		t.Fatal("expected parse error for corrupt peer seats JSON")
	}
	// Directory at peer_seats.json -> read error
	dirRoot := t.TempDir()
	if err := fileutil.MkdirAll(paths.PeerSeatsPath(dirRoot), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir peer_seats dir: %v", err)
	}
	if _, err := LoadPeerSeats(dirRoot); err == nil {
		t.Fatal("expected read error when peer_seats.json is a directory")
	}

	// OrchestratePlan helpers
	if got := ComposeOrchestratePlanMessage(" ", "extra"); got != "" {
		t.Fatalf("expected empty message for blank planID, got %q", got)
	}
	if got := ComposeOrchestratePlanMessage("PRI-1", "extra line"); !strings.Contains(got, "PRI-1\nextra line") {
		t.Fatalf("unexpected ComposeOrchestratePlanMessage: %q", got)
	}
	if got := FirstPersonaRef(nil); got != "" {
		t.Fatalf("expected empty FirstPersonaRef for nil, got %q", got)
	}
	if got := FirstPersonaRef(map[string]any{"persona_refs": []string{"PER-1"}}); got != "PER-1" {
		t.Fatalf("expected PER-1 from []string, got %q", got)
	}
	if got := FirstPersonaRef(map[string]any{"persona_refs": []any{"", "PER-2"}}); got != "PER-2" {
		t.Fatalf("expected PER-2 from []any, got %q", got)
	}
	if CorrespondenceHasOrchestratePlan(nil, " ") {
		t.Fatal("expected false for blank planID")
	}

	// readOrchestrateDuty corrupt & empty PlanID
	dutyPath := orchestrateDutyPath(root, "peer-1")
	if err := fileutil.EnsureDir(filepath.Dir(dutyPath)); err != nil {
		t.Fatalf("mkdir duty dir: %v", err)
	}
	if err := fileutil.WriteFile(dutyPath, []byte(`{bad`), paths.FilePerm644); err != nil {
		t.Fatalf("write bad duty: %v", err)
	}
	if _, ok := readOrchestrateDuty(root, "peer-1"); ok {
		t.Fatal("expected ok=false for corrupt orchestrate duty")
	}
	if err := fileutil.WriteFile(dutyPath, []byte(`{"plan_id":""}`), paths.FilePerm644); err != nil {
		t.Fatalf("write empty plan duty: %v", err)
	}
	if _, ok := readOrchestrateDuty(root, "peer-1"); ok {
		t.Fatal("expected ok=false for empty plan_id duty")
	}
	if err := writeOrchestrateDuty(root, orchestrateDuty{FromAgentID: "peer-1", PlanID: "PRI-9"}); err != nil {
		t.Fatalf("writeOrchestrateDuty failed: %v", err)
	}
	if d, ok := readOrchestrateDuty(root, "peer-1"); !ok || d.PlanID != "PRI-9" {
		t.Fatalf("expected PRI-9 duty, got %+v ok=%v", d, ok)
	}
}
