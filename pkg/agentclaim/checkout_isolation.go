package agentclaim

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultCheckoutLeaseTTL is how long a checkout seat lease remains active without renewal.
	DefaultCheckoutLeaseTTL = 30 * time.Minute

	checkoutSeatFileName = "checkout_seat.json"
)

// CheckoutLease records which agent seat is actively using a git checkout / project root.
// Two seats sharing one checkout risk clobbering each other's kernel writes and git state;
// each seat should work in its own linked git worktree (GH #3703).
type CheckoutLease struct {
	SeatID       string `json:"seat_id"`
	CheckoutRoot string `json:"checkout_root"`
	PID          int    `json:"pid"`
	AcquiredAt   string `json:"acquired_at"`
	HeartbeatAt  string `json:"heartbeat_at"`
	TTLSeconds   int    `json:"ttl_seconds"`
}

// CheckoutLeasePath returns the per-checkout seat lease path under .zqk/state/.
func CheckoutLeasePath(projectRoot string) string {
	return filepath.Join(paths.StateDirPath(projectRoot), checkoutSeatFileName)
}

// LoadCheckoutLease reads the current checkout lease for projectRoot, returning (nil, nil) if absent.
func LoadCheckoutLease(projectRoot string) (*CheckoutLease, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, nil
	}
	data, err := fileutil.ReadFile(CheckoutLeasePath(projectRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("read checkout lease").Wrap(err)
	}
	var lease CheckoutLease
	if err := json.Unmarshal(data, &lease); err != nil {
		return nil, errfmt.Newf("parse checkout lease").Wrap(err)
	}
	return &lease, nil
}

func (l *CheckoutLease) isActive(now time.Time) bool {
	if l == nil || strings.TrimSpace(l.SeatID) == "" {
		return false
	}
	ttl := DefaultCheckoutLeaseTTL
	if l.TTLSeconds > 0 {
		ttl = time.Duration(l.TTLSeconds) * time.Second
	}
	refTimeStr := strings.TrimSpace(l.HeartbeatAt)
	if refTimeStr == "" {
		refTimeStr = strings.TrimSpace(l.AcquiredAt)
	}
	refTime, err := time.Parse(time.RFC3339, refTimeStr)
	if err != nil {
		return false
	}
	return now.Sub(refTime) <= ttl
}

// CheckCheckoutOccupancy reports whether another seat currently holds an active
// checkout lease for projectRoot.
func CheckCheckoutOccupancy(projectRoot, seatID string) (holder string, conflict bool) {
	projectRoot = strings.TrimSpace(projectRoot)
	seatID = strings.TrimSpace(seatID)
	if projectRoot == "" || seatID == "" {
		return "", false
	}
	lease, err := LoadCheckoutLease(projectRoot)
	if err != nil || lease == nil {
		return "", false
	}
	if !lease.isActive(time.Now().UTC()) {
		return "", false
	}
	if strings.EqualFold(strings.TrimSpace(lease.SeatID), seatID) {
		return "", false
	}
	return lease.SeatID, true
}

// WorktreeIsolationGuidance returns an actionable message explaining how to isolate
// requestingSeat into its own linked git worktree instead of sharing projectRoot.
func WorktreeIsolationGuidance(projectRoot, holderSeat, requestingSeat string) string {
	return fmt.Sprintf(
		"checkout %s is actively used by seat %q; isolate seat %q in a linked git worktree (`git worktree add <path> -b seat/%s` and `ZQK_PROJECT_ROOT=<path>`) to prevent kernel write collisions",
		projectRoot, holderSeat, requestingSeat, sanitizeClaimant(requestingSeat),
	)
}

// AcquireCheckoutLease claims or renews the checkout lease for seatID in projectRoot.
// If another seat holds an active lease on the same checkout, it fails closed with
// WorktreeIsolationGuidance.
func AcquireCheckoutLease(projectRoot, seatID string, ttl time.Duration) (*CheckoutLease, error) {
	projectRoot = strings.TrimSpace(projectRoot)
	seatID = strings.TrimSpace(seatID)
	if projectRoot == "" || seatID == "" {
		return nil, errfmt.Errorf("project root and seat id are required to acquire checkout lease")
	}
	if ttl <= 0 {
		ttl = DefaultCheckoutLeaseTTL
	}
	if holder, conflict := CheckCheckoutOccupancy(projectRoot, seatID); conflict {
		return nil, errfmt.Errorf("%s", WorktreeIsolationGuidance(projectRoot, holder, seatID))
	}
	now := time.Now().UTC()
	acquiredAt := now.Format(time.RFC3339)
	if existing, err := LoadCheckoutLease(projectRoot); err == nil && existing != nil && strings.EqualFold(strings.TrimSpace(existing.SeatID), seatID) && existing.AcquiredAt != "" {
		acquiredAt = existing.AcquiredAt
	}
	lease := &CheckoutLease{
		SeatID:       seatID,
		CheckoutRoot: filepath.Clean(projectRoot),
		PID:          os.Getpid(),
		AcquiredAt:   acquiredAt,
		HeartbeatAt:  now.Format(time.RFC3339),
		TTLSeconds:   int(ttl.Seconds()),
	}
	leasePath := CheckoutLeasePath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(leasePath), paths.DirPerm755); err != nil {
		return nil, errfmt.Newf("create checkout lease directory").Wrap(err)
	}
	data, err := json.MarshalIndent(lease, "", "  ")
	if err != nil {
		return nil, errfmt.Newf("marshal checkout lease").Wrap(err)
	}
	if err := fileutil.WriteSecureFile(leasePath, append(data, '\n')); err != nil {
		return nil, errfmt.Newf("write checkout lease").Wrap(err)
	}
	return lease, nil
}

// ReleaseCheckoutLease removes the checkout lease for projectRoot if held by seatID
// (or unconditionally when seatID is empty).
func ReleaseCheckoutLease(projectRoot, seatID string) error {
	projectRoot = strings.TrimSpace(projectRoot)
	seatID = strings.TrimSpace(seatID)
	if projectRoot == "" {
		return nil
	}
	if seatID != "" {
		lease, err := LoadCheckoutLease(projectRoot)
		if err != nil || lease == nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(lease.SeatID), seatID) {
			return nil
		}
	}
	if err := fileutil.Remove(CheckoutLeasePath(projectRoot)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
