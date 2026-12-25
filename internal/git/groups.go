package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

type CommitGroup struct {
	Message string   `json:"message"`
	Files   []string `json:"files"`
}

type GroupResult struct {
	Count int
	Head  string
}

type StagedSnapshot struct {
	Paths        []string
	Tree         string
	Head         string
	Branch       string
	SplitBlocker string
	MergeHeads   string
}

var ErrCommitAttempted = errors.New("a commit was attempted")

func (s StagedSnapshot) BranchName() string {
	if s.Branch == "" {
		return "HEAD"
	}
	return strings.TrimPrefix(s.Branch, "refs/heads/")
}

func (c *ExecGitClient) stagedPaths(base string) ([]string, error) {
	out, err := c.runGitCommandRaw(stagedDiffArgs(base, "--name-only", "-z")...)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

func (c *ExecGitClient) InspectStaged() (StagedSnapshot, error) {
	var s StagedSnapshot
	var err error
	s.Paths, err = c.stagedPaths("")
	if err != nil {
		return s, err
	}
	err = s.readCheckout(c)
	return s, err
}

func (s *StagedSnapshot) readCheckout(c *ExecGitClient) error {
	out, err := c.runGitCommandRaw("rev-parse", "--revs-only", "HEAD", "--symbolic-full-name", "HEAD", "--absolute-git-dir")
	if err != nil {
		return err
	}
	var dir string
	if out == "" {
		s.Branch, err = c.runGitCommand("symbolic-ref", "HEAD")
		if err != nil {
			return err
		}
		dir, err = c.runGitCommandRaw("rev-parse", "--absolute-git-dir")
		if err != nil {
			return err
		}
	} else {
		s.Head, out, _ = strings.Cut(out, "\n")
		s.Branch, dir, _ = strings.Cut(out, "\n")
		if s.Branch == "HEAD" {
			s.Branch = ""
			s.SplitBlocker = "HEAD is detached"
		}
	}
	dir = strings.TrimSuffix(dir, "\n")
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("cannot determine Git directory")
	}
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if _, statErr := os.Stat(filepath.Join(dir, name)); statErr == nil {
			if name == "MERGE_HEAD" {
				s.MergeHeads, err = c.mergeParents(filepath.Join(dir, name))
				if err != nil {
					return err
				}
			}
			s.SplitBlocker = fmt.Sprintf("a Git operation is in progress (%s)", name)
			break
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
	}
	return nil
}

func (c *ExecGitClient) mergeParents(file string) (string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	heads := strings.Fields(string(raw))
	for i, head := range heads {
		heads[i], err = c.runGitCommand("rev-parse", "--verify", "--end-of-options", head+"^{commit}")
		if err != nil {
			return "", err
		}
	}
	return strings.Join(heads, " "), nil
}

func (c *ExecGitClient) SnapshotStaged() (StagedSnapshot, error) {
	s, err := c.InspectStaged()
	if err != nil {
		return s, err
	}
	s.Tree, err = c.runGitCommand("write-tree")
	return s, err
}

func (c *ExecGitClient) checkSnapshot(s StagedSnapshot, head string) error {
	var current StagedSnapshot
	if err := current.readCheckout(c); err != nil {
		return fmt.Errorf("cannot verify repository state: %w", err)
	}
	if current.SplitBlocker != s.SplitBlocker || current.MergeHeads != s.MergeHeads {
		return fmt.Errorf("the Git operation changed since the proposal")
	}
	if current.Branch != s.Branch {
		return fmt.Errorf("branch changed since the proposal")
	}
	if current.Head != head {
		return fmt.Errorf("HEAD changed since the proposal")
	}
	tree, err := c.runGitCommand("write-tree")
	if err != nil {
		return err
	}
	if tree != s.Tree {
		return fmt.Errorf("staged changes changed since the proposal")
	}
	return nil
}

func (c *ExecGitClient) CheckStagedSnapshot(s StagedSnapshot) error {
	return c.checkSnapshot(s, s.Head)
}

func ValidateGroups(groups []CommitGroup, paths []string) error {
	remaining := make(map[string]bool, len(paths))
	for _, path := range paths {
		remaining[path] = true
	}
	if len(groups) == 0 {
		return fmt.Errorf("no commit groups")
	}
	for _, group := range groups {
		if strings.TrimSpace(group.Message) == "" || strings.ContainsRune(group.Message, '\x00') || len(group.Files) == 0 {
			return fmt.Errorf("each group needs a message and at least one file")
		}
		for _, path := range group.Files {
			if !remaining[path] {
				return fmt.Errorf("unknown or repeated staged path %q", path)
			}
			delete(remaining, path)
		}
	}
	if len(remaining) != 0 {
		return fmt.Errorf("proposal omits %d staged path(s)", len(remaining))
	}
	return nil
}

func (c *ExecGitClient) CommitGroups(ctx context.Context, s StagedSnapshot, groups []CommitGroup) (result GroupResult, err error) {
	if s.SplitBlocker != "" {
		return result, errors.New(s.SplitBlocker)
	}
	if err := ValidateGroups(groups, s.Paths); err != nil {
		return result, err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	dir, err := os.MkdirTemp("", "yawn-index-")
	if err != nil {
		return result, err
	}
	defer func() {
		if cleanupErr := os.RemoveAll(dir); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("removing temporary index: %w", cleanupErr))
		}
	}()
	index := &ExecGitClient{RepoPath: c.RepoPath, indexFile: filepath.Join(dir, "index")}
	trees, err := index.prepareGroupTrees(ctx, s, groups)
	if err != nil {
		return result, err
	}
	return c.commitPreparedGroups(ctx, s, groups, trees, index)
}

func (index *ExecGitClient) prepareGroupTrees(ctx context.Context, s StagedSnapshot, groups []CommitGroup) ([]string, error) {
	base := s.Head
	if base == "" {
		base = "--empty"
	}
	if _, err := index.runGitCommand("read-tree", base); err != nil {
		return nil, err
	}
	trees := make([]string, len(groups))
	previous := s.Head
	for i, group := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, err := index.runGitCommandInput(strings.Join(group.Files, "\x00")+"\x00", "--literal-pathspecs", "reset", "--quiet", "--no-refresh", s.Tree, "--pathspec-from-file=-", "--pathspec-file-nul")
		if err != nil {
			return nil, fmt.Errorf("cannot safely prepare group %d: %w", i+1, err)
		}
		paths, err := index.stagedPaths(previous)
		if err != nil {
			return nil, err
		}
		if err := ValidateGroups([]CommitGroup{group}, paths); err != nil {
			return nil, fmt.Errorf("group %d would commit different paths: %w", i+1, err)
		}
		trees[i], err = index.runGitCommand("write-tree")
		if err != nil {
			return nil, fmt.Errorf("cannot safely prepare group %d: %w", i+1, err)
		}
		previous = trees[i]
	}
	if trees[len(trees)-1] != s.Tree {
		return nil, fmt.Errorf("groups do not reproduce the staged tree")
	}
	return trees, nil
}

func (c *ExecGitClient) commitPreparedGroups(ctx context.Context, s StagedSnapshot, groups []CommitGroup, trees []string, index *ExecGitClient) (GroupResult, error) {
	result := GroupResult{Head: s.Head}
	for i, group := range groups {
		if err := c.checkSnapshot(s, result.Head); err != nil {
			return result, err
		}
		if _, err := index.runGitCommand("read-tree", trees[i]); err != nil {
			return result, err
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err := index.Commit(group.Message); err != nil {
			return result, fmt.Errorf("commit %d failed: %w: %w", i+1, ErrCommitAttempted, err)
		}
		result.Count++
		commit, err := c.runGitCommand("log", "-1", "--no-show-signature", "--no-notes", "--no-color", "--format=%H%x00%T%x00%P", "HEAD", "--")
		if err != nil {
			return result, err
		}
		next, rest, _ := strings.Cut(commit, "\x00")
		tree, parents, ok := strings.Cut(rest, "\x00")
		if !ok || parents != result.Head {
			return result, fmt.Errorf("commit %d has an unexpected parent; inspect the branch before retrying", i+1)
		}
		if tree != trees[i] {
			return result, fmt.Errorf("commit %d differs from the reviewed group; a hook may have changed it", i+1)
		}
		result.Head = next
	}
	if err := c.checkSnapshot(s, result.Head); err != nil {
		return result, err
	}
	return result, ctx.Err()
}
