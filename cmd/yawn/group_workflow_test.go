package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func testCLI(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake provider uses a shell executable")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "yawn")
	build := exec.Command("go", "build", "-o", binary, ".")
	output, err := build.CombinedOutput()
	require.NoError(t, err, string(output))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("YAWN_MAIN_PROVIDER", "opencode_cli")
	t.Setenv("YAWN_FALLBACK_PROVIDER", "")
	return binary, filepath.Join(dir, "opencode")
}

func TestInterruptedSquashRestoresWork(t *testing.T) {
	binary, fake := testCLI(t)
	require.NoError(t, os.WriteFile(fake, []byte("#!/bin/sh\ncat >/dev/null\nkill -INT \"$PPID\"\nexec sleep 5\n"), 0o700))
	repo, git := newTestRepo(t)
	git("commit", "--allow-empty", "-m", "base")
	git("switch", "-c", "feature")
	path := filepath.Join(repo, "file")
	for _, contents := range []string{"one", "two"} {
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
		git("add", "file")
		git("commit", "-m", contents)
	}
	head := git("rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(path, []byte("staged"), 0o600))
	git("add", "file")
	require.NoError(t, os.WriteFile(path, []byte("unstaged"), 0o600))
	untracked := filepath.Join(repo, "untracked")
	require.NoError(t, os.WriteFile(untracked, []byte("local"), 0o600))

	cmd := exec.Command(binary, "squash", "--base", "main")
	cmd.Dir = repo
	cmd.Stdin = strings.NewReader("s\n")
	out, err := cmd.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "context canceled")
	require.Equal(t, head, git("rev-parse", "HEAD"))
	require.Equal(t, "staged", git("show", ":file"))
	require.Equal(t, "unstaged", stringMustReadFile(t, path))
	require.Equal(t, "local", stringMustReadFile(t, untracked))
	require.Empty(t, git("stash", "list"))
}

func newTestRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	return repo, run
}

func TestGroupingWorkflows(t *testing.T) {
	binary, fake := testCLI(t)
	dir := filepath.Dir(binary)
	script := "#!/bin/sh\ninput=$(cat)\nif [ \"$GROUP_MUTATE\" = 1 ]; then git add a.txt; fi\ncase \"$input\" in\n*'Analyze whether'*) cat \"$GROUP_RESPONSE\" ;;\n*) cat \"$SINGLE_RESPONSE\" ;;\nesac\n"
	require.NoError(t, os.WriteFile(fake, []byte(script), 0o755))
	groupResponse := filepath.Join(dir, "group.json")
	singleResponse := filepath.Join(dir, "single.json")
	writeEvent := func(path, text string) {
		t.Helper()
		event, marshalErr := json.Marshal(map[string]any{"type": "text", "part": map[string]string{"type": "text", "text": text}})
		require.NoError(t, marshalErr)
		require.NoError(t, os.WriteFile(path, append(event, '\n'), 0o600))
	}
	writeEvent(singleResponse, "chore: one commit")
	t.Setenv("YAWN_AUTO_STAGE", "true")
	t.Setenv("YAWN_AUTO_PUSH", "true")
	t.Setenv("YAWN_AUTO_SPLIT", "true")
	t.Setenv("YAWN_WAIT_FOR_SSH_KEYS", "false")
	t.Setenv("GROUP_RESPONSE", groupResponse)
	t.Setenv("SINGLE_RESPONSE", singleResponse)
	const split = `{"groups":[{"message":"feat: a","files":["a.txt"]},{"message":"fix: b","files":["b.txt"]}]}`
	const twoCommits = "fix: b\nfeat: a\ninitial"
	manual := []string{"--auto-split=false"}
	for _, tc := range []struct {
		name        string
		args        []string
		input       string
		response    string
		commits     string
		firstFile   string
		expectError bool
		merge       bool
		detached    bool
		mutate      bool
	}{
		{name: "automatic", response: split, commits: twoCommits, firstFile: "a.txt"},
		{name: "accept", args: manual, input: "a\n", response: split, commits: twoCommits, firstFile: "a.txt"},
		{name: "edit", args: manual, input: "e\n2\n1\nfix: moved\n\na\n", response: split, commits: "fix: b\nfix: moved\ninitial", firstFile: "b.txt"},
		{name: "one commit", args: manual, input: "o\n", response: split, commits: "chore: one commit\ninitial"},
		{name: "cancel", args: manual, input: "c\n", response: split, commits: "initial", expectError: true},
		{name: "invalid coverage", input: "n\n", response: `{"groups":[{"message":"feat: a","files":["a.txt"]}]}`, commits: "initial", expectError: true},
		{name: "single purpose", response: `{"groups":[{"message":"feat: both","files":["a.txt","b.txt"]}]}`, commits: "feat: both\ninitial"},
		{name: "merge in progress", input: "n\n", commits: "initial", expectError: true, merge: true},
		{name: "detached fallback", input: "y\n", commits: "chore: one commit\ninitial", detached: true},
		{name: "index changed during proposal", response: split, commits: "initial", expectError: true, mutate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, runGit := newTestRepo(t)
			require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("base\n"), 0o600))
			runGit("add", "a.txt")
			runGit("commit", "-m", "initial")
			remote := t.TempDir()
			if tc.detached {
				runGit("checkout", "--detach")
			} else {
				runGit("init", "--bare", "-b", "main", remote)
				runGit("remote", "add", "origin", remote)
				require.NoError(t, os.WriteFile(filepath.Join(remote, "hooks", "post-receive"), []byte("#!/bin/sh\necho push >> pushes\n"), 0o755))
			}
			require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("staged\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(repo, "b.txt"), []byte("staged b\n"), 0o600))
			runGit("add", ".")
			require.NoError(t, os.WriteFile(filepath.Join(repo, "a.txt"), []byte("unstaged\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("untracked\n"), 0o600))
			if tc.merge {
				require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "MERGE_HEAD"), []byte(runGit("rev-parse", "HEAD")+"\n"), 0o600))
			}
			writeEvent(groupResponse, tc.response)
			if tc.mutate {
				t.Setenv("GROUP_MUTATE", "1")
			} else {
				t.Setenv("GROUP_MUTATE", "")
			}
			cmd := exec.Command(binary, tc.args...)
			cmd.Dir = repo
			cmd.Stdin = strings.NewReader(tc.input)
			out, runErr := cmd.CombinedOutput()
			require.NotContains(t, string(out), `{"groups":`)
			if tc.merge || tc.detached {
				require.Contains(t, string(out), "Cannot safely split")
				require.Contains(t, string(out), "one normal commit")
			}
			if tc.mutate {
				require.Contains(t, string(out), "staged changes changed")
				require.Equal(t, "unstaged", runGit("show", ":a.txt"))
			}
			if tc.expectError {
				require.Error(t, runErr, string(out))
				require.Empty(t, runGit("-C", remote, "for-each-ref", "refs/heads"))
			} else {
				require.NoError(t, runErr, string(out))
				if !tc.detached {
					require.Equal(t, "push\n", stringMustReadFile(t, filepath.Join(remote, "pushes")))
					require.Equal(t, tc.commits, runGit("-C", remote, "log", "--format=%s"))
				}
			}
			require.Equal(t, tc.commits, runGit("log", "--format=%s"))
			if tc.firstFile != "" {
				require.Equal(t, tc.firstFile, runGit("show", "--format=", "--name-only", "HEAD~1"))
			}
			require.Equal(t, "unstaged", strings.TrimSpace(stringMustReadFile(t, filepath.Join(repo, "a.txt"))))
			require.Contains(t, runGit("status", "--short"), "?? untracked.txt")
			if !tc.expectError {
				require.Empty(t, runGit("diff", "--cached", "--name-only"))
				require.Equal(t, "staged", runGit("show", "HEAD:a.txt"))
				require.Equal(t, "staged b", runGit("show", "HEAD:b.txt"))
			} else {
				require.Contains(t, runGit("diff", "--cached", "--name-only"), "a.txt")
				require.Contains(t, runGit("diff", "--cached", "--name-only"), "b.txt")
			}
		})
	}
}

func stringMustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}
