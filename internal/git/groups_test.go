package git

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCommitGroupsPreservesStagedAndUnstagedContent(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, "README.md", "staged change\n")
	writeTestFile(t, repo, "other.txt", "another change\n")
	runTestGit(t, repo, "add", ".")
	writeTestFile(t, repo, "README.md", "unstaged change\n")
	writeTestFile(t, repo, "untracked.txt", "untracked\n")
	c := &ExecGitClient{RepoPath: repo}
	snapshot, err := c.SnapshotStaged()
	require.NoError(t, err)
	groups := []CommitGroup{
		{Message: "docs: change readme", Files: []string{"README.md"}},
		{Message: "feat: add other", Files: []string{"other.txt"}},
	}
	done, err := c.CommitGroups(t.Context(), snapshot, groups)
	require.NoError(t, err)
	require.Equal(t, 2, done.Count)
	require.Equal(t, runTestGit(t, repo, "rev-parse", "HEAD"), done.Head)
	require.Equal(t, "staged change", runTestGit(t, repo, "show", "HEAD~1:README.md"))
	require.Equal(t, "another change", runTestGit(t, repo, "show", "HEAD:other.txt"))
	require.Equal(t, "unstaged change", stringMustRead(t, filepath.Join(repo, "README.md")))
	require.Contains(t, runTestGit(t, repo, "diff", "--name-only"), "README.md")
	require.Contains(t, runTestGit(t, repo, "status", "--short"), "?? untracked.txt")
	require.Empty(t, runTestGit(t, repo, "diff", "--cached", "--name-only"))
}

func stringMustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return strings.TrimSuffix(string(data), "\n")
}

func TestCommitGroupsStopsAfterHookFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable shell hook")
	}
	repo := newTestRepo(t)
	writeTestFile(t, repo, "README.md", "first\n")
	writeTestFile(t, repo, "other.txt", "second\n")
	runTestGit(t, repo, "add", ".")
	hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
	runTestGit(t, repo, "config", "core.hooksPath", filepath.Dir(hook))
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nif git rev-parse --verify HEAD~1 >/dev/null 2>&1; then exit 1; fi\n"), 0o755))
	c := &ExecGitClient{RepoPath: repo}
	snapshot, err := c.SnapshotStaged()
	require.NoError(t, err)
	done, err := c.CommitGroups(t.Context(), snapshot, []CommitGroup{
		{Message: "docs: first", Files: []string{"README.md"}},
		{Message: "feat: second", Files: []string{"other.txt"}},
	})
	require.ErrorContains(t, err, "commit 2 failed")
	require.Equal(t, 1, done.Count)
	require.Equal(t, "docs: first", runTestGit(t, repo, "log", "-1", "--format=%s"))
	require.Equal(t, "other.txt", runTestGit(t, repo, "diff", "--cached", "--name-only"))
	require.Equal(t, "second", runTestGit(t, repo, "show", ":other.txt"))
}

func TestCommitGroupsStopsIfHookChangesReviewedTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable shell hook")
	}
	repo := newTestRepo(t)
	writeTestFile(t, repo, "README.md", "first\n")
	writeTestFile(t, repo, "other.txt", "second\n")
	runTestGit(t, repo, "add", ".")
	writeTestFile(t, repo, "other.txt", "unstaged hook content\n")
	hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
	runTestGit(t, repo, "config", "core.hooksPath", filepath.Dir(hook))
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\ngit add other.txt\n"), 0o755))
	c := &ExecGitClient{RepoPath: repo}
	snapshot, err := c.SnapshotStaged()
	require.NoError(t, err)
	done, err := c.CommitGroups(t.Context(), snapshot, []CommitGroup{
		{Message: "docs: first", Files: []string{"README.md"}},
		{Message: "feat: second", Files: []string{"other.txt"}},
	})
	require.ErrorContains(t, err, "differs from the reviewed group")
	require.Equal(t, 1, done.Count)
	require.Equal(t, "second", runTestGit(t, repo, "show", ":other.txt"))
	require.Equal(t, "unstaged hook content", stringMustRead(t, filepath.Join(repo, "other.txt")))
	require.Equal(t, "unstaged hook content", runTestGit(t, repo, "show", "HEAD:other.txt"))
}

func TestCommitGroupsRejectsInvalidOrChangedIndex(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, "README.md", "one\n")
	writeTestFile(t, repo, "other.txt", "two\n")
	runTestGit(t, repo, "add", ".")
	c := &ExecGitClient{RepoPath: repo}
	snapshot, err := c.SnapshotStaged()
	require.NoError(t, err)
	groups := []CommitGroup{{Message: "one", Files: []string{"README.md"}}}
	_, err = c.CommitGroups(t.Context(), snapshot, groups)
	require.ErrorContains(t, err, "omits")
	groups = append(groups, CommitGroup{Message: "two", Files: []string{"other.txt", "README.md"}})
	_, err = c.CommitGroups(t.Context(), snapshot, groups)
	require.ErrorContains(t, err, "repeated")
	groups[1].Files = []string{"other.txt"}
	writeTestFile(t, repo, "other.txt", "changed after review\n")
	runTestGit(t, repo, "add", "other.txt")
	_, err = c.CommitGroups(t.Context(), snapshot, groups)
	require.ErrorContains(t, err, "staged changes changed")
	require.Equal(t, "initial", runTestGit(t, repo, "log", "-1", "--format=%s"))
}

func TestCommitGroupsRejectsPathsPulledIntoEarlierGroup(t *testing.T) {
	repo := newTestRepo(t)
	runTestGit(t, repo, "rm", "README.md")
	require.NoError(t, os.Mkdir(filepath.Join(repo, "README.md"), 0o755))
	writeTestFile(t, repo, "README.md/index", "docs\n")
	writeTestFile(t, repo, "other.txt", "other\n")
	runTestGit(t, repo, "add", ".")
	c := &ExecGitClient{RepoPath: repo}
	snapshot, err := c.SnapshotStaged()
	require.NoError(t, err)
	done, err := c.CommitGroups(t.Context(), snapshot, []CommitGroup{
		{Message: "docs: remove readme", Files: []string{"README.md"}},
		{Message: "docs: add index and other", Files: []string{"README.md/index", "other.txt"}},
	})
	require.ErrorContains(t, err, "group 1")
	require.Zero(t, done.Count)
	require.Equal(t, "initial", runTestGit(t, repo, "log", "-1", "--format=%s"))
	require.Equal(t, snapshot.Tree, runTestGit(t, repo, "write-tree"))
}

func TestCommitGroupsWithDeletionAndLiteralPath(t *testing.T) {
	repo := newTestRepo(t)
	runTestGit(t, repo, "rm", "README.md")
	writeTestFile(t, repo, ":(glob)*.txt", "literal path\n")
	runTestGit(t, repo, "add", "--", ":(literal):(glob)*.txt")
	c := &ExecGitClient{RepoPath: repo}
	snapshot, err := c.SnapshotStaged()
	require.NoError(t, err)
	done, err := c.CommitGroups(t.Context(), snapshot, []CommitGroup{
		{Message: "docs: remove readme", Files: []string{"README.md"}},
		{Message: "feat: add literal path", Files: []string{":(glob)*.txt"}},
	})
	require.NoError(t, err)
	require.Equal(t, 2, done.Count)
	require.Equal(t, "literal path", runTestGit(t, repo, "show", "HEAD::(glob)*.txt"))
	require.Empty(t, runTestGit(t, repo, "diff", "--cached", "--name-only"))
}

func TestCommitGroupsOnUnbornBranch(t *testing.T) {
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "config", "user.name", "Test")
	runTestGit(t, repo, "config", "user.email", "test@example.com")
	writeTestFile(t, repo, "first", "first\n")
	writeTestFile(t, repo, "second", "second\n")
	runTestGit(t, repo, "add", ".")
	client := &ExecGitClient{RepoPath: repo}
	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	require.Equal(t, "main", snapshot.BranchName())
	done, err := client.CommitGroups(t.Context(), snapshot, []CommitGroup{
		{Message: "first", Files: []string{"first"}},
		{Message: "second", Files: []string{"second"}},
	})
	require.NoError(t, err)
	require.Equal(t, 2, done.Count)
	require.Equal(t, "second\nfirst", runTestGit(t, repo, "log", "--format=%s"))
	require.Equal(t, snapshot.Tree, runTestGit(t, repo, "rev-parse", "HEAD^{tree}"))
}
