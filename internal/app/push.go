package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Mayurifag/yawn/internal/git"
	"github.com/Mayurifag/yawn/internal/ui"
)

const (
	sshWaitTimeout  = 60 * time.Second
	sshPollInterval = 500 * time.Millisecond
)

func (a *App) waitForSSHKeys() error {
	ctx, cancel := context.WithTimeout(context.Background(), sshWaitTimeout)
	defer cancel()
	for first := true; ; first = false {
		available, err := git.CheckSSHKeysAvailable(ctx)
		switch {
		case errors.Is(err, git.ErrSSHAddNotFound):
			return fmt.Errorf("%w; install ssh-add or disable wait_for_ssh_keys", err)
		case ctx.Err() != nil:
			return fmt.Errorf("timed out waiting for SSH keys after %s", sshWaitTimeout)
		case err != nil:
			ui.PrintError(fmt.Sprintf("checking SSH keys: %v", err))
			ui.PrintInfo("Continuing with push operation...")
			return nil
		case available:
			if !first {
				ui.PrintSuccess("SSH keys detected.")
			}
			return nil
		}
		if first {
			ui.PrintInfo(fmt.Sprintf("Waiting for SSH keys to become available (enabled via %s)... Press CTRL+C to cancel.", a.Config.GetConfigSource("WaitForSSHKeys")))
			defer ui.StopSpinner(ui.StartSpinner("Checking for SSH keys"))
		}
		select {
		case <-time.After(sshPollInterval):
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for SSH keys after %s", sshWaitTimeout)
		}
	}
}

func (a *App) doPush(plan *git.PushPlan, force bool) error {
	var output string
	var err error
	for attempt := range networkMaxRetries {
		spinner := ui.StartSpinner("Pushing changes")
		output, err = a.GitClient.Push(plan, force)
		ui.StopSpinner(spinner)
		if err == nil {
			break
		}
		var gitErr *git.GitError
		if !force && !plan.Target.Force && errors.As(err, &gitErr) && gitErr.Command == "git push" &&
			containsAny(gitErr.Output, "(non-fast-forward)", "(fetch first)") {
			fresh, previewErr := a.GitClient.PreparePush(a.Config.PushCommand)
			if previewErr != nil {
				return previewErr
			}
			if !plan.SamePush(fresh) {
				return fmt.Errorf("push source or destination changed since preview; inspect the branch before retrying")
			}
			return a.confirmAndPush(fresh, true, false)
		}
		if !isRetryableNetworkErr(err) {
			break
		}
		if attempt < networkMaxRetries-1 {
			pause := time.Duration(1<<attempt) * time.Second
			ui.PrintInfo(fmt.Sprintf("Push failed (%v), retrying in %s... (attempt %d/%d)", err, pause, attempt+1, networkMaxRetries))
			time.Sleep(pause)
		}
	}
	if err != nil {
		return fmt.Errorf("failed to push: %w", err)
	}
	ui.PrintSuccess("Successfully pushed changes.")
	printLinks(git.PushLinks(a.GitClient, plan.Target, output))

	return nil
}

func (a *App) preparePush() (*git.PushPlan, error) {
	hasRemotes, err := a.GitClient.HasRemotes()
	if err != nil {
		return nil, fmt.Errorf("failed to check for remote repositories: %w", err)
	}
	if !hasRemotes {
		ui.PrintInfo("No remote repositories configured. Push operation will be skipped.")
		return nil, nil
	}
	if a.Config.WaitForSSHKeys {
		if err := a.waitForSSHKeys(); err != nil {
			return nil, err
		}
	}
	return a.GitClient.PreparePush(a.Config.PushCommand)
}

func (a *App) handleUnpushedCommits() error {
	plan, err := a.preparePush()
	if err != nil || plan == nil {
		return err
	}
	if len(plan.LocalCommits) == 0 && plan.RemoteHead != "" {
		ui.PrintInfo("No unpushed commits detected.")
		printLinks(git.PushLinks(a.GitClient, plan.Target, ""))
		return nil
	}
	ui.PrintInfo(fmt.Sprintf("%d unpushed commit(s) found:", len(plan.LocalCommits)))
	for _, commit := range plan.LocalCommits {
		fmt.Printf("  %s\n", commit)
	}
	return a.confirmAndPush(plan, false, a.Config.AutoPush)
}

func (a *App) confirmAndPush(plan *git.PushPlan, force, auto bool) error {
	needsForce := force || plan.Target.Force || len(plan.RemoteCommits) > 0
	ui.PrintInfo(fmt.Sprintf("Push destination: %s → %s", plan.Target.Remote, plan.Target.Branch))
	prompt := "Push changes?"
	if needsForce {
		ui.PrintForcePushPreview(plan.RemoteCommits, plan.LocalCommits)
		prompt = "Overwrite the destination branch using the previewed lease?"
	}
	if !auto || (!force && needsForce) {
		if !ui.AskYesNo(prompt, !needsForce) {
			return nil
		}
	}
	return a.doPush(plan, needsForce)
}

type pushExpectation struct {
	head    string
	parents string
	squash  bool
}

func (a *App) pushCommitted(snapshot git.StagedSnapshot, expected pushExpectation) error {
	plan, err := a.preparePush()
	if err != nil || plan == nil {
		return err
	}
	if plan.Target.LocalBranch != snapshot.BranchName() || plan.Tree != snapshot.Tree {
		return fmt.Errorf("not pushing: the branch or committed files differ from the reviewed changes; inspect HEAD")
	}
	if (expected.head != "" && plan.Head != expected.head) || (expected.head == "" && plan.Parents != expected.parents) {
		return fmt.Errorf("not pushing: commit history changed; inspect HEAD")
	}
	if !expected.squash {
		return a.confirmAndPush(plan, false, a.Config.AutoPush)
	}
	if len(plan.RemoteCommits) > 0 && plan.Target.Branch == plan.Target.DefaultBranch {
		return fmt.Errorf("squashed locally; refusing to overwrite the default branch %q of %q", plan.Target.Branch, plan.Target.Remote)
	}
	auto := a.Config.SquashAutoPush
	if auto && len(plan.RemoteCommits) > 0 {
		auto, err = a.GitClient.IsAncestor(plan.RemoteHead, snapshot.Head)
		if err != nil {
			return fmt.Errorf("cannot verify the destination against pre-squash history: %w", err)
		}
	}
	return a.confirmAndPush(plan, true, auto)
}
