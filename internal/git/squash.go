package git

import (
	"context"
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
)

func (c *ExecGitClient) FindBranchBase(branch, ref string) (string, error) {
	if ref == "" {
		parent, creation, err := c.branchBaseRef(branch)
		if err != nil {
			return "", err
		}
		base, err := c.runGitCommand("merge-base", "--fork-point", parent, "HEAD")
		if err != nil {
			base, err = c.runGitCommand("merge-base", parent, "HEAD")
			if err != nil {
				return "", err
			}
		}
		if base == creation {
			return base, nil
		}
		retained, err := c.IsAncestor(creation, "HEAD")
		if err != nil || !retained {
			return base, err
		}
		included, err := c.IsAncestor(creation, base)
		if err != nil {
			return "", err
		}
		if !included {
			return "", fmt.Errorf("inferred squash base would rewrite the branch creation commit; use yawn squash --base REF")
		}
		return base, nil
	}
	commit, err := c.runGitCommand("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("invalid squash base %q: %w", ref, err)
	}
	return c.runGitCommand("merge-base", commit, "HEAD")
}

func (c *ExecGitClient) FindBranchBaseRef(branch string) (string, error) {
	ref, _, err := c.branchBaseRef(branch)
	if err != nil {
		return "", err
	}
	if remote, ok := strings.CutPrefix(ref, "refs/remotes/"); ok {
		_, name, _ := strings.Cut(remote, "/")
		return name, nil
	}
	return strings.TrimPrefix(ref, "refs/heads/"), nil
}

func (c *ExecGitClient) branchBaseRef(branch string) (string, string, error) {
	parent, creation := c.branchCreationParent(branch)
	if parent != "" && parent != branch && parent != "origin/"+branch {
		for _, ref := range []string{"refs/heads/" + parent, "refs/remotes/" + parent, "refs/remotes/origin/" + parent} {
			if _, err := c.runGitCommand("show-ref", "--verify", ref); err == nil {
				return ref, creation, nil
			}
		}
	}
	return "", "", fmt.Errorf("cannot determine the creation parent of %q; use yawn squash --base REF", branch)
}

func (c *ExecGitClient) branchCreationParent(branch string) (string, string) {
	creation, err := c.runGitCommand("reflog", "show", "-1", "--format=%H %gs", "--grep-reflog=^branch: Created from ", "refs/heads/"+branch)
	if err != nil {
		return "", ""
	}
	hash, source, ok := strings.Cut(creation, " branch: Created from ")
	if !ok {
		return "", ""
	}
	if source != "HEAD" {
		return strings.TrimPrefix(strings.TrimPrefix(source, "refs/heads/"), "refs/remotes/"), hash
	}
	output, err := c.runGitCommand("reflog", "HEAD", "--format=%H %gs")
	if err != nil {
		return "", ""
	}
	lines := strings.Split(output, "\n")
	// Only the creation checkout identifies a parent; later switches can come from siblings.
	for i := len(lines) - 1; i >= 0; i-- {
		if source, ok := strings.CutPrefix(lines[i], hash+" checkout: moving from "); ok && strings.HasSuffix(source, " to "+branch) {
			return strings.TrimSuffix(source, " to "+branch), hash
		}
	}
	return "", ""
}

func (c *ExecGitClient) GetCommitCountRange(base string) (int, error) {
	output, err := c.runGitCommand("rev-list", "--count", base+"..HEAD")
	if err != nil {
		return 0, fmt.Errorf("failed to count commits: %w", err)
	}
	count, err := strconv.Atoi(output)
	if err != nil {
		return 0, fmt.Errorf("invalid commit count %q: %w", output, err)
	}
	return count, nil
}

func (c *ExecGitClient) SquashCommits(ctx context.Context, snapshot StagedSnapshot, base, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := c.runGitCommand("reset", "--soft", base); err != nil {
		return fmt.Errorf("failed to reset: %w", err)
	}
	err := ctx.Err()
	if err == nil {
		err = c.Commit(message)
	}
	if err != nil {
		if _, restoreErr := c.runGitCommand("update-ref", "--no-deref", snapshot.Branch, snapshot.Head, base); restoreErr != nil {
			return fmt.Errorf("squash commit failed: %w; restoring %s to %s failed: %w", err, snapshot.Branch, snapshot.Head, restoreErr)
		}
		return err
	}
	return ctx.Err()
}

func (c *ExecGitClient) Stash() (string, error) {
	before, err := c.runGitCommand("stash", "list", "-1", "--format=%H")
	if err != nil {
		return "", err
	}
	message := "yawn squash " + rand.Text()
	if _, err := c.runGitCommand("stash", "push", "--include-untracked", "-m", message); err != nil {
		return "", fmt.Errorf("failed to stash: %w", err)
	}
	entry, err := c.runGitCommand("stash", "list", "-1", "--format=%H%x00%gs")
	if err != nil {
		return "", err
	}
	after, subject, _ := strings.Cut(entry, "\x00")
	if after == before {
		return "", nil
	}
	if !strings.HasSuffix(subject, message) {
		return "", fmt.Errorf("stash changed while saving work; inspect git stash list for %q", message)
	}
	return after, nil
}

func (c *ExecGitClient) RestoreStash(stash, branch string) error {
	if stash == "" {
		return nil
	}
	var current StagedSnapshot
	if err := current.readCheckout(c); err != nil {
		return fmt.Errorf("cannot check branch before restoring stash %s: %w", stash, err)
	}
	if current.Branch != branch || current.SplitBlocker != "" {
		return fmt.Errorf("checkout changed; left stash %s intact", stash)
	}
	trees, err := c.runGitCommand("rev-parse", "HEAD^{tree}", stash+"^1^{tree}")
	if err != nil {
		return fmt.Errorf("cannot verify base for stash %s: %w", stash, err)
	}
	head, base, ok := strings.Cut(trees, "\n")
	if !ok || head != base {
		return fmt.Errorf("committed files changed; left stash %s intact", stash)
	}
	status, err := c.GetStatusShort()
	if err != nil {
		return fmt.Errorf("cannot check changes before restoring stash %s: %w", stash, err)
	}
	if status != "" {
		return fmt.Errorf("new changes in the working tree or index; left stash %s intact", stash)
	}
	if _, err := c.runGitCommand("stash", "apply", "--index", stash); err != nil {
		return fmt.Errorf("failed to restore stash %s: %w", stash, err)
	}
	output, err := c.runGitCommand("stash", "list", "--format=%gd %H")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(output, "\n") {
		ref, hash, _ := strings.Cut(line, " ")
		if hash == stash {
			_, err := c.runGitCommand("stash", "drop", ref)
			return err
		}
	}
	return nil
}
