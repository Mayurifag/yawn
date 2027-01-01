package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	return diffArgs(base, "", options...)
}

func diffArgs(base, head string, options ...string) []string {
	args := append([]string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--submodule=short"}, options...)
	if head == "" {
		args = append(args, "--cached")
	}
	if base != "" {
		args = append(args, base)
	}
	if head != "" {
		args = append(args, head)
	}
	return args
}

func (c *ExecGitClient) StagedDiff(base string) (Diff, error) {
	return c.filteredDiff(base, "")
}

func (c *ExecGitClient) CommittedDiff(base, head string) (Diff, error) {
	if base == "" || head == "" {
		return Diff{}, errors.New("missing branch diff revision")
	}
	return c.filteredDiff(base, head)
}

func (c *ExecGitClient) filteredDiff(base, head string) (Diff, error) {
	numstat, err := c.runGitCommandRaw(diffArgs(base, head, "--numstat", "-z")...)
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
	diff.Text, err = c.buildFilteredDiff(entries, base, head)
	if err != nil {
		return Diff{}, err
	}
	return diff, nil
}

func (c *ExecGitClient) diffCategories(entries []numstatEntry, base, head string) (map[string]fileCategory, error) {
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
	if head == "" {
		var err error
		head, err = c.runGitCommand("rev-parse", "--verify", "--quiet", "HEAD")
		var gitErr *GitError
		if err != nil && (!errors.As(err, &gitErr) || gitErr.ExitCode != 1) {
			return nil, err
		}
	}
	revisions := []string{}
	if base != "" {
		revisions = append(revisions, base)
	}
	if head != "" && head != base {
		revisions = append(revisions, head)
	}
	if err := c.redactByAttributes(categories, paths, revisions); err != nil {
		return nil, err
	}
	return categories, nil
}

func (c *ExecGitClient) buildFilteredDiff(entries []numstatEntry, base, head string) (string, error) {
	categories, err := c.diffCategories(entries, base, head)
	if err != nil {
		return "", err
	}
	normal := entries[:0]
	var redacted []classifiedFile
	args := append([]string{"--no-literal-pathspecs"}, diffArgs(base, head)...)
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
	out, err := c.readLimitedDiff(args)
	if err != nil {
		return "", err
	}
	return summarizeDiff(out, normal, redacted), nil
}

func summarizeDiff(out string, normal []numstatEntry, redacted []classifiedFile) string {
	if len(out) <= MaxDiffBytes {
		out = strings.TrimSuffix(out, "\n")
		if len(redacted) == 0 {
			return out
		}
		if summary := formatRedactedSummary(redacted); len(out)+len(summary)+2 <= MaxDiffBytes {
			return out + "\n\n" + summary
		}
	}
	for _, entry := range normal {
		redacted = append(redacted, classifiedFile{entry: entry, category: catLarge})
	}
	summary := formatRedactedSummary(redacted)
	if limit := MaxDiffBytes - len(summary) - 2; len(out) > limit {
		for limit > 0 && !utf8.RuneStart(out[limit]) {
			limit--
		}
		out = out[:limit]
	}
	return out + "\n\n" + summary
}

func (c *ExecGitClient) readLimitedDiff(args []string) (string, error) {
	cmd := c.gitCommand(context.Background(), args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("starting git diff: %w", err)
	}
	var out strings.Builder
	_, readErr := io.Copy(&out, io.LimitReader(stdout, MaxDiffBytes+1))
	stopped := false
	if out.Len() > MaxDiffBytes || readErr != nil {
		stopped = cmd.Process.Kill() == nil
		_ = stdout.Close()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return "", fmt.Errorf("reading git diff: %w", readErr)
	}
	if waitErr != nil && !stopped {
		return "", fmt.Errorf("failed to read diff: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}
