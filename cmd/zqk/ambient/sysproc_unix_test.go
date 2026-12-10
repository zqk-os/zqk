//go:build !windows

package ambient

import (
	"os/exec"
	"testing"
)

func TestSetDaemonSysProcAttr_SetsSetsid(t *testing.T) {
	cmd := &exec.Cmd{}
	setDaemonSysProcAttr(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Fatalf("expected SysProcAttr.Setsid=true, got %+v", cmd.SysProcAttr)
	}
}
