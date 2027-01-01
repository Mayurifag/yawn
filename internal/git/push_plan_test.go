package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newPushTestRepo(t *testing.T) (string, string, *ExecGitClient) {
	t.Helper()
	repo := newTestRepo(t)
	remote := t.TempDir()
	runTestGit(t, remote, "init", "--bare")
	runTestGit(t, repo, "remote", "add", "origin", remote)
	runTestGit(t, repo, "push", "origin", "HEAD:refs/heads/master")
	runTestGit(t, repo, "checkout", "-b", "feature")
	runTestGit(t, repo, "commit", "--allow-empty", "-m", "feature")
	return repo, remote, &ExecGitClient{RepoPath: repo}
}

func TestPushUnpublishedBranchAndSetUpstream(t *testing.T) {
	repo, remote, client := newPushTestRepo(t)
	plan, err := client.PreparePush("git push -u origin HEAD")
	require.NoError(t, err)
	assert.Empty(t, plan.RemoteHead)
	assert.Len(t, plan.LocalCommits, 1)
	assert.Empty(t, plan.RemoteCommits)
	_, err = client.Push(plan, false)
	require.NoError(t, err)
	assert.Equal(t, plan.Head, runTestGit(t, remote, "rev-parse", "refs/heads/feature"))
	assert.Equal(t, "origin", runTestGit(t, repo, "config", "branch.feature.remote"))
	assert.Equal(t, "refs/heads/feature", runTestGit(t, repo, "config", "branch.feature.merge"))
}

func TestPushPreviewUsesAdvertisedTipWithStaleTrackingRef(t *testing.T) {
	repo, remote, client := newPushTestRepo(t)
	runTestGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/master")
	head := runTestGit(t, repo, "rev-parse", "HEAD")
	base := runTestGit(t, repo, "rev-parse", "HEAD^")
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/master", head)

	const command = "git push origin HEAD:master"
	plan, err := client.PreparePush(command)
	require.NoError(t, err)
	require.Equal(t, base, plan.RemoteHead)
	require.Equal(t, []string{runTestGit(t, repo, "log", "-1", "--format=%ad - %an - %s", "--date=short")}, plan.LocalCommits)
	require.Empty(t, plan.RemoteCommits)

	runTestGit(t, repo, "push", remote, "HEAD:refs/heads/master")
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/master", base)
	plan, err = client.PreparePush(command)
	require.NoError(t, err)
	require.Equal(t, head, plan.RemoteHead)
	require.Equal(t, head, plan.Head)
	require.Equal(t, runTestGit(t, repo, "rev-parse", "HEAD^{tree}"), plan.Tree)
	require.Equal(t, "master", plan.Target.DefaultBranch)
	require.Empty(t, plan.LocalCommits)
	require.Empty(t, plan.RemoteCommits)
	require.Equal(t, base, runTestGit(t, repo, "rev-parse", "origin/master"))
}

func TestPushPreviewIncludesMergedCommitsWhenDestinationIsFirstParent(t *testing.T) {
	repo, _, client := newPushTestRepo(t)
	runTestGit(t, repo, "switch", "master")
	runTestGit(t, repo, "merge", "--no-ff", "-m", "merge feature", "feature")

	plan, err := client.PreparePush("git push origin HEAD")
	require.NoError(t, err)
	require.Len(t, plan.LocalCommits, 2)
	require.Empty(t, plan.RemoteCommits)
}

func TestPushPreviewUsesPublishedHistoryDespiteLocalGrafts(t *testing.T) {
	repo, remote, client := newPushTestRepo(t)
	other := runTestGit(t, repo, "commit-tree", "HEAD^{tree}", "-p", "master", "-m", "remote work")
	runTestGit(t, repo, "push", remote, other+":refs/heads/feature")
	runTestGit(t, repo, "replace", "--graft", "HEAD", other)
	head := runTestGit(t, repo, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "info", "grafts"), []byte(head+" "+other+"\n"), 0600))

	plan, err := client.PreparePush("git push origin HEAD")

	require.NoError(t, err)
	require.Len(t, plan.RemoteCommits, 1)
	require.Contains(t, plan.RemoteCommits[0], "remote work")
	integrated, err := client.IsAncestor(other, plan.Head)
	require.NoError(t, err)
	require.False(t, integrated)
}

func TestPushOnlyPublishesTheExactBranch(t *testing.T) {
	repo, remote, client := newPushTestRepo(t)
	runTestGit(t, repo, "switch", "-c", "heads/review")
	runTestGit(t, repo, "tag", "-a", "local", "-m", "not for publication")
	runTestGit(t, repo, "config", "push.followTags", "true")
	plan, err := client.PreparePush("git push origin HEAD")
	require.NoError(t, err)
	_, err = client.Push(plan, false)
	require.NoError(t, err)
	require.Equal(t, "refs/heads/heads/review\nrefs/heads/master", runTestGit(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/tags"))
}

func TestPushPreviewUsesPushURLAndDestination(t *testing.T) {
	repo, fetchRemote, client := newPushTestRepo(t)
	pushRemote := t.TempDir()
	if runtime.GOOS != "windows" {
		pushRemote = filepath.Join(pushRemote, "destination ")
		require.NoError(t, os.Mkdir(pushRemote, 0700))
	}
	runTestGit(t, pushRemote, "init", "--bare")
	base := runTestGit(t, repo, "rev-parse", "master")
	remoteHead := runTestGit(t, repo, "commit-tree", "HEAD^{tree}", "-p", base, "-m", "remote work")
	runTestGit(t, repo, "push", pushRemote, remoteHead+":refs/heads/review")
	runTestGit(t, repo, "remote", "set-url", "--push", "origin", pushRemote)
	refs := runTestGit(t, repo, "show-ref")
	plan, err := client.PreparePush("git push origin HEAD:review")
	require.NoError(t, err)
	assert.Equal(t, pushRemote, plan.Target.URL)
	assert.Equal(t, "review", plan.Target.Branch)
	assert.Equal(t, remoteHead, plan.RemoteHead)
	assert.Len(t, plan.LocalCommits, 1)
	assert.Len(t, plan.RemoteCommits, 1)
	assert.Equal(t, refs, runTestGit(t, repo, "show-ref"), "preview must not update remote-tracking refs")
	_, err = client.Push(plan, true)
	require.NoError(t, err)
	assert.Equal(t, plan.Head, runTestGit(t, pushRemote, "rev-parse", "refs/heads/review"))
	out, err := exec.Command("git", "-C", fetchRemote, "show-ref", "--verify", "refs/heads/review").CombinedOutput()
	require.Error(t, err, string(out))
}

func TestExplicitLeaseRejectsRemoteChangesAfterPreview(t *testing.T) {
	repo, remote, client := newPushTestRepo(t)
	plan, err := client.PreparePush("git push origin HEAD:master")
	require.NoError(t, err)
	newRemoteHead := runTestGit(t, repo, "commit-tree", "HEAD^{tree}", "-p", plan.RemoteHead, "-m", "new remote work")
	runTestGit(t, repo, "push", remote, newRemoteHead+":refs/heads/master")
	// An IDE's background fetch must not change the lease approved by the user.
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/master", newRemoteHead)
	_, err = client.Push(plan, true)
	require.Error(t, err)
	assert.Equal(t, newRemoteHead, runTestGit(t, remote, "rev-parse", "refs/heads/master"))
}

func TestPushPinsPreviewedLocalCommit(t *testing.T) {
	repo, remote, client := newPushTestRepo(t)
	plan, err := client.PreparePush("git push origin HEAD")
	require.NoError(t, err)
	runTestGit(t, repo, "commit", "--allow-empty", "-m", "later local work")
	_, err = client.Push(plan, false)
	require.NoError(t, err)
	assert.Equal(t, plan.Head, runTestGit(t, remote, "rev-parse", "refs/heads/feature"))
	assert.NotEqual(t, plan.Head, runTestGit(t, repo, "rev-parse", "HEAD"))
}

func TestPushPreservesHookRemoteName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX hook")
	}
	repo, remote, client := newPushTestRepo(t)
	hooks := t.TempDir()
	runTestGit(t, repo, "config", "core.hooksPath", hooks)
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\n[ \"$1\" = origin ]\n"), 0o700))
	plan, err := client.PreparePush("git push origin HEAD")
	require.NoError(t, err)

	_, err = client.Push(plan, false)

	require.NoError(t, err)
	assert.Equal(t, plan.Head, runTestGit(t, remote, "rev-parse", "refs/heads/feature"))
}

func TestPushPreservesRemoteReceivePack(t *testing.T) {
	repo, remote, client := newPushTestRepo(t)
	runTestGit(t, repo, "config", "remote.origin.receivepack", "git yawn-receive-pack-does-not-exist")
	plan, err := client.PreparePush("git push origin HEAD")
	require.NoError(t, err)

	_, err = client.Push(plan, false)

	require.ErrorContains(t, err, "yawn-receive-pack-does-not-exist")
	out, err := exec.Command("git", "-C", remote, "show-ref", "--verify", "refs/heads/feature").CombinedOutput()
	require.Error(t, err, string(out))
}

func TestPushRejectsChangedDestinationURL(t *testing.T) {
	repo, _, client := newPushTestRepo(t)
	plan, err := client.PreparePush("git push origin HEAD")
	require.NoError(t, err)
	other := t.TempDir()
	runTestGit(t, other, "init", "--bare")
	runTestGit(t, repo, "remote", "set-url", "--push", "origin", other)

	_, err = client.Push(plan, false)

	require.ErrorContains(t, err, "push URL changed since preview")
	out, err := exec.Command("git", "-C", other, "show-ref").CombinedOutput()
	require.Error(t, err, string(out))
}

func TestPushLinksRenamedBranchPreservesStackedParent(t *testing.T) {
	repo := newTestRepo(t)
	runTestGit(t, repo, "checkout", "-b", "parent-feature")
	runTestGit(t, repo, "commit", "--allow-empty", "-m", "parent work")
	runTestGit(t, repo, "checkout", "-b", "child-feature")

	target := PushTarget{
		Remote: "origin", URL: "git@gitlab.com:owner/repo.git",
		Branch: "review", LocalBranch: "child-feature", DefaultBranch: "master",
	}
	client := &ExecGitClient{RepoPath: repo}
	for _, output := range []string{
		"",
		"remote: https://gitlab.com/owner/repo/-/merge_requests/new?merge_request%5Bsource_branch%5D=review",
		"remote: https://gitlab.com/other/repo/-/merge_requests/12",
		"remote: https://gitlab.com/owner/repo/other/-/merge_requests/12",
	} {
		links := PushLinks(client, target, output)
		assert.Contains(t, links.SuggestPRLink, "merge_request%5Btarget_branch%5D=parent-feature")
		assert.Contains(t, links.SuggestPRLink, "merge_request%5Bsource_branch%5D=review")
	}

	const existing = "https://gitlab.com/owner/repo/-/merge_requests/12"
	assert.Equal(t, existing, PushLinks(client, target, "remote: "+existing).PRLink)
}

func TestPushLinksUsesDestinationDefaultBranch(t *testing.T) {
	repo := newTestRepo(t)
	runTestGit(t, repo, "switch", "-c", "dev")
	client := &ExecGitClient{RepoPath: repo}
	target := PushTarget{
		Remote: "origin", URL: "git@gitlab.com:owner/repo.git",
		LocalBranch: "dev", Branch: "dev", DefaultBranch: "master",
	}
	links := PushLinks(client, target, "")
	require.Contains(t, links.SuggestPRLink, "merge_request%5Bsource_branch%5D=dev")
	require.Contains(t, links.SuggestPRLink, "merge_request%5Btarget_branch%5D=master")
	target.DefaultBranch = "dev"
	require.Empty(t, PushLinks(client, target, "").SuggestPRLink)
}

func TestPushLinksWithoutKnownDefaultBranch(t *testing.T) {
	repo := t.TempDir()
	runTestGit(t, repo, "init")
	client := &ExecGitClient{RepoPath: repo}
	for _, branch := range []string{"main", "master", "dev"} {
		target := PushTarget{Remote: "origin", URL: "git@gitlab.com:owner/repo.git", Branch: branch, LocalBranch: branch}
		require.Empty(t, PushLinks(client, target, "").SuggestPRLink)
	}
}

func TestResolvePushTargetRejectsAmbiguousCommands(t *testing.T) {
	repo, _, client := newPushTestRepo(t)
	for _, command := range []string{
		"git push --all origin", "git push --mirror origin", "git push --delete origin feature",
		"git push origin HEAD other", "git push origin master", "git push --force-with-lease=master:old origin HEAD",
		"git push origin 'HEAD'", "git push origin HEAD:",
	} {
		t.Run(command, func(t *testing.T) {
			_, err := client.ResolvePushTarget(command)
			require.Error(t, err)
		})
	}
	target, err := client.ResolvePushTarget("git push --force origin HEAD:review")
	require.NoError(t, err)
	assert.True(t, target.Force)
	assert.Equal(t, "review", target.Branch)
	runTestGit(t, repo, "remote", "set-url", "--add", "--push", "origin", t.TempDir())
	runTestGit(t, repo, "remote", "set-url", "--add", "--push", "origin", t.TempDir())
	_, err = client.ResolvePushTarget("git push origin HEAD")
	require.ErrorContains(t, err, "exactly one push URL")
}

func TestPushPreviewFailureIsReturned(t *testing.T) {
	repo, _, client := newPushTestRepo(t)
	runTestGit(t, repo, "remote", "set-url", "--push", "origin", t.TempDir()+"/missing")
	_, err := client.PreparePush("git push origin HEAD")
	require.ErrorContains(t, err, "cannot inspect push destination")
}

func TestPushErrorsOmitEmbeddedCredentials(t *testing.T) {
	repo, _, client := newPushTestRepo(t)
	for _, raw := range []string{
		"https://user:dummy@example.invalid/team/repo.git",
		"https://user:dummy%value@example.invalid/team/repo.git",
		"ssh://user:dummy@example.invalid/team/repo.git",
	} {
		runTestGit(t, repo, "remote", "set-url", "--push", "origin", raw)
		for _, remote := range []string{"origin", raw} {
			_, err := client.ResolvePushTarget("git push " + remote + " HEAD")
			require.Error(t, err)
			require.NotContains(t, err.Error(), "dummy")
		}
	}
	runTestGit(t, repo, "remote", "set-url", "--push", "origin", "ssh://git@example.invalid/team/repo.git")
	_, err := client.ResolvePushTarget("git push origin HEAD")
	require.NoError(t, err)
}

func TestGitLabNestedNamespace(t *testing.T) {
	for _, remote := range []string{"git@gitlab.com:group/subgroup/repo.git", "https://gitlab.com/group/subgroup/repo.git"} {
		info, err := ParseRemoteURL(remote)
		require.NoError(t, err)
		assert.Equal(t, "group/subgroup", info.Owner)
		assert.Equal(t, "repo", info.Repo)
		assert.True(t, strings.HasPrefix(GeneratePRURL(info.Host, info.Owner, info.Repo, "feature", ""), "https://gitlab.com/group/subgroup/repo/-/merge_requests/new?"))
	}
}
