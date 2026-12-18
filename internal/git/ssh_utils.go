package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

const noIdentitiesMsg = "The agent has no identities"

var ErrSSHAddNotFound = errors.New("ssh-add not found in PATH")

func CheckSSHKeysAvailable(ctx context.Context) (bool, error) {
	cmd := exec.CommandContext(ctx, "ssh-add", "-l")
	if cmd.Err != nil {
		return false, fmt.Errorf("%w: %w", ErrSSHAddNotFound, cmd.Err)
	}
	cmd.WaitDelay = pipeWaitDelay
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil {
		return true, nil
	}

	if _, ok := err.(*exec.ExitError); ok && strings.Contains(string(output), noIdentitiesMsg) {
		return false, nil
	}

	return false, err
}
