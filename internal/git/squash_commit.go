package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type SquashMode int

const (
	SquashStaged SquashMode = iota
	SquashCommitted
	AmendStaged
)

type SquashResult struct {
	Head string
	Tree string
}

func (c *ExecGitClient) StageSquash(s StagedSnapshot) (next StagedSnapshot, err error) {
	dir, err := os.MkdirTemp("", "yawn-index-")
	if err != nil {
		return next, err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(dir))
	}()
	index := &ExecGitClient{RepoPath: c.RepoPath, indexFile: filepath.Join(dir, "index")}
	if err := c.copyIndex(index.indexFile); err != nil {
		return next, err
	}
	if err := index.CheckStagedSnapshot(s); err != nil {
		return next, err
	}
	if err := index.StageChanges(); err != nil {
		return next, err
	}
	next, err = index.SnapshotStaged()
	if err != nil {
		return next, err
	}
	if next.Head != s.Head || next.Branch != s.Branch || next.SplitBlocker != "" {
		return next, errors.New("checkout changed while staging for squash")
	}
	if err := c.CheckStagedSnapshot(s); err != nil {
		return next, err
	}
	if _, err := c.runGitCommand("read-tree", "-i", "-m", "--no-recurse-submodules", s.Tree, next.Tree); err != nil {
		return next, fmt.Errorf("cannot safely stage squash changes: %w", err)
	}
	return next, c.CheckStagedSnapshot(next)
}

func (c *ExecGitClient) copyIndex(dest string) error {
	path, err := c.runGitCommandRaw("rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	src, err := os.Open(strings.TrimSuffix(path, "\n"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	dst, err := os.Create(dest)
	if err != nil {
		return errors.Join(err, src.Close())
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, src.Close(), dst.Close())
}

func (c *ExecGitClient) SquashCommits(ctx context.Context, s StagedSnapshot, base, message string, mode SquashMode) (result SquashResult, err error) {
	if !strings.HasPrefix(s.Branch, "refs/heads/") || s.SplitBlocker != "" || s.Head == "" {
		return result, errors.New("squash requires a checked-out branch without an active Git operation")
	}
	if err := c.CheckStagedSnapshot(s); err != nil {
		return result, fmt.Errorf("not squashing: %w", err)
	}
	result.Tree = s.Tree
	parent, parents := base, base
	switch mode {
	case SquashCommitted:
		result.Tree, err = c.runGitCommand("rev-parse", "--verify", s.Head+"^{tree}")
	case AmendStaged:
		parent = s.Head
		parents, err = c.CommitParents(s.Head)
	case SquashStaged:
	default:
		return result, errors.New("unknown squash mode")
	}
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	result.Head, err = c.createSquashCommit(ctx, parent, result.Tree, message, mode == AmendStaged)
	if err != nil {
		return result, err
	}
	actual, err := c.runGitCommand("log", "-1", "--no-show-signature", "--no-notes", "--no-color", "--format=%T%x00%P", result.Head, "--")
	if err != nil {
		return result, err
	}
	if actual != result.Tree+"\x00"+parents {
		return result, errors.New("squash commit differs from the reviewed tree or parents; check Git hooks")
	}
	if err := c.publishSquash(ctx, s, result.Head); err != nil {
		return result, fmt.Errorf("cannot update %s for squash: %w", s.Branch, err)
	}
	if err := c.checkSnapshot(s, result.Head); err != nil {
		return result, fmt.Errorf("squash committed as %s but checkout changed; inspect before pushing: %w", result.Head, err)
	}
	return result, ctx.Err()
}

func (c *ExecGitClient) createSquashCommit(ctx context.Context, parent, tree, message string, amend bool) (head string, err error) {
	args, env, err := c.squashCommitConfig()
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "yawn-squash-")
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(dir))
	}()
	work := filepath.Join(dir, "work")
	if _, err := c.runGitCommand("worktree", "add", "--detach", "--no-checkout", work, parent); err != nil {
		return "", fmt.Errorf("preparing squash worktree: %w", err)
	}
	defer func() {
		if _, cleanupErr := c.runGitCommand("worktree", "remove", "--force", work); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("removing squash worktree: %w", cleanupErr))
		}
	}()
	run := func(args ...string) (string, error) {
		cmd := c.gitCommand(context.Background(), args...)
		cmd.Dir = work
		cmd.Env = append(cmd.Env, env...)
		cmd.Env = append(cmd.Env, "GIT_DIR="+filepath.Join(work, ".git"), "GIT_WORK_TREE="+work,
			"GIT_INDEX_FILE="+filepath.Join(dir, "index"))
		return gitOutput(context.Background(), cmd, args)
	}
	if _, err := run("read-tree", "--reset", "-u", "--no-recurse-submodules", tree); err != nil {
		return "", fmt.Errorf("preparing reviewed squash tree: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	args = append(args, "commit", "-m", message)
	if amend {
		args = append(args, "--amend")
	}
	if _, err := run(args...); err != nil {
		return "", fmt.Errorf("failed to commit squash: %w", err)
	}
	head, err = run("rev-parse", "--verify", "HEAD")
	return strings.TrimSpace(head), err
}

func (c *ExecGitClient) squashCommitConfig() (args, env []string, err error) {
	hooks, err := c.runGitCommandRaw("rev-parse", "--path-format=absolute", "--git-path", "hooks")
	if err != nil {
		return nil, nil, err
	}
	args = []string{"-c", "core.hooksPath=" + strings.TrimSuffix(hooks, "\n")}
	const settings = `^((user|author|committer)\.(name|email)|user\.(signingkey|useconfigonly)|commit\.(gpgsign|cleanup)|gpg\.(format|program|(openpgp|x509|ssh)\.program|ssh\.defaultkeycommand)|i18n\.commitencoding|core\.(commentchar|commentstring))$`
	out, err := c.runGitCommandRaw("config", "--null", "--get-regexp", settings)
	var gitErr *GitError
	if errors.As(err, &gitErr) && gitErr.ExitCode == 1 {
		return args, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for item := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		key, value, set := strings.Cut(item, "\n")
		if !set {
			args = append(args, "-c", key)
			continue
		}
		name := fmt.Sprintf("YAWN_COMMIT_SETTING_%d", len(env))
		env = append(env, name+"="+value)
		args = append(args, "--config-env="+key+"="+name)
	}
	return args, env, nil
}

func (c *ExecGitClient) publishSquash(ctx context.Context, s StagedSnapshot, head string) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := c.gitCommand(context.Background(), "update-ref", "--stdin", "--no-deref", "--create-reflog", "-m", "yawn squash")
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
		if waitErr := cmd.Wait(); waitErr != nil {
			err = errors.Join(err, fmt.Errorf("git update-ref: %w: %s", waitErr, strings.TrimSpace(stderr.String())))
		}
	}()
	if _, err := fmt.Fprintf(in, "start\nupdate %s %s %s\nprepare\n", s.Branch, head, s.Head); err != nil {
		return err
	}
	replies := bufio.NewScanner(out)
	for _, step := range []string{"start", "prepare", "commit"} {
		if !replies.Scan() || replies.Text() != step+": ok" {
			return errors.Join(fmt.Errorf("git did not confirm %s", step), replies.Err())
		}
		if step == "prepare" {
			if err := c.CheckStagedSnapshot(s); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(in, "commit"); err != nil {
				return err
			}
		}
	}
	return nil
}
