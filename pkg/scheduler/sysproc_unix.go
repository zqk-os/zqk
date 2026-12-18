//go:build !windows

package scheduler

import "syscall"

type sysProcAttrSetter interface {
	SetSysProcAttr(attr *syscall.SysProcAttr)
}

func setRunWrapperProcessGroup(cmd sysProcAttrSetter) {
	cmd.SetSysProcAttr(&syscall.SysProcAttr{Setpgid: true})
}

// killPID signals a PID/PGID. Package-level var so F-CONC-011 tests can observe SIGKILL without
// touching real processes; production always uses syscall.Kill.
var killPID = func(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}
