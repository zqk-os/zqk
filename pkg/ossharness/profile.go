package ossharness

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ProfileSchema versions the persisted harness seat profile.
const ProfileSchema = "zqk.agent_harness.profile.v1"

const profileDirName = "agent_harness"

// Profile records how a seat reaches its model. It holds the API key env var name, never the key.
type Profile struct {
	Schema     string   `json:"schema"`
	SeatID     string   `json:"seat_id"`
	PersonaRef string   `json:"persona_ref"`
	AccountID  string   `json:"account_id,omitempty"`
	Provider   Provider `json:"provider"`
	Endpoint   string   `json:"endpoint"`
	APIBaseURL string   `json:"api_base_url"`
	Model      string   `json:"model"`
	APIKeyEnv  string   `json:"api_key_env,omitempty"`
	MCPCommand string   `json:"mcp_command"`
	Vendor     string   `json:"vendor"`
	UpdatedAt  string   `json:"updated_at"`
}

// ProfilePath is .zqk/state/agent_harness/<seat>.json under projectRoot.
func ProfilePath(projectRoot, seatID string) (string, error) {
	seat, err := SanitizeSeatID(seatID)
	if err != nil {
		return "", err
	}
	if seat != seatID {
		return "", fmt.Errorf("%w %q: expected sanitized form %q", ErrInvalidSeat, seatID, seat)
	}
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, profileDirName, seat+".json"), nil
}

// WriteProfile persists p with owner-only permissions and returns its path.
func WriteProfile(projectRoot string, p Profile) (string, error) {
	path, err := ProfilePath(projectRoot, p.SeatID)
	if err != nil {
		return "", err
	}
	p.Schema = ProfileSchema
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal harness profile: %w", err)
	}
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		return "", fmt.Errorf("create harness profile directory: %w", err)
	}
	if err := fileutil.WriteSecureFile(path, append(data, '\n')); err != nil {
		return "", fmt.Errorf("write harness profile: %w", err)
	}
	return path, nil
}

// ReadProfile loads a seat's profile; a missing profile wraps os.ErrNotExist.
func ReadProfile(projectRoot, seatID string) (Profile, error) {
	path, err := ProfilePath(projectRoot, seatID)
	if err != nil {
		return Profile{}, err
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return Profile{}, fmt.Errorf("read harness profile %s: %w", path, err)
	}
	var p Profile
	if err := json.Unmarshal(data, &p); err != nil {
		return Profile{}, fmt.Errorf("parse harness profile %s: %w", path, err)
	}
	return p, nil
}
