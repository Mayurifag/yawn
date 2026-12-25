package git

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Diff struct {
	Text      string
	Additions int
	Deletions int
}

func stagedDiffArgs(base string, options ...string) []string {
	args := append([]string{"diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--submodule=short"}, options...)
	if base != "" {
		args = append(args, base)
	}
	return args
}

func (c *ExecGitClient) StagedDiff(base string) (Diff, error) {
	numstat, err := c.runGitCommandRaw(stagedDiffArgs(base, "--numstat", "-z")...)
	if err != nil || numstat == "" {
		return Diff{}, err
	}
	entries := parseNumstatEntries(numstat)
	var diff Diff
	for _, entry := range entries {
		add, _ := strconv.Atoi(entry.additions)
		del, _ := strconv.Atoi(entry.deletions)
		diff.Additions += add
		diff.Deletions += del
	}
	diff.Text, err = c.buildFilteredDiff(entries, base)
	if err != nil {
		return Diff{}, err
	}
	return diff, nil
}

func (c *ExecGitClient) diffCategories(entries []numstatEntry, base string) (map[string]fileCategory, error) {
	categories := make(map[string]fileCategory)
	paths := make([]string, len(entries))
	for i, entry := range entries {
		paths[i] = entry.path
		if category := classifyEntry(c.RepoPath, entry); category != catNormal {
			categories[entry.path] = category
		}
	}
	if err := c.skipConfigFiles(categories, paths); err != nil {
		return nil, err
	}
	sources := [][]string{nil, {"--cached"}}
	if base != "" {
		sources = append(sources, []string{"--source=" + base})
	}
	head, err := c.runGitCommand("rev-parse", "--verify", "--quiet", "HEAD")
	var gitErr *GitError
	if err != nil && (!errors.As(err, &gitErr) || gitErr.ExitCode != 1) {
		return nil, err
	}
	if head != "" && head != base {
		sources = append(sources, []string{"--source=" + head})
	}
	input := strings.Join(paths, "\x00") + "\x00"
	for _, source := range sources {
		args := append([]string{"check-attr", "-z", "--stdin"}, source...)
		args = append(args, "filter", "diff", "yawn")
		out, err := c.runGitCommandInput(input, args...)
		if err != nil {
			return nil, fmt.Errorf("cannot check redaction attributes (Git 2.43+ required): %w", err)
		}
		applyRedactionAttributes(categories, out)
	}
	return categories, nil
}

func (c *ExecGitClient) buildFilteredDiff(entries []numstatEntry, base string) (string, error) {
	categories, err := c.diffCategories(entries, base)
	if err != nil {
		return "", err
	}
	normal := entries[:0]
	var redacted []classifiedFile
	args := append([]string{"--no-literal-pathspecs"}, stagedDiffArgs(base)...)
	args = append(args, "--")
	for _, entry := range entries {
		category := categories[entry.path]
		// A redacted file can become a directory in the same diff. Keep the whole boundary private.
		for parent := path.Dir(entry.path); category == catNormal && parent != "."; parent = path.Dir(parent) {
			if categories[parent] != catNormal {
				category = catSkipped
			}
		}
		if category == catNormal {
			normal = append(normal, entry)
		} else {
			redacted = append(redacted, classifiedFile{entry: entry, category: category})
			args = append(args, ":(top,exclude,literal)"+entry.path)
		}
	}
	if len(normal) == 0 {
		return formatRedactedSummary(redacted), nil
	}
	out, truncated, err := c.readLimitedDiff(args)
	if err != nil {
		return "", err
	}
	return summarizeDiff(out, truncated, normal, redacted), nil
}

func summarizeDiff(out string, truncated bool, normal []numstatEntry, redacted []classifiedFile) string {
	summary := formatRedactedSummary(redacted)
	if truncated || len(out)+len(summary)+2 > MaxDiffBytes {
		for _, entry := range normal {
			redacted = append(redacted, classifiedFile{entry: entry, category: catLarge})
		}
		summary = formatRedactedSummary(redacted)
	}
	if summary == "" {
		return out
	}
	if limit := MaxDiffBytes - len(summary) - 2; len(out) > limit {
		for limit > 0 && !utf8.RuneStart(out[limit]) {
			limit--
		}
		out = out[:limit]
	}
	return out + "\n\n" + summary
}

func (c *ExecGitClient) readLimitedDiff(args []string) (string, bool, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = c.RepoPath
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, err
	}
	if err := cmd.Start(); err != nil {
		return "", false, fmt.Errorf("starting git diff: %w", err)
	}
	var out strings.Builder
	_, readErr := io.Copy(&out, io.LimitReader(stdout, MaxDiffBytes+1))
	truncated := out.Len() > MaxDiffBytes
	stopped := (truncated || readErr != nil) && cmd.Process.Kill() == nil
	waitErr := cmd.Wait()
	if readErr != nil {
		return "", false, fmt.Errorf("reading git diff: %w", readErr)
	}
	if waitErr != nil && !stopped {
		return "", false, fmt.Errorf("failed to read diff: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), truncated, nil
}
