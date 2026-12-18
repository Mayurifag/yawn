package ai

import "os/exec"

func providerTerminator(cmd *exec.Cmd) func() error {
	return cmd.Cancel
}
