package git

import (
	"fmt"
	"strconv"
	"strings"
)

func (c *ExecGitClient) FindBranchBase(branch, head, ref string) (string, error) {
	if ref == "" {
		parent, creation, err := c.branchBaseRef(branch)
		if err != nil {
			return "", err
		}
		base, err := c.runGitCommand("merge-base", "--fork-point", parent, head)
		if err != nil {
			base, err = c.runGitCommand("merge-base", parent, head)
			if err != nil {
				return "", err
			}
		}
		if base == creation {
			return base, nil
		}
		retained, err := c.IsAncestor(creation, head)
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
	return c.runGitCommand("merge-base", commit, head)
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

func (c *ExecGitClient) GetCommitCountRange(base, head string) (int, error) {
	output, err := c.runGitCommand("rev-list", "--count", base+".."+head)
	if err != nil {
		return 0, fmt.Errorf("failed to count commits: %w", err)
	}
	count, err := strconv.Atoi(output)
	if err != nil {
		return 0, fmt.Errorf("invalid commit count %q: %w", output, err)
	}
	return count, nil
}
