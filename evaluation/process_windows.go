//go:build windows

package evaluation

import "os/exec"

func configureCommand(*exec.Cmd) {}

func terminateCommand(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
