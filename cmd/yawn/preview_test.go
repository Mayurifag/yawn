package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreviewSkipsConfigSymlinkTargets(t *testing.T) {
	binary, _ := testCLI(t)
	repo, git := newTestRepo(t)
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	require.NoError(t, os.Symlink(repo, filepath.Join(home, "yawn")))
	require.NoError(t, os.Symlink("project.toml", filepath.Join(repo, ".yawn.toml")))
	for _, file := range []string{"config.toml", "project.toml"} {
		require.NoError(t, os.WriteFile(filepath.Join(repo, file), []byte("[providers.gemini]\napi_key = \"synthetic-key\"\n"), 0600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(repo, "public.toml"), []byte("public = true\n"), 0600))
	git("add", ".")

	cmd := exec.Command(binary, "preview")
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	require.Contains(t, string(out), "config.toml: skipped")
	require.Contains(t, string(out), "project.toml: skipped")
	require.Contains(t, string(out), "+public = true")
	require.NotContains(t, string(out), "synthetic-key")
}

func TestPreviewStagedInputWithoutChangingRepository(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	repo := filepath.Join(home, "yawn")
	require.NoError(t, os.Mkdir(repo, 0700))
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}
	run("init")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "config.toml"), []byte("[providers.gemini]\napi_key = \"synthetic-root-key\"\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".yawn.toml"), []byte("[providers.gemini]\napi_key = \"synthetic-project-key\"\n"), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(repo, "Yawn"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "Yawn", "Config.toml"), []byte("[providers.gemini]\napi_key = \"synthetic-user-key\"\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "Yawn", ".YAWN.TOML"), []byte("[providers.gemini]\napi_key = \"synthetic-nested-key\"\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "bun.lock"), []byte("private lockfile contents\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "large.txt"), []byte(strings.Repeat("data\n", 30000)), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "normal.txt"), []byte("staged content\n"), 0600))
	run("add", ".")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "normal.txt"), []byte("unstaged content\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("untracked content\n"), 0600))
	before := run("status", "--porcelain=v1")
	beforeIndex := run("diff", "--cached", "--binary")
	t.Setenv("YAWN_PROMPT", "preview test prompt")
	t.Chdir(repo)

	output, err := os.CreateTemp(t.TempDir(), "preview")
	require.NoError(t, err)
	original := os.Stdout
	os.Stdout = output
	err = previewCmd.RunE(previewCmd, nil)
	os.Stdout = original
	require.NoError(t, err)
	require.NoError(t, output.Close())
	result, err := os.ReadFile(output.Name())
	require.NoError(t, err)
	text := string(result)
	require.Contains(t, text, "preview test prompt")
	require.Contains(t, text, "Analyze whether the staged files contain unrelated purposes")
	require.Contains(t, text, "bun.lock: lockfile")
	require.Contains(t, text, ".yawn.toml: skipped")
	require.Contains(t, text, "Yawn/Config.toml: skipped")
	require.Contains(t, text, "Yawn/.YAWN.TOML: skipped")
	require.NotContains(t, text, "synthetic-project-key")
	require.NotContains(t, text, "synthetic-root-key")
	require.NotContains(t, text, "synthetic-user-key")
	require.NotContains(t, text, "synthetic-nested-key")
	require.NotContains(t, text, "private lockfile contents")
	require.Contains(t, text, "large diff omitted")
	require.NotContains(t, text, "unstaged content")
	require.NotContains(t, text, "untracked content")
	require.Equal(t, before, run("status", "--porcelain=v1"))
	require.Equal(t, beforeIndex, run("diff", "--cached", "--binary"))
}
