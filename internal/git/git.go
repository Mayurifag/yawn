package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	NetworkPushTimeout = 60 * time.Second
	PRLookupTimeout    = 10 * time.Second
	pipeWaitDelay      = 250 * time.Millisecond
	MaxDiffBytes       = 120000
)

var (
	ErrNetworkTimeout = errors.New("git network operation timed out")
	ErrNotRepository  = errors.New("not a git repository: run yawn from inside a git work tree")
)

type GitClient interface {
	SnapshotStaged() (StagedSnapshot, error)
	CheckStagedSnapshot(StagedSnapshot) error
	CommitGroups(context.Context, StagedSnapshot, []CommitGroup) (GroupResult, error)
	HasStagedChanges() (bool, error)
	StagedDiff(base string) (Diff, error)
	CommittedDiff(base, head string) (Diff, error)
	StageChanges() error
	StageSquash(StagedSnapshot) (StagedSnapshot, error)
	Commit(message string) error
	ResolvePushTarget(command string) (PushTarget, error)
	PreparePush(command string) (*PushPlan, error)
	Push(plan *PushPlan, force bool) (string, error)
	IsAncestor(ancestor, descendant string) (bool, error)
	HasRemotes() (bool, error)
	SetRemoteURL(remote, newURL string) error
	FindBranchBase(branch, head, baseRef string) (string, error)
	FindBranchBaseRef(branch string) (string, error)
	GetCommitCountRange(base, head string) (int, error)
	SquashCommits(context.Context, StagedSnapshot, string, string, SquashMode) (SquashResult, error)
	GetStatusShort() (string, error)
	RemoteHeadBranch(remote string) (string, error)
	DefaultBranchCandidates(remote string) ([]string, error)
	GetPullRequestURL(remoteURL, branch string) (string, error)
}

type ExecGitClient struct {
	RepoPath    string
	ConfigFiles []string
	indexFile   string
}

func NewExecGitClient() (*ExecGitClient, error) {
	repoPath, err := RepositoryRoot()
	if err != nil {
		return nil, err
	}
	return &ExecGitClient{RepoPath: repoPath}, nil
}

func RepositoryRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--is-inside-work-tree", "--show-toplevel").Output()
	if err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			return "", ErrNotRepository
		}
		return "", fmt.Errorf("failed to check git repository: %w", err)
	}
	root, inside := strings.CutPrefix(string(out), "true\n")
	if !inside {
		return "", ErrNotRepository
	}
	return filepath.FromSlash(strings.TrimSuffix(root, "\n")), nil
}

type GitError struct {
	Command  string
	Output   string
	ExitCode int
}

func (e *GitError) Error() string {
	return fmt.Sprintf("git command '%s' failed (exit code %d): %s", e.Command, e.ExitCode, strings.TrimSpace(e.Output))
}

func (c *ExecGitClient) runGitCommand(args ...string) (string, error) {
	output, err := c.runGitCommandRaw(args...)
	return strings.TrimSpace(output), err
}

func (c *ExecGitClient) runGitCommandRaw(args ...string) (string, error) {
	return c.runGitCommandInput("", args...)
}

func (c *ExecGitClient) runGitCommandInput(input string, args ...string) (string, error) {
	return c.runGitCommandContext(context.Background(), input, args...)
}

func (c *ExecGitClient) gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "advice.graftFileDeprecated=false"}, args...)...)
	if ctx.Done() != nil {
		cmd.WaitDelay = pipeWaitDelay
	}
	cmd.Dir = c.RepoPath
	cmd.Env = append(os.Environ(), "GIT_PAGER=cat", "GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE="+os.DevNull)
	if c.indexFile != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+c.indexFile)
	}
	return cmd
}

func (c *ExecGitClient) runGitCommandContext(ctx context.Context, input string, args ...string) (string, error) {
	cmd := c.gitCommand(ctx, args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	return gitOutput(ctx, cmd, args)
}

func gitOutput(ctx context.Context, cmd *exec.Cmd, args []string) (string, error) {
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("%w: git %s", ErrNetworkTimeout, args[0])
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			return "", &GitError{
				Command:  fmt.Sprintf("git %s", strings.Join(args, " ")),
				Output:   string(output) + string(exitErr.Stderr),
				ExitCode: exitErr.ExitCode(),
			}
		}
		return "", fmt.Errorf("failed to execute git command: %w", err)
	}

	return string(output), nil
}

func (c *ExecGitClient) HasStagedChanges() (bool, error) {
	_, err := c.runGitCommand(stagedDiffArgs("", "--quiet")...)
	if err != nil {
		if gitErr, ok := err.(*GitError); ok && gitErr.ExitCode == 1 {
			return true, nil
		}
		return false, fmt.Errorf("failed to check for staged changes: %w", err)
	}
	return false, nil
}

func (c *ExecGitClient) StageChanges() error {
	_, err := c.runGitCommand("add", "-A")
	if err != nil {
		return fmt.Errorf("failed to stage changes: %w", err)
	}
	return nil
}

func (c *ExecGitClient) Commit(message string) error {
	_, err := c.runGitCommand("commit", "-m", message)
	if err != nil {
		return fmt.Errorf("failed to commit changes: %w", err)
	}
	return nil
}

func (c *ExecGitClient) HasRemotes() (bool, error) {
	output, err := c.runGitCommand("remote")
	if err != nil {
		return false, fmt.Errorf("failed to check for remotes: %w", err)
	}
	return output != "", nil
}

func (c *ExecGitClient) GetCurrentBranch() (string, error) {
	output, err := c.runGitCommand("branch", "--show-current")
	if err != nil {
		return "", fmt.Errorf("failed to get current branch: %w", err)
	}
	if output == "" {
		return "HEAD", nil
	}
	return output, nil
}

func (c *ExecGitClient) GetPullRequestURL(remoteURL, branch string) (string, error) {
	if branch == "" {
		return "", fmt.Errorf("branch is empty")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return "", fmt.Errorf("gh is not available: %w", err)
	}

	remoteInfo, err := ParseRemoteURL(remoteURL)
	if err != nil {
		return "", err
	}
	if !isGitHubHost(remoteInfo.Host) {
		return "", fmt.Errorf("not a GitHub remote: %s", remoteInfo.Host)
	}
	if err := c.checkGHAuth(remoteInfo.Host); err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), PRLookupTimeout)
	defer cancel()

	output, err := c.runGHCommandContext(ctx, "pr", "list", "--repo", remoteInfo.Host+"/"+remoteInfo.Owner+"/"+remoteInfo.Repo,
		"--state", "open", "--head", branch, "--json", "url,isCrossRepository", "--jq", "map(select(.isCrossRepository == false))[0].url // empty")
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("pull request lookup timed out for branch %q", branch)
		}
		return "", fmt.Errorf("failed to find pull request for branch %q: %s", branch, strings.TrimSpace(output))
	}
	return strings.TrimSpace(output), nil
}

func isGitHubHost(host string) bool {
	return strings.Contains(strings.ToLower(host), "github")
}

func (c *ExecGitClient) checkGHAuth(host string) error {
	ctx, cancel := context.WithTimeout(context.Background(), PRLookupTimeout)
	defer cancel()
	output, err := c.runGHCommandContext(ctx, "auth", "status", "--hostname", host)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("gh auth check timed out for host %q", host)
		}
		return fmt.Errorf("gh is not authenticated for host %q: %s", host, strings.TrimSpace(output))
	}
	return nil
}

func (c *ExecGitClient) runGHCommandContext(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.WaitDelay = pipeWaitDelay
	cmd.Dir = c.RepoPath
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	output, err := cmd.CombinedOutput()
	return string(output), err
}

func (c *ExecGitClient) SetRemoteURL(remote, newURL string) error {
	if remote == "" {
		remote = "origin"
	}
	if _, err := c.runGitCommand("remote", "set-url", "--push", remote, newURL); err != nil {
		return fmt.Errorf("failed to set remote URL: %w", err)
	}
	return nil
}

const commitSummaryFormat = "%ad - %an - %s"

func (c *ExecGitClient) getCommitList(revisions ...string) ([]string, error) {
	args := append([]string{"log", "--format=" + commitSummaryFormat, "--date=short"}, revisions...)
	output, err := c.runGitCommand(args...)
	if err != nil {
		return nil, err
	}
	if output == "" {
		return nil, nil
	}
	var commits []string
	for line := range strings.SplitSeq(output, "\n") {
		if line != "" {
			commits = append(commits, line)
		}
	}
	return commits, nil
}

func (c *ExecGitClient) GetStatusShort() (string, error) {
	output, err := c.runGitCommandRaw("--no-optional-locks", "status", "--porcelain=v1", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return "", fmt.Errorf("failed to get status: %w", err)
	}
	return strings.TrimSuffix(output, "\n"), nil
}

var conventionalDefaultBranches = []string{"main", "master", "dev"}

func (c *ExecGitClient) RemoteHeadBranch(remote string) (string, error) {
	prefix := "refs/remotes/" + remote + "/"
	output, err := c.runGitCommand("symbolic-ref", prefix+"HEAD")
	return strings.TrimPrefix(output, prefix), err
}

func (c *ExecGitClient) DefaultBranchCandidates(remote string) ([]string, error) {
	if remote == "" {
		remote = "origin"
	}
	if branch, err := c.RemoteHeadBranch(remote); err == nil {
		return []string{branch}, nil
	}

	var candidates []string
	for _, namespace := range []string{"refs/remotes/" + remote, "refs/heads"} {
		output, listErr := c.runGitCommand("for-each-ref", "--format=%(refname)", namespace)
		if listErr != nil {
			return nil, listErr
		}
		var branches []string
		for _, ref := range strings.Split(output, "\n") {
			branch := strings.TrimPrefix(ref, namespace+"/")
			if branch != "" && branch != "HEAD" {
				branches = append(branches, branch)
			}
		}
		if len(branches) == 1 && len(candidates) == 0 {
			candidates = append(candidates, branches[0])
			continue
		}
		for _, name := range conventionalDefaultBranches {
			if slices.Contains(branches, name) {
				candidates = append(candidates, name)
				break
			}
		}
	}
	return slices.Compact(candidates), nil
}
