package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Mayurifag/yawn/internal/config"
	"github.com/Mayurifag/yawn/internal/git"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type pushClient struct {
	git.GitClient
	prepare func(string) (*git.PushPlan, error)
	push    func(*git.PushPlan, bool) (string, error)
}

func (c pushClient) HasRemotes() (bool, error) { return true, nil }

func (c pushClient) PreparePush(command string) (*git.PushPlan, error) {
	return c.prepare(command)
}

func (c pushClient) Push(plan *git.PushPlan, force bool) (string, error) {
	return c.push(plan, force)
}

func TestRunCleanRepositoryDoesNotNeedAPIKey(t *testing.T) {
	a := NewApp(config.Config{}, &git.ExecGitClient{RepoPath: t.TempDir()})
	squashTestGit(t, a, "init")
	require.NoError(t, a.Run(context.Background()))
}

func TestHandleUnpushedCommitsWithoutUpstream(t *testing.T) {
	checked := false
	pushed := false
	a := NewApp(config.Config{AutoPush: true, PushCommand: config.DefaultPushCommand}, pushClient{
		prepare: func(command string) (*git.PushPlan, error) {
			checked = true
			assert.Equal(t, config.DefaultPushCommand, command)
			return &git.PushPlan{Target: git.PushTarget{Remote: "origin", Branch: "feature"}, LocalCommits: []string{"local commit"}}, nil
		},
		push: func(plan *git.PushPlan, force bool) (string, error) {
			pushed = true
			assert.Equal(t, "feature", plan.Target.Branch)
			assert.False(t, force)
			return "", nil
		},
	})

	require.NoError(t, a.handleUnpushedCommits())
	assert.True(t, checked, "unpublished branches must be inspected")
	assert.True(t, pushed)
}

func TestRejectedForcePushDoesNotPromptAgain(t *testing.T) {
	calls := 0
	a := NewApp(config.Config{}, pushClient{
		push: func(*git.PushPlan, bool) (string, error) {
			calls++
			return "", &git.GitError{Command: "git push", Output: "rejected (non-fast-forward)"}
		},
	})

	err := a.doPush(&git.PushPlan{}, true)

	require.ErrorContains(t, err, "non-fast-forward")
	assert.Equal(t, 1, calls)
}

func TestPushRefreshesPreviewWhenAnotherClonePushesFirst(t *testing.T) {
	a, _ := newSquashTestApp(t)
	a.Config.PushCommand = config.DefaultPushCommand
	remote := t.TempDir()
	squashTestGit(t, a, "init", "--bare", "-b", "feature", remote)
	squashTestGit(t, a, "remote", "add", "origin", remote)
	squashTestGit(t, a, "push", "origin", "master:feature")
	plan, err := a.preparePush()
	require.NoError(t, err)
	require.Empty(t, plan.RemoteCommits)

	other := t.TempDir()
	squashTestGit(t, a, "clone", remote, other)
	squashTestGit(t, a, "-C", other, "-c", "user.name=Other", "-c", "user.email=other@example.com", "commit", "--allow-empty", "-m", "remote work")
	squashTestGit(t, a, "-C", other, "push", "origin", "feature")
	remoteTip := squashTestGit(t, a, "-C", other, "rev-parse", "HEAD")

	require.NoError(t, a.confirmAndPush(plan, false, true))
	require.Equal(t, remoteTip, squashTestGit(t, a, "--git-dir="+remote, "rev-parse", "HEAD"))
	require.Equal(t, "remote work", squashTestGit(t, a, "log", "-1", "--format=%s", remoteTip))
}

func TestPreviewFailurePreventsPush(t *testing.T) {
	failure := errors.New("destination cannot be read")
	a := NewApp(config.Config{AutoPush: true}, pushClient{
		prepare: func(string) (*git.PushPlan, error) { return nil, failure },
		push: func(*git.PushPlan, bool) (string, error) {
			t.Fatal("must not push without a successful preview")
			return "", nil
		},
	})
	require.ErrorIs(t, a.pushCommitted(git.StagedSnapshot{}, pushExpectation{}), failure)
}

func TestAutoStageUntrackedChanges(t *testing.T) {
	dir := t.TempDir()
	a := NewApp(config.Config{MainProvider: config.ProviderOpenCodeCLI, AutoStage: true}, &git.ExecGitClient{RepoPath: dir})
	squashTestGit(t, a, "init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("first"), 0600))
	ready, err := a.prepareChanges()
	require.NoError(t, err)
	require.True(t, ready)
	require.Equal(t, "first", squashTestGit(t, a, "show", ":new.txt"))
}

func TestAutoStagePreservesIndexWhenDiffDriverReportsNoChange(t *testing.T) {
	a, _ := newSquashTestApp(t)
	a.Config.AutoStage = true
	dir := a.GitClient.(*git.ExecGitClient).RepoPath
	squashTestGit(t, a, "config", "diff.generated.command", "true")
	squashTestGit(t, a, "config", "diff.generated.trustExitCode", "true")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("one.txt diff=generated\n"), 0600))
	path := filepath.Join(dir, "one.txt")
	require.NoError(t, os.WriteFile(path, []byte("staged"), 0600))
	squashTestGit(t, a, "add", "one.txt")
	require.NoError(t, os.WriteFile(path, []byte("unstaged"), 0600))

	ready, err := a.prepareChanges()
	require.NoError(t, err)
	require.True(t, ready)
	require.Equal(t, "staged", squashTestGit(t, a, "show", ":one.txt"))
	require.Equal(t, "one.txt", squashTestGit(t, a, "diff", "--cached", "--name-only"))
}
