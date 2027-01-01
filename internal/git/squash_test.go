package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultBranchCandidatesFallBackToOriginMaster(t *testing.T) {
	repo := newTestRepo(t)
	head := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/master", head)

	client := &ExecGitClient{RepoPath: repo}

	branches, err := client.DefaultBranchCandidates("")

	require.NoError(t, err)
	assert.Equal(t, []string{"master"}, branches)
	runTestGit(t, repo, "branch", "-m", "feature")
	branches, err = client.DefaultBranchCandidates("")
	require.NoError(t, err)
	assert.Equal(t, []string{"master"}, branches)
}

func TestDefaultBranchCandidatesPreferExplicitRemoteHEAD(t *testing.T) {
	repo := newTestRepo(t)
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/release/stable", "HEAD")
	runTestGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/release/stable")

	branches, err := (&ExecGitClient{RepoPath: repo}).DefaultBranchCandidates("")

	require.NoError(t, err)
	assert.Equal(t, []string{"release/stable"}, branches)
}

func TestDefaultBranchCandidatesWithoutRemoteHEAD(t *testing.T) {
	repo := newTestRepo(t)
	runTestGit(t, repo, "branch", "feature")

	branches, err := (&ExecGitClient{RepoPath: repo}).DefaultBranchCandidates("")

	require.NoError(t, err)
	assert.Equal(t, []string{"master"}, branches)
}

func TestExecGitClient_FindBranchBaseUsesOriginMasterMergeBase(t *testing.T) {
	repo := newTestRepo(t)
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/master", base)
	runTestGit(t, repo, "checkout", "-b", "opencode")
	writeTestFile(t, repo, "feature.txt", "feature\n")
	runTestGit(t, repo, "add", "feature.txt")
	runTestGit(t, repo, "commit", "-m", "feature")

	client := &ExecGitClient{RepoPath: repo}

	got, err := client.FindBranchBase("opencode", "HEAD", "")

	require.NoError(t, err)
	assert.Equal(t, base, got)
}

func TestExecGitClient_FindBranchBaseRefUsesClosestBranch(t *testing.T) {
	repo := newTestRepo(t)
	runTestGit(t, repo, "checkout", "-b", "beta")
	writeTestFile(t, repo, "beta.txt", "beta\n")
	runTestGit(t, repo, "add", "beta.txt")
	runTestGit(t, repo, "commit", "-m", "beta")
	runTestGit(t, repo, "update-ref", "refs/remotes/origin/beta", "HEAD")
	runTestGit(t, repo, "checkout", "-b", "opencode")
	writeTestFile(t, repo, "feature.txt", "feature\n")
	runTestGit(t, repo, "add", "feature.txt")
	runTestGit(t, repo, "commit", "-m", "feature")

	client := &ExecGitClient{RepoPath: repo}

	got, err := client.FindBranchBaseRef("opencode")

	require.NoError(t, err)
	assert.Equal(t, "beta", got)
}

func TestExecGitClient_FindBranchBasePreservesAdvancedParent(t *testing.T) {
	for _, source := range []string{"HEAD", "beta"} {
		t.Run(source, func(t *testing.T) {
			repo := newTestRepo(t)
			runTestGit(t, repo, "checkout", "-b", "beta")
			writeTestFile(t, repo, "beta.txt", "beta\n")
			runTestGit(t, repo, "add", ".")
			runTestGit(t, repo, "commit", "-m", "beta")
			base := runTestGit(t, repo, "rev-parse", "HEAD")
			if source == "beta" {
				runTestGit(t, repo, "checkout", "master")
			}
			runTestGit(t, repo, "checkout", "-b", "feature", source)
			for _, name := range []string{"one.txt", "two.txt"} {
				writeTestFile(t, repo, name, name+"\n")
				runTestGit(t, repo, "add", ".")
				runTestGit(t, repo, "commit", "-m", name)
			}
			runTestGit(t, repo, "checkout", "beta")
			writeTestFile(t, repo, "later.txt", "later parent work\n")
			runTestGit(t, repo, "add", ".")
			runTestGit(t, repo, "commit", "-m", "advance beta")
			runTestGit(t, repo, "checkout", "feature")
			client := &ExecGitClient{RepoPath: repo}

			got, err := client.FindBranchBase("feature", "HEAD", "")
			require.NoError(t, err)
			assert.Equal(t, base, got)
			ref, err := client.FindBranchBaseRef("feature")
			require.NoError(t, err)
			assert.Equal(t, "beta", ref)
		})
	}
}

func TestExecGitClient_GetDiffCachedRangeIncludesStagedChanges(t *testing.T) {
	repo := newTestRepo(t)
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "checkout", "-b", "feature")
	writeTestFile(t, repo, "committed.txt", "committed\n")
	runTestGit(t, repo, "add", "committed.txt")
	runTestGit(t, repo, "commit", "-m", "committed")
	writeTestFile(t, repo, "dirty.txt", "dirty\n")
	runTestGit(t, repo, "add", "dirty.txt")

	client := &ExecGitClient{RepoPath: repo}

	diff, err := client.StagedDiff(base)

	require.NoError(t, err)
	assert.Contains(t, diff.Text, "committed.txt")
	assert.Contains(t, diff.Text, "dirty.txt")
}

func TestCommittedDiffUsesLocalRulesButExcludesLocalChanges(t *testing.T) {
	repo := newTestRepo(t)
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	writeTestFile(t, repo, "public.txt", "committed text\n")
	writeTestFile(t, repo, "one.txt", "private one\n")
	writeTestFile(t, repo, "two.txt", "private two\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "branch changes")
	head := runTestGit(t, repo, "rev-parse", "HEAD")
	writeTestFile(t, repo, ".gitattributes", "one.txt yawn=skip\n")
	writeTestFile(t, repo, "public.txt", "local edit\n")
	runTestGit(t, repo, "add", ".")
	writeTestFile(t, repo, ".gitattributes", "two.txt yawn=skip\n")

	diff, err := (&ExecGitClient{RepoPath: repo}).CommittedDiff(base, head)

	require.NoError(t, err)
	require.Contains(t, diff.Text, "+committed text")
	require.Contains(t, diff.Text, "one.txt: skipped")
	require.Contains(t, diff.Text, "two.txt: skipped")
	require.NotContains(t, diff.Text, "private")
	require.NotContains(t, diff.Text, "local edit")
	require.NotContains(t, diff.Text, ".gitattributes")
}

func TestSquashDiffIgnoresReplacedTip(t *testing.T) {
	repo, base, client := newSquashRepo(t)
	head := runTestGit(t, repo, "rev-parse", "HEAD")
	tree := runTestGit(t, repo, "rev-parse", "HEAD^{tree}")
	runTestGit(t, repo, "replace", "HEAD", "HEAD^")
	require.Equal(t, "first", runTestGit(t, repo, "show", "HEAD:README.md"))

	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	require.Empty(t, snapshot.Paths)
	require.Equal(t, tree, snapshot.Tree)
	staged, err := client.HasStagedChanges()
	require.NoError(t, err)
	require.False(t, staged)
	diff, err := client.CommittedDiff(base, head)
	require.NoError(t, err)
	require.Contains(t, diff.Text, "+second")
	require.NotContains(t, diff.Text, "+first")

	result, err := client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashCommitted)
	require.NoError(t, err)
	require.Equal(t, tree, result.Tree)
	require.Equal(t, "second", runTestGit(t, repo, "show", "HEAD:README.md"))
	require.Equal(t, base, runTestGit(t, repo, "rev-parse", "HEAD^"))
}

func TestDiffUsesOriginalBlobsAndHistoricalRedaction(t *testing.T) {
	repo := newTestRepo(t)
	client := &ExecGitClient{RepoPath: repo}
	writeTestFile(t, repo, ".gitattributes", "private.txt yawn=skip\n")
	writeTestFile(t, repo, "private.txt", "private original\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "protected base")
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "rm", ".gitattributes")
	writeTestFile(t, repo, "private.txt", "private change\n")
	writeTestFile(t, repo, "public.txt", "actual content\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "replace", "HEAD:.gitattributes", "HEAD:README.md")
	runTestGit(t, repo, "replace", ":public.txt", "HEAD:README.md")

	staged, err := client.StagedDiff("")
	require.NoError(t, err)
	require.Contains(t, staged.Text, "private.txt: skipped")
	require.NotContains(t, staged.Text, "private original")
	require.NotContains(t, staged.Text, "private change")
	require.Contains(t, staged.Text, "+actual content")
	runTestGit(t, repo, "commit", "-m", "remove rule and edit files")
	committed, err := client.CommittedDiff(base, runTestGit(t, repo, "rev-parse", "HEAD"))
	require.NoError(t, err)
	require.Equal(t, staged, committed)
}

func TestExecGitClient_AmendCommitUsesMessage(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, "feature.txt", "feature\n")
	runTestGit(t, repo, "add", "feature.txt")
	runTestGit(t, repo, "commit", "-m", "old message")

	client := &ExecGitClient{RepoPath: repo}

	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	parent := runTestGit(t, repo, "rev-parse", "HEAD^")
	runTestGit(t, repo, "config", "user.name", "Amending User")
	result, err := client.SquashCommits(t.Context(), snapshot, parent, "feat: generated title\n\nGenerated body", AmendStaged)

	require.NoError(t, err)
	require.Equal(t, result.Head, runTestGit(t, repo, "rev-parse", "HEAD"))
	require.Equal(t, parent, runTestGit(t, repo, "rev-parse", "HEAD^"))
	require.Equal(t, "Test User", runTestGit(t, repo, "log", "-1", "--format=%an"))
	assert.Equal(t, "feat: generated title\n\nGenerated body", runTestGit(t, repo, "log", "-1", "--format=%B"))
}

func TestExecGitClient_GetDiffUsesLiteralPathspecs(t *testing.T) {
	repo := newTestRepo(t)
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	writeTestFile(t, repo, ".gitattributes", "a.txt yawn=skip\n")
	writeTestFile(t, repo, "[ab].txt", "public content\n")
	writeTestFile(t, repo, "a.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	client := &ExecGitClient{RepoPath: repo}

	check := func(diff Diff, err error) {
		t.Helper()
		require.NoError(t, err)
		assert.Contains(t, diff.Text, "+public content")
		assert.Contains(t, diff.Text, "a.txt: skipped")
		assert.NotContains(t, diff.Text, "synthetic private content")
	}
	check(client.StagedDiff(""))
	runTestGit(t, repo, "commit", "-m", "add files")
	check(client.StagedDiff(base))
}

func TestExecGitClient_DiffErrorsAreNotContent(t *testing.T) {
	client := &ExecGitClient{RepoPath: t.TempDir()}
	diff, err := client.StagedDiff("")
	require.Error(t, err)
	assert.Empty(t, diff)
}

func TestExecGitClient_GetDiffUsesStagedRedactionRules(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "private.txt yawn=skip\n")
	writeTestFile(t, repo, "private.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	// An unstaged edit must not remove the index's redaction rule.
	writeTestFile(t, repo, ".gitattributes", "")
	client := &ExecGitClient{RepoPath: repo}
	t.Setenv("GIT_TRACE", "1")

	diff, err := client.StagedDiff("")

	require.NoError(t, err)
	assert.Contains(t, diff.Text, "private.txt: skipped")
	assert.NotContains(t, diff.Text, "synthetic private content")
}

func TestExecGitClient_GetDiffUsesHistoricalRedactionRules(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "private.txt yawn=skip\n")
	writeTestFile(t, repo, "private.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "private file")
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "rm", ".gitattributes", "private.txt")
	client := &ExecGitClient{RepoPath: repo}
	check := func(diff Diff, err error) {
		t.Helper()
		require.NoError(t, err)
		assert.Contains(t, diff.Text, "private.txt: skipped")
		assert.NotContains(t, diff.Text, "synthetic private content")
	}
	check(client.StagedDiff(""))
	runTestGit(t, repo, "commit", "-m", "delete private file")
	check(client.StagedDiff(base))
}

func TestExecGitClient_RedactedFileBecomingDirectory(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "data yawn=skip\n")
	writeTestFile(t, repo, "data", "synthetic private file\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "private file")
	runTestGit(t, repo, "rm", "data")
	require.NoError(t, os.Mkdir(filepath.Join(repo, "data"), 0o755))
	writeTestFile(t, repo, "data/child.txt", "content inside private boundary\n")
	runTestGit(t, repo, "add", ".")
	diff, err := (&ExecGitClient{RepoPath: repo}).StagedDiff("")
	require.NoError(t, err)
	assert.Contains(t, diff.Text, "data/child.txt: skipped")
	assert.NotContains(t, diff.Text, "synthetic private file")
	assert.NotContains(t, diff.Text, "content inside private boundary")
}

func TestExecGitClient_GetDiffRedactsLeadingWhitespacePaths(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "*.txt filter=git-crypt\n\\!ignored yawn=skip\n")
	writeTestFile(t, repo, " private.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")

	diff, err := (&ExecGitClient{RepoPath: repo}).StagedDiff("")

	require.NoError(t, err)
	assert.Contains(t, diff.Text, " private.txt: git-crypt")
	assert.NotContains(t, diff.Text, "synthetic private content")
}

func TestExecGitClient_ChecksWorkingAndConfiguredAttributes(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "archived.txt yawn=skip\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "archive rules")
	runTestGit(t, repo, "rm", ".gitattributes")
	runTestGit(t, repo, "commit", "-m", "remove rules")
	writeTestFile(t, repo, "archived.txt", "synthetic private content\n")
	writeTestFile(t, repo, "local.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	writeTestFile(t, repo, ".gitattributes", "local.txt yawn=skip\n")
	runTestGit(t, repo, "config", "attr.tree", "HEAD~")
	check := func() {
		t.Helper()
		diff, err := (&ExecGitClient{RepoPath: repo}).StagedDiff("")
		require.NoError(t, err)
		assert.Contains(t, diff.Text, "archived.txt: skipped")
		assert.Contains(t, diff.Text, "local.txt: skipped")
		assert.NotContains(t, diff.Text, "synthetic private content")
	}
	check()
	t.Setenv("GIT_ATTR_SOURCE", "HEAD~")
	check()
}

func TestExecGitClient_RejectsIgnoredRedactionRules(t *testing.T) {
	for _, rule := range []string{"private.txt yawn=skip # local", "!private.txt yawn=skip"} {
		t.Run(rule, func(t *testing.T) {
			repo := newTestRepo(t)
			writeTestFile(t, repo, "private.txt", "synthetic private content\n")
			writeTestFile(t, repo, "!private.txt", "synthetic private content\n")
			runTestGit(t, repo, "add", ".")
			writeTestFile(t, repo, ".gitattributes", rule+"\n")
			t.Setenv("GIT_TRACE", "1")

			diff, err := (&ExecGitClient{RepoPath: repo}).StagedDiff("")

			require.ErrorContains(t, err, "attributes")
			assert.Empty(t, diff)
		})
	}
}

func TestExecGitClient_RejectsBinaryAttributes(t *testing.T) {
	repo := newTestRepo(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "data", "nested"), 0o755))
	writeTestFile(t, repo, "data/nested/private.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	client := &ExecGitClient{RepoPath: repo}
	check := func(base string) {
		t.Helper()
		diff, err := client.StagedDiff(base)
		require.ErrorContains(t, err, "attributes")
		assert.Empty(t, diff)
	}

	writeTestFile(t, repo, "data/.gitattributes", "\x00private.txt yawn=skip\n")
	check("")
	runTestGit(t, repo, "add", "data/.gitattributes")
	writeTestFile(t, repo, "data/.gitattributes", "")
	check("")
	runTestGit(t, repo, "commit", "-m", "add files")
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "rm", "-rf", "data")
	check("")
	runTestGit(t, repo, "commit", "-m", "remove files")
	check(base)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "data", "nested"), 0o755))
	writeTestFile(t, repo, "data/nested/private.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "config", "attr.tree", base)
	check("")
}

func TestExecGitClient_RejectsMissingAttributesBlob(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "private.txt yawn=skip\n")
	runTestGit(t, repo, "add", ".")
	runTestGit(t, repo, "commit", "-m", "add rules")
	oid := runTestGit(t, repo, "rev-parse", "HEAD:.gitattributes")
	writeTestFile(t, repo, "private.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	require.NoError(t, os.Remove(filepath.Join(repo, ".gitattributes")))
	require.NoError(t, os.Remove(filepath.Join(repo, ".git", "objects", oid[:2], oid[2:])))

	diff, err := (&ExecGitClient{RepoPath: repo}).StagedDiff("")

	require.ErrorContains(t, err, "attributes")
	assert.Empty(t, diff)
}

func TestExecGitClient_GetDiffDoesNotRunTextconv(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "public.txt diff=custom\n")
	writeTestFile(t, repo, "public.txt", "public\n")
	runTestGit(t, repo, "config", "diff.custom.textconv", "echo synthetic-private-content")
	runTestGit(t, repo, "add", ".")
	client := &ExecGitClient{RepoPath: repo}

	diff, err := client.StagedDiff("")

	require.NoError(t, err)
	assert.Contains(t, diff.Text, "+public")
	assert.NotContains(t, diff.Text, "synthetic-private-content")
}

func TestStagedSubmoduleNeverExpandsPrivateContents(t *testing.T) {
	repo := newTestRepo(t)
	nested := filepath.Join(repo, "nested")
	runTestGit(t, repo, "clone", "--local", newTestRepo(t), nested)
	runTestGit(t, nested, "config", "user.email", "test@example.com")
	runTestGit(t, nested, "config", "user.name", "Test")
	runTestGit(t, repo, "add", "nested")
	runTestGit(t, repo, "commit", "-m", "track nested repository")
	writeTestFile(t, nested, ".gitattributes", "private.txt yawn=skip\n")
	writeTestFile(t, nested, "private.txt", "synthetic private content\n")
	runTestGit(t, nested, "add", ".")
	runTestGit(t, nested, "commit", "-m", "change")
	runTestGit(t, repo, "add", "nested")
	runTestGit(t, repo, "config", "diff.submodule", "diff")
	client := &ExecGitClient{RepoPath: repo}
	diff, err := client.StagedDiff("")
	require.NoError(t, err)
	require.NotContains(t, diff.Text, "synthetic private content")
	require.Contains(t, diff.Text, "Subproject commit")
	runTestGit(t, repo, "config", "diff.ignoreSubmodules", "all")
	staged, err := client.HasStagedChanges()
	require.NoError(t, err)
	require.True(t, staged)
}

func TestNamedGitCryptKeyRedactsPlaintext(t *testing.T) {
	repo := newTestRepo(t)
	writeTestFile(t, repo, ".gitattributes", "vault.txt filter=git-crypt-team diff=git-crypt-team\n")
	writeTestFile(t, repo, "vault.txt", "synthetic private content\n")
	runTestGit(t, repo, "add", ".")
	diff, err := (&ExecGitClient{RepoPath: repo}).StagedDiff("")
	require.NoError(t, err)
	require.Contains(t, diff.Text, "vault.txt: git-crypt")
	require.NotContains(t, diff.Text, "synthetic private content")
}

func TestExecGitClient_GetDiffRedactsDirectoryTransitions(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		name := "file-to-directory"
		if reverse {
			name = "directory-to-file"
		}
		t.Run(name, func(t *testing.T) {
			repo := newTestRepo(t)
			writeTestFile(t, repo, ".gitattributes", "data/private.txt yawn=skip\n")
			writeFile := func() {
				writeTestFile(t, repo, "data", "public file content\n")
			}
			writeDirectory := func() {
				require.NoError(t, os.Mkdir(filepath.Join(repo, "data"), 0o755))
				writeTestFile(t, repo, "data/private.txt", "synthetic private content\n")
				writeTestFile(t, repo, "data/public.txt", "public directory content\n")
			}
			before, after := writeFile, writeDirectory
			if reverse {
				before, after = after, before
			}
			before()
			runTestGit(t, repo, "add", ".")
			runTestGit(t, repo, "commit", "-m", "before transition")
			base := runTestGit(t, repo, "rev-parse", "HEAD")
			runTestGit(t, repo, "rm", "-r", "data")
			after()
			runTestGit(t, repo, "add", ".")
			client := &ExecGitClient{RepoPath: repo}
			check := func(diff Diff, err error) {
				t.Helper()
				require.NoError(t, err)
				assert.Contains(t, diff.Text, "public file content")
				assert.Contains(t, diff.Text, "public directory content")
				assert.Contains(t, diff.Text, "data/private.txt: skipped")
				assert.NotContains(t, diff.Text, "synthetic private content")
			}

			check(client.StagedDiff(""))
			runTestGit(t, repo, "commit", "-m", "after transition")
			check(client.StagedDiff(base))
		})
	}
}

func TestExecGitClient_FindBranchBaseIgnoresNonAncestorBranches(t *testing.T) {
	for _, kind := range []string{"backup", "descendant", "sibling", "ancestor"} {
		t.Run(kind, func(t *testing.T) {
			repo := newTestRepo(t)
			base := runTestGit(t, repo, "rev-parse", "HEAD")
			runTestGit(t, repo, "checkout", "-b", "feature")
			for _, name := range []string{"one.txt", "two.txt"} {
				writeTestFile(t, repo, name, name+"\n")
				runTestGit(t, repo, "add", name)
				runTestGit(t, repo, "commit", "-m", name)
			}
			start := "HEAD"
			if kind == "sibling" || kind == "ancestor" {
				start = "HEAD~1"
			}
			runTestGit(t, repo, "checkout", "-b", "other", start)
			if kind != "backup" && kind != "ancestor" {
				writeTestFile(t, repo, "other.txt", "other\n")
				runTestGit(t, repo, "add", "other.txt")
				runTestGit(t, repo, "commit", "-m", "other")
			}
			runTestGit(t, repo, "checkout", "feature")
			client := &ExecGitClient{RepoPath: repo}

			got, err := client.FindBranchBase("feature", "HEAD", "")
			require.NoError(t, err)
			assert.Equal(t, base, got)
			ref, err := client.FindBranchBaseRef("feature")
			require.NoError(t, err)
			assert.Equal(t, "master", ref)
		})
	}
}

func TestExecGitClient_ExplicitBaseWithoutCreationReflog(t *testing.T) {
	repo := newTestRepo(t)
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "checkout", "-b", "feature")
	runTestGit(t, repo, "commit", "--allow-empty", "-m", "feature")
	runTestGit(t, repo, "reflog", "expire", "--expire=now", "--all")
	client := &ExecGitClient{RepoPath: repo}
	_, err := client.FindBranchBase("feature", "HEAD", "")
	require.ErrorContains(t, err, "--base")
	got, err := client.FindBranchBase("feature", "HEAD", "master")
	require.NoError(t, err)
	assert.Equal(t, base, got)
}

func newSquashRepo(t *testing.T) (string, string, *ExecGitClient) {
	t.Helper()
	repo := newTestRepo(t)
	base := runTestGit(t, repo, "rev-parse", "HEAD")
	runTestGit(t, repo, "switch", "-c", "feature")
	for _, line := range []string{"first", "second"} {
		writeTestFile(t, repo, "README.md", line+"\n")
		runTestGit(t, repo, "commit", "-am", line)
	}
	return repo, base, &ExecGitClient{RepoPath: repo}
}

func TestSquashKeepsUntrackedFilesAndOtherWorktreeStashes(t *testing.T) {
	repo, base, client := newSquashRepo(t)
	writeTestFile(t, repo, "README.md", "unrelated old work\n")
	runTestGit(t, repo, "stash", "push", "-m", "old work")
	oldStash := runTestGit(t, repo, "rev-parse", "refs/stash")
	writeTestFile(t, repo, "untracked.txt", "new work\n")
	side := filepath.Join(t.TempDir(), "other")
	runTestGit(t, repo, "worktree", "add", "--detach", side, "HEAD")
	writeTestFile(t, side, "README.md", "other writer\n")
	t.Setenv("YAWN_TEST_SIDE", filepath.ToSlash(side))
	t.Setenv("YAWN_TEST_REPO", filepath.ToSlash(repo))
	setSquashHook(t, repo, `test -f "$YAWN_TEST_REPO/untracked.txt" || exit 1
test ! -e untracked.txt || exit 1
git -C "$YAWN_TEST_SIDE" stash push -m concurrent`)
	before := runTestGit(t, repo, "worktree", "list", "--porcelain")
	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	result, err := client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashCommitted)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(before, snapshot.Head, result.Head, 1), runTestGit(t, repo, "worktree", "list", "--porcelain"))
	require.Equal(t, snapshot.Head, runTestGit(t, repo, "rev-parse", "feature@{1}"))
	require.Equal(t, base, runTestGit(t, repo, "rev-parse", "HEAD^"))
	require.Equal(t, "new work", stringMustRead(t, filepath.Join(repo, "untracked.txt")))
	require.Equal(t, "other writer", runTestGit(t, repo, "show", "refs/stash:README.md"))
	require.Equal(t, oldStash, runTestGit(t, repo, "rev-parse", "stash@{1}"))
	require.Len(t, strings.Split(runTestGit(t, repo, "stash", "list"), "\n"), 2)
	assert.Empty(t, runTestGit(t, repo, "diff"))
}

func setSquashHook(t *testing.T, repo, script string) {
	t.Helper()
	hooks := t.TempDir()
	runTestGit(t, repo, "config", "core.hooksPath", filepath.ToSlash(hooks))
	hook := "#!/bin/sh\nset -e\nunset GIT_DIR GIT_INDEX_FILE GIT_WORK_TREE GIT_COMMON_DIR GIT_PREFIX\n" + script + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(hook), 0o700))
}

func TestCleanSquashPreservesExistingStash(t *testing.T) {
	repo, base, client := newSquashRepo(t)
	writeTestFile(t, repo, "README.md", "old work\n")
	runTestGit(t, repo, "stash", "push", "-m", "old work")
	oldStash := runTestGit(t, repo, "rev-parse", "refs/stash")
	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	_, err = client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashStaged)
	require.NoError(t, err)
	assert.Equal(t, oldStash, runTestGit(t, repo, "rev-parse", "refs/stash"))
	assert.Empty(t, runTestGit(t, repo, "status", "--porcelain"))
}

func TestSquashHonorsBranchSigningPolicy(t *testing.T) {
	repo, base, client := newSquashRepo(t)
	dir := t.TempDir()
	signer := filepath.Join(dir, "test-signer")
	log := filepath.Join(dir, "called")
	t.Setenv("YAWN_TEST_SIGN_LOG", filepath.ToSlash(log))
	require.NoError(t, os.WriteFile(signer, []byte("#!/bin/sh\necho called > \"$YAWN_TEST_SIGN_LOG\"\nexit 1\n"), 0o700))
	runTestGit(t, repo, "config", "gpg.program", filepath.ToSlash(signer))
	policy := filepath.Join(dir, "policy")
	runTestGit(t, repo, "config", "--file", policy, "commit.gpgSign", "true")
	runTestGit(t, repo, "config", "includeIf.onbranch:feature.path", filepath.ToSlash(policy))
	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)

	_, err = client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashStaged)

	require.ErrorContains(t, err, "failed to commit")
	require.FileExists(t, log)
	require.Equal(t, snapshot.Head, runTestGit(t, repo, "rev-parse", "HEAD"))
	require.Equal(t, snapshot.Tree, runTestGit(t, repo, "write-tree"))
	require.NotContains(t, runTestGit(t, repo, "worktree", "list"), "yawn-squash-")
}

func TestSquashRejectsHookChangingTheTree(t *testing.T) {
	repo, base, client := newSquashRepo(t)
	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	hooks := t.TempDir()
	runTestGit(t, repo, "config", "core.hooksPath", filepath.ToSlash(hooks))
	hook := "#!/bin/sh\necho changed > README.md\ngit add README.md\n"
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(hook), 0o700))

	_, err = client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashStaged)

	require.ErrorContains(t, err, "differs from the reviewed tree")
	require.Equal(t, snapshot.Head, runTestGit(t, repo, "rev-parse", "HEAD"))
	require.Equal(t, snapshot.Tree, runTestGit(t, repo, "write-tree"))
	require.Equal(t, "second", stringMustRead(t, filepath.Join(repo, "README.md")))
	require.NotContains(t, runTestGit(t, repo, "worktree", "list"), "yawn-squash-")
}

func TestSquashRejectsConcurrentStagingAndPreservesIndex(t *testing.T) {
	repo, base, client := newSquashRepo(t)
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T10:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T10:00:00Z")
	writeTestFile(t, repo, "README.md", "staged work\n")
	runTestGit(t, repo, "add", "README.md")
	writeTestFile(t, repo, "README.md", "unstaged work\n")
	runTestGit(t, repo, "stash", "push", "--include-untracked")
	old := runTestGit(t, repo, "rev-parse", "refs/stash")
	runTestGit(t, repo, "stash", "apply", "--index")
	staged := runTestGit(t, repo, "diff", "--cached")
	unstaged := runTestGit(t, repo, "diff")
	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	t.Setenv("YAWN_TEST_REPO", filepath.ToSlash(repo))
	setSquashHook(t, repo, `cd "$YAWN_TEST_REPO"
echo "added while waiting" > late.txt
git add late.txt`)
	_, err = client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashCommitted)
	require.ErrorContains(t, err, "staged changes changed")
	require.Equal(t, snapshot.Head, runTestGit(t, repo, "rev-parse", "HEAD"))
	require.Equal(t, "added while waiting", runTestGit(t, repo, "show", ":late.txt"))
	require.Equal(t, old, runTestGit(t, repo, "rev-parse", "refs/stash"))
	require.Equal(t, staged, runTestGit(t, repo, "diff", "--cached", "--", "README.md"))
	require.Equal(t, unstaged, runTestGit(t, repo, "diff"))
	runTestGit(t, repo, "rm", "-f", "late.txt")
	runTestGit(t, repo, "config", "--unset", "core.hooksPath")
	_, err = client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashCommitted)
	require.NoError(t, err)
	assert.Equal(t, staged, runTestGit(t, repo, "diff", "--cached"))
	assert.Equal(t, unstaged, runTestGit(t, repo, "diff"))
	assert.Equal(t, old, runTestGit(t, repo, "stash", "list", "--format=%H"))
}

func TestStageSquashPreservesAnotherWritersStagedVersion(t *testing.T) {
	repo, base, client := newSquashRepo(t)
	writeTestFile(t, repo, "README.md", "staged\n")
	runTestGit(t, repo, "add", "README.md")
	writeTestFile(t, repo, "README.md", "working copy\n")
	writeTestFile(t, repo, "new.txt", "untracked\n")
	snapshot, err := client.SnapshotStaged()
	require.NoError(t, err)
	t.Setenv("YAWN_TEST_REPO", filepath.ToSlash(repo))
	writeTestFile(t, repo, ".git/info/attributes", "new.txt filter=writer\n")
	runTestGit(t, repo, "config", "filter.writer.required", "true")
	runTestGit(t, repo, "config", "filter.writer.clean", `unset GIT_INDEX_FILE
cd "$YAWN_TEST_REPO" || exit 1
blob=$(echo competing | git hash-object -w --stdin) || exit 1
git update-index --cacheinfo "100644,$blob,README.md" || exit 1
cat`)

	_, err = client.StageSquash(snapshot)

	require.ErrorContains(t, err, "staged changes changed")
	require.Equal(t, "competing", runTestGit(t, repo, "show", ":README.md"))
	require.Equal(t, "working copy", stringMustRead(t, filepath.Join(repo, "README.md")))
	require.Equal(t, "untracked", stringMustRead(t, filepath.Join(repo, "new.txt")))
	require.Equal(t, "README.md", runTestGit(t, repo, "diff", "--cached", "--name-only"))
	require.Equal(t, snapshot.Head, runTestGit(t, repo, "rev-parse", "HEAD"))

	runTestGit(t, repo, "config", "filter.writer.clean", "cat")
	snapshot, err = client.SnapshotStaged()
	require.NoError(t, err)
	next, err := client.StageSquash(snapshot)
	require.NoError(t, err)
	require.Equal(t, "working copy", runTestGit(t, repo, "show", ":README.md"))
	require.Equal(t, "untracked", runTestGit(t, repo, "show", ":new.txt"))
	runTestGit(t, repo, "config", "filter.writer.smudge", "false")
	_, err = client.SquashCommits(t.Context(), next, base, "squashed", SquashStaged)
	require.ErrorContains(t, err, "preparing reviewed squash tree")
	require.Equal(t, snapshot.Head, runTestGit(t, repo, "rev-parse", "HEAD"))
	require.Equal(t, next.Tree, runTestGit(t, repo, "write-tree"))
	require.NotContains(t, runTestGit(t, repo, "worktree", "list"), "yawn-squash-")
	runTestGit(t, repo, "config", "filter.writer.smudge", "cat")
	result, err := client.SquashCommits(t.Context(), next, base, "squashed", SquashStaged)
	require.NoError(t, err)
	require.Equal(t, next.Tree, result.Tree)
	require.Equal(t, next.Tree, runTestGit(t, repo, "rev-parse", "HEAD^{tree}"))
	require.Empty(t, runTestGit(t, repo, "status", "--porcelain"))
}

func TestSquashDoesNotReplaceConcurrentHistory(t *testing.T) {
	for _, change := range []string{"advance", "switch"} {
		t.Run(change, func(t *testing.T) {
			repo, base, client := newSquashRepo(t)
			snapshot, err := client.SnapshotStaged()
			require.NoError(t, err)
			runTestGit(t, repo, "branch", "twin")
			t.Setenv("YAWN_TEST_REPO", filepath.ToSlash(repo))
			expected := snapshot.Head
			branch := "feature"
			if change == "advance" {
				expected = runTestGit(t, repo, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "other writer")
				setSquashHook(t, repo, `git -C "$YAWN_TEST_REPO" update-ref refs/heads/feature `+expected+" "+snapshot.Head)
			} else {
				branch = "twin"
				setSquashHook(t, repo, `git -C "$YAWN_TEST_REPO" switch twin`)
			}
			_, err = client.SquashCommits(t.Context(), snapshot, base, "squashed", SquashStaged)
			require.Error(t, err)
			require.Equal(t, branch, runTestGit(t, repo, "branch", "--show-current"))
			require.Equal(t, expected, runTestGit(t, repo, "rev-parse", "feature"))
			require.Equal(t, snapshot.Head, runTestGit(t, repo, "rev-parse", "twin"))
			require.Equal(t, snapshot.Tree, runTestGit(t, repo, "write-tree"))
			require.Equal(t, "second", stringMustRead(t, filepath.Join(repo, "README.md")))
			require.Empty(t, runTestGit(t, repo, "stash", "list"))
			require.NotContains(t, runTestGit(t, repo, "worktree", "list"), "yawn-squash-")
		})
	}
}

func newTestRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	runTestGit(t, repo, "init", "-b", "master")
	runTestGit(t, repo, "config", "user.email", "test@example.com")
	runTestGit(t, repo, "config", "user.name", "Test User")
	writeTestFile(t, repo, "README.md", "test\n")
	runTestGit(t, repo, "add", "README.md")
	runTestGit(t, repo, "commit", "-m", "initial")
	return repo
}

func writeTestFile(t *testing.T, repo, name, contents string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(contents), 0o644))
}

func runTestGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, strings.TrimSpace(string(output)))
	return strings.TrimSpace(string(output))
}
