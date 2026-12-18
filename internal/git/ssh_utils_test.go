package git

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCheckSSHKeysAvailable(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	_, err := CheckSSHKeysAvailable(t.Context())
	require.ErrorIs(t, err, ErrSSHAddNotFound)
	if runtime.GOOS == "windows" {
		return
	}
	path := filepath.Join(dir, "ssh-add")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\necho 'The agent has no identities.' >&2\nexit 1\n"), 0700))
	available, err := CheckSSHKeysAvailable(t.Context())
	require.NoError(t, err)
	require.False(t, available)
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexec /bin/sleep 5\n"), 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = CheckSSHKeysAvailable(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
