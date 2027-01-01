package app

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/Mayurifag/yawn/internal/git"
	"github.com/Mayurifag/yawn/internal/ui"
)

type dirtyAction int

const (
	dirtyClean dirtyAction = iota
	dirtyCancel
	dirtyKeep
	dirtyAdd
)

func (a *App) handleDirtyState(count int) (dirtyAction, error) {
	status, err := a.GitClient.GetStatusShort()
	if err != nil {
		return dirtyCancel, err
	}
	if status == "" {
		return dirtyClean, nil
	}
	ui.PrintDirtyChanges(status)
	if count == 1 {
		if ui.AskAmendDirtyAction() == "a" {
			return dirtyAdd, nil
		}
		return dirtyCancel, nil
	}
	switch ui.AskSquashDirtyAction() {
	case "s":
		return dirtyKeep, nil
	case "a":
		return dirtyAdd, nil
	default:
		return dirtyCancel, nil
	}
}

func (a *App) squashSetup(snapshot git.StagedSnapshot, baseRef, remote string) (base string, count int, err error) {
	if snapshot.SplitBlocker != "" {
		return "", 0, fmt.Errorf("squash: %s", snapshot.SplitBlocker)
	}
	branch := snapshot.BranchName()
	defaults, err := a.GitClient.DefaultBranchCandidates("origin")
	if err != nil {
		return "", 0, fmt.Errorf("squash: cannot check the default branch: %w", err)
	}
	if slices.Contains(defaults, branch) {
		return "", 0, fmt.Errorf("squash: cannot squash on default branch %q", branch)
	}
	if remote != "" && remote != "origin" {
		if targetDefault, _ := a.GitClient.RemoteHeadBranch(remote); branch == targetDefault {
			return "", 0, fmt.Errorf("squash: cannot squash on default branch %q of %q", branch, remote)
		}
	}
	base, err = a.GitClient.FindBranchBase(branch, snapshot.Head, baseRef)
	if err != nil {
		return
	}
	count, err = a.GitClient.GetCommitCountRange(base, snapshot.Head)
	return
}

func (a *App) squashMessage(ctx context.Context, snapshot git.StagedSnapshot, base string, action dirtyAction) (string, error) {
	var diff git.Diff
	var err error
	if action == dirtyKeep {
		diff, err = a.GitClient.CommittedDiff(base, snapshot.Head)
	} else {
		diff, err = a.GitClient.StagedDiff(base)
	}
	if err != nil {
		return "", fmt.Errorf("failed to get branch changes: %w", err)
	}
	if diff.Text == "" {
		return "", fmt.Errorf("no branch changes to commit")
	}
	if err := a.GitClient.CheckStagedSnapshot(snapshot); err != nil {
		return "", err
	}
	aiClient, err := a.newAIClient()
	if err != nil {
		return "", fmt.Errorf("failed to create AI client: %w", err)
	}
	ui.PrintPreGenerationInfo(snapshot.BranchName(), diff.Additions, diff.Deletions, a.Config.GetModelLabel())
	return a.generate(ctx, aiClient, commitMessage, diff.Text)
}

func (a *App) prepareSquash(ctx context.Context, snapshot git.StagedSnapshot, base string, count int, action dirtyAction) (result git.SquashResult, err error) {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer func() {
		if err == nil {
			err = ctx.Err()
		}
		stop()
	}()
	if err := a.GitClient.CheckStagedSnapshot(snapshot); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if action == dirtyAdd {
		ui.PrintInfo("Staging all changes...")
		snapshot, err = a.GitClient.StageSquash(snapshot)
		if err != nil {
			return result, err
		}
	}
	message, err := a.squashMessage(ctx, snapshot, base, action)
	if err != nil {
		return result, err
	}
	mode := git.SquashStaged
	if action == dirtyKeep {
		mode = git.SquashCommitted
	} else if count == 1 {
		mode = git.AmendStaged
	}
	return a.GitClient.SquashCommits(ctx, snapshot, base, message, mode)
}

func (a *App) RunSquash(ctx context.Context, baseRef string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	remote, err := a.ensureSSHRemote()
	if err != nil {
		return err
	}

	snapshot, err := a.GitClient.SnapshotStaged()
	if err != nil {
		return err
	}
	base, count, err := a.squashSetup(snapshot, baseRef, remote)
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("squash: no commits on branch")
	}
	action, err := a.handleDirtyState(count)
	if err != nil {
		return err
	}
	if action == dirtyCancel {
		return fmt.Errorf("squash: cancelled")
	}
	if count == 1 && action == dirtyClean {
		ui.PrintInfo("Only 1 commit on branch — nothing to squash.")
		if target, err := a.GitClient.ResolvePushTarget(a.Config.PushCommand); err == nil {
			printLinks(git.PushLinks(a.GitClient, target, ""))
		}
		return nil
	}
	if err := a.ensureAPIKey(); err != nil {
		return err
	}
	result, err := a.prepareSquash(ctx, snapshot, base, count, action)
	if err != nil {
		return err
	}
	ui.PrintSuccess("Successfully committed changes.")
	snapshot.Tree = result.Tree
	return a.pushCommitted(snapshot, pushExpectation{head: result.Head, squash: true})
}
