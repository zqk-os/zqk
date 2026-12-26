package execwrap

import (
	"bytes"
	"os/exec"
)

// CaptureOutput directs the command's standard output and standard error into buffers.
func CaptureOutput(cmd *exec.Cmd) (stdout, stderr *bytes.Buffer) {
	stdout = &bytes.Buffer{}
	stderr = &bytes.Buffer{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return stdout, stderr
}
