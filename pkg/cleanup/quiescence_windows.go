//go:build windows

package cleanup

// IsProcessGroupDead always reports drained on Windows (no Setpgid process groups).
func IsProcessGroupDead(pgid int) bool {
	return true
}
