//go:build windows

package zqksession

import "os"

func currentProcessGroup() int {
	return 0
}

func processAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	_, err := os.FindProcess(pid)
	return err == nil
}
