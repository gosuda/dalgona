//go:build !unix

package diagram

import "os/exec"

func configureWorkerCmd(*exec.Cmd) {}

func killWorkerCmd(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
