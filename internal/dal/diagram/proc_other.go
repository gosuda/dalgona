//go:build !unix

package diagram

import "os/exec"

func configureWorkerCmd(*exec.Cmd) {}
