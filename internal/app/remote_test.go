package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/Mayurifag/yawn/internal/config"
	"github.com/Mayurifag/yawn/internal/git"
)

func TestEnsureSSHRemote_AlreadySSH(t *testing.T) {
	a := NewApp(config.Config{PushCommand: config.DefaultPushCommand}, &git.ExecGitClient{RepoPath: t.TempDir()})
	squashTestGit(t, a, "init")
	squashTestGit(t, a, "remote", "add", "origin", "git@github.com:o/r.git")
	if _, err := a.ensureSSHRemote(); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if strings.Contains(squashTestGit(t, a, "config", "--local", "--name-only", "--list"), "remote.origin.pushurl") {
		t.Errorf("SetRemoteURL must not be called for SSH remote")
	}
}

func TestIsRetryableNetworkErr(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"timeout", git.ErrNetworkTimeout, true},
		{"wrapped timeout", errors.New("x: " + git.ErrNetworkTimeout.Error()), false},
		{"auth gitErr", &git.GitError{Command: "git push", Output: "Permission denied (publickey)"}, false},
		{"non-fast-forward", &git.GitError{Command: "git push", Output: "rejected (non-fast-forward)"}, false},
		{"transient gitErr", &git.GitError{Command: "git push", Output: "fatal: unable to access remote: Could not resolve host"}, true},
		{"saving upstream after push", &git.GitError{Command: "git config branch.feature.remote origin", Output: "could not lock config file"}, false},
		{"nil", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryableNetworkErr(tc.err); got != tc.want {
				t.Errorf("isRetryableNetworkErr(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
