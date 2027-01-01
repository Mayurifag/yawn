package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Mayurifag/yawn/internal/config"
	"github.com/Mayurifag/yawn/internal/git"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCancelledSquashPreservesBranch(t *testing.T) {
	a, original := newSquashTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := a.RunSquash(ctx, "")

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, original, squashTestGit(t, a, "rev-parse", "HEAD"))
	assert.Empty(t, squashTestGit(t, a, "status", "--porcelain"))
}

func TestRunSquashPreservesTree(t *testing.T) {
	a, _ := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	tree := squashTestGit(t, a, "rev-parse", "HEAD^{tree}")

	require.NoError(t, a.RunSquash(context.Background(), ""))

	assert.Equal(t, "1", squashTestGit(t, a, "rev-list", "--count", "master..HEAD"))
	assert.Equal(t, "feat: squash branch", squashTestGit(t, a, "log", "-1", "--format=%s"))
	assert.Equal(t, tree, squashTestGit(t, a, "rev-parse", "HEAD^{tree}"))
	assert.Empty(t, squashTestGit(t, a, "status", "--porcelain"))
}

func TestSquashChecksLocalRedactionRulesWhenKeepingChanges(t *testing.T) {
	a, original := newSquashTestApp(t)
	a.Config.MainProvider = "unavailable"
	path := filepath.Join(a.GitClient.(*git.ExecGitClient).RepoPath, ".gitattributes")
	rule := "one.txt yawn=skip # invalid\n"
	require.NoError(t, os.WriteFile(path, []byte(rule), 0600))
	snapshot, err := a.GitClient.SnapshotStaged()
	require.NoError(t, err)
	base := squashTestGit(t, a, "rev-parse", "master")

	_, err = a.prepareSquash(t.Context(), snapshot, base, 2, dirtyKeep)

	require.ErrorContains(t, err, "attributes")
	require.Equal(t, original, squashTestGit(t, a, "rev-parse", "HEAD"))
	require.Empty(t, squashTestGit(t, a, "stash", "list"))
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, rule, string(content))
}

func TestSquashRefusesRecreatedParentBelowBranchPoint(t *testing.T) {
	a, original := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	squashTestGit(t, a, "branch", "stack", "HEAD~1")
	squashTestGit(t, a, "switch", "-c", "child", "stack")
	squashTestGit(t, a, "merge", "--ff-only", "feature")
	squashTestGit(t, a, "branch", "-D", "stack")
	squashTestGit(t, a, "branch", "stack", "master")

	require.ErrorContains(t, a.RunSquash(t.Context(), ""), "--base")
	require.Equal(t, original, squashTestGit(t, a, "rev-parse", "HEAD"))
	require.NoError(t, a.RunSquash(t.Context(), "master"))
	require.Equal(t, "1", squashTestGit(t, a, "rev-list", "--count", "master..HEAD"))
}

func TestSquashProtectsConfiguredRemoteDefaultBranch(t *testing.T) {
	a, original := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	remote := t.TempDir()
	squashTestGit(t, a, "init", "--bare", "-b", "feature", remote)
	squashTestGit(t, a, "remote", "add", "upstream", remote)
	squashTestGit(t, a, "push", "upstream", "feature")
	squashTestGit(t, a, "remote", "set-head", "upstream", "feature")
	a.Config.PushCommand = "git push upstream HEAD"
	a.Config.SquashAutoPush = true

	require.ErrorContains(t, a.RunSquash(t.Context(), ""), "default branch")
	require.Equal(t, original, squashTestGit(t, a, "rev-parse", "HEAD"))
	require.Equal(t, original, squashTestGit(t, a, "--git-dir="+remote, "rev-parse", "HEAD"))
}

func TestSquashProtectsLocalDefaultWhenOnlyTopicWasPublished(t *testing.T) {
	a, original := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	remote := t.TempDir()
	squashTestGit(t, a, "init", "--bare", "-b", "master", remote)
	squashTestGit(t, a, "remote", "add", "origin", remote)
	squashTestGit(t, a, "push", "origin", "feature")
	squashTestGit(t, a, "switch", "master")
	squashTestGit(t, a, "merge", "--ff-only", "feature")
	a.Config.PushCommand = config.DefaultPushCommand

	require.ErrorContains(t, a.RunSquash(t.Context(), "HEAD~2"), "default branch")
	require.Equal(t, original, squashTestGit(t, a, "rev-parse", "HEAD"))
}

func TestSquashProtectsSoleRemoteBranchWithoutTrackingHEAD(t *testing.T) {
	a, original := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	remote := t.TempDir()
	squashTestGit(t, a, "init", "--bare", "-b", "feature", remote)
	squashTestGit(t, a, "remote", "add", "origin", remote)
	squashTestGit(t, a, "push", "origin", "feature")
	a.Config.PushCommand = config.DefaultPushCommand

	require.ErrorContains(t, a.RunSquash(t.Context(), ""), "default branch")
	require.Equal(t, original, squashTestGit(t, a, "rev-parse", "HEAD"))
}

func TestSquashDoesNotOverwriteDestinationDefaultBranch(t *testing.T) {
	a, original := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	remote := t.TempDir()
	squashTestGit(t, a, "init", "--bare", "-b", "master", remote)
	squashTestGit(t, a, "remote", "add", "origin", remote)
	squashTestGit(t, a, "push", "origin", "feature:master")
	a.Config.PushCommand = "git push origin HEAD:master"
	a.Config.SquashAutoPush = true

	require.ErrorContains(t, a.RunSquash(t.Context(), ""), "default branch")
	require.Equal(t, original, squashTestGit(t, a, "--git-dir="+remote, "rev-parse", "HEAD"))
}

func TestSquashAllowsOnlyPublishedTopicOnSecondaryRemote(t *testing.T) {
	a, _ := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	remote := t.TempDir()
	squashTestGit(t, a, "init", "--bare", "-b", "master", remote)
	squashTestGit(t, a, "remote", "add", "upstream", remote)
	squashTestGit(t, a, "push", "upstream", "feature")
	a.Config.PushCommand = "git push upstream HEAD"
	a.Config.SquashAutoPush = true

	require.NoError(t, a.RunSquash(t.Context(), ""))
	require.Equal(t, "1", squashTestGit(t, a, "rev-list", "--count", "master..HEAD"))
	require.Equal(t, squashTestGit(t, a, "rev-parse", "HEAD"), squashTestGit(t, a, "--git-dir="+remote, "rev-parse", "feature"))
}

func TestSquashStopsWhenCheckoutChangesDuringGeneration(t *testing.T) {
	for _, action := range []string{"switch master", "add late.txt"} {
		t.Run(action, func(t *testing.T) {
			a, original := newSquashTestApp(t)
			fakeSquashOpenCode(t)
			repo := a.GitClient.(*git.ExecGitClient).RepoPath
			base := squashTestGit(t, a, "rev-parse", "master")
			t.Setenv("SQUASH_REPO", repo)
			t.Setenv("SQUASH_ACTION", action)
			err := a.RunSquash(context.Background(), "")
			require.ErrorContains(t, err, "changed")
			require.Equal(t, base, squashTestGit(t, a, "rev-parse", "master"))
			require.Equal(t, original, squashTestGit(t, a, "rev-parse", "feature"))
			if action == "add late.txt" {
				require.Equal(t, "late.txt", squashTestGit(t, a, "diff", "--cached", "--name-only"))
			}
		})
	}
}

func TestRunSquashAutoPushRequiresIntegratedRemoteTip(t *testing.T) {
	for _, tc := range []struct {
		name       string
		remoteOnly bool
		fetch      bool
	}{
		{name: "already integrated"},
		{name: "unseen remote commit", remoteOnly: true},
		{name: "fetched but not integrated", remoteOnly: true, fetch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, original := newSquashTestApp(t)
			fakeSquashOpenCode(t)
			a.Config.PushCommand = config.DefaultPushCommand
			a.Config.SquashAutoPush = true

			remote := t.TempDir()
			squashTestGit(t, a, "init", "--bare", "--initial-branch=master", remote)
			squashTestGit(t, a, "remote", "add", "origin", remote)
			squashTestGit(t, a, "push", "-u", "origin", "master", "feature")
			remoteTip := original
			if tc.remoteOnly {
				remoteTip = squashTestGit(t, a, "commit-tree", "HEAD^{tree}", "-p", original, "-m", "collaborator commit")
				squashTestGit(t, a, "push", remote, remoteTip+":refs/heads/feature")
			}
			if tc.fetch {
				squashTestGit(t, a, "fetch", "origin")
			}

			require.NoError(t, a.RunSquash(context.Background(), ""))

			assert.Equal(t, "1", squashTestGit(t, a, "rev-list", "--count", "master..HEAD"))
			if !tc.remoteOnly {
				remoteTip = squashTestGit(t, a, "rev-parse", "HEAD")
			}
			assert.Equal(t, remoteTip, squashTestGit(t, a, "--git-dir="+remote, "rev-parse", "refs/heads/feature"))
			if tc.remoteOnly {
				a.Config.AutoPush = true
				require.NoError(t, a.RunForcePush())
				assert.Equal(t, remoteTip, squashTestGit(t, a, "--git-dir="+remote, "rev-parse", "refs/heads/feature"))
			}
		})
	}
}

func TestRunSquashCommitFailureRestoresBranch(t *testing.T) {
	a, original := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	hooks := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o700))
	squashTestGit(t, a, "config", "core.hooksPath", hooks)

	err := a.RunSquash(context.Background(), "")

	require.ErrorContains(t, err, "failed to commit")
	assert.Equal(t, original, squashTestGit(t, a, "rev-parse", "HEAD"))
	assert.Empty(t, squashTestGit(t, a, "status", "--porcelain"))
}

func TestCommitDoesNotPushUnreviewedHistory(t *testing.T) {
	for _, action := range []string{
		"git switch -q master",
		"git -c core.hooksPath=/dev/null commit -q --allow-empty -m extra",
		`git update-ref HEAD "$(git commit-tree HEAD^{tree} -p HEAD^ -p HEAD -m extra)"`,
	} {
		t.Run(action, func(t *testing.T) {
			a, _ := newSquashTestApp(t)
			fakeSquashOpenCode(t)
			a.Config.PushCommand = config.DefaultPushCommand
			a.Config.AutoPush = true
			remote := t.TempDir()
			squashTestGit(t, a, "init", "--bare", "-b", "master", remote)
			squashTestGit(t, a, "remote", "add", "origin", remote)
			hooks := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(hooks, "post-commit"), []byte("#!/bin/sh\n"+action+"\n"), 0o700))
			squashTestGit(t, a, "config", "core.hooksPath", hooks)
			squashTestGit(t, a, "rm", "one.txt")
			require.ErrorContains(t, a.Run(t.Context()), "not pushing")
			require.Empty(t, squashTestGit(t, a, "--git-dir="+remote, "for-each-ref", "refs/heads"))
		})
	}
}

func TestCommitPushesReviewedMerge(t *testing.T) {
	a, feature := newSquashTestApp(t)
	fakeSquashOpenCode(t)
	a.Config.PushCommand = config.DefaultPushCommand
	a.Config.AutoPush = true
	remote := t.TempDir()
	squashTestGit(t, a, "init", "--bare", "-b", "master", remote)
	squashTestGit(t, a, "remote", "add", "origin", remote)
	squashTestGit(t, a, "tag", "-a", "reviewed", "-m", "reviewed")
	squashTestGit(t, a, "switch", "master")
	base := squashTestGit(t, a, "rev-parse", "HEAD")
	squashTestGit(t, a, "merge", "--no-ff", "--no-commit", "reviewed")
	squashTestGit(t, a, "rm", "-f", "one.txt")
	require.NoError(t, a.Run(t.Context()))
	require.Equal(t, base+" "+feature, squashTestGit(t, a, "--git-dir="+remote, "log", "-1", "--format=%P"))
}

func newSquashTestApp(t *testing.T) (*App, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := t.TempDir()
	a := NewApp(config.Config{
		MainProvider:          config.ProviderOpenCodeCLI,
		RequestTimeoutSeconds: 15,
	}, &git.ExecGitClient{RepoPath: repo})
	squashTestGit(t, a, "init", "-b", "master")
	squashTestGit(t, a, "config", "user.name", "Test User")
	squashTestGit(t, a, "config", "user.email", "test@example.com")
	squashTestGit(t, a, "commit", "--allow-empty", "-m", "base")
	squashTestGit(t, a, "checkout", "-b", "feature")
	for _, name := range []string{"one.txt", "two.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(name+"\n"), 0o600))
		squashTestGit(t, a, "add", name)
		squashTestGit(t, a, "commit", "-m", name)
	}
	return a, squashTestGit(t, a, "rev-parse", "HEAD")
}

func squashTestGit(t *testing.T, a *App, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = a.GitClient.(*git.ExecGitClient).RepoPath
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func fakeSquashOpenCode(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake opencode executable requires a POSIX shell")
	}
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "opencode"), []byte(`#!/bin/sh
if [ -n "$SQUASH_REPO" ]; then
	cd "$SQUASH_REPO" || exit 1
	if [ "$SQUASH_ACTION" = 'add late.txt' ]; then
		echo late > late.txt
		git add late.txt || exit 1
	else
		git switch master || exit 1
	fi
fi
printf '%s\n' '{"type":"text","part":{"type":"text","text":"feat: squash branch"}}'
`), 0o700))
	t.Setenv("SQUASH_REPO", "")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
