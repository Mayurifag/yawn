package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Mayurifag/yawn/internal/config"
	"github.com/Mayurifag/yawn/internal/git"
	"github.com/Mayurifag/yawn/internal/ui"
)

type App struct {
	Config    config.Config
	GitClient git.GitClient
}

func NewApp(cfg config.Config, gitClient git.GitClient) *App {
	return &App{
		Config:    cfg,
		GitClient: gitClient,
	}
}

const networkMaxRetries = 3

func isRetryableNetworkErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, git.ErrNetworkTimeout) {
		return true
	}
	var gitErr *git.GitError
	if errors.As(err, &gitErr) {
		if gitErr.Command != "git push" || git.IsAuthError(gitErr.Output) {
			return false
		}
		return !containsAny(gitErr.Output, "non-fast-forward", "rejected", "fatal: refusing")
	}
	return false
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func (a *App) ensureAPIKey() error {
	if !config.ProviderRequiresAPIKey(a.Config.GetMainProvider()) {
		return nil
	}
	if a.Config.GetAPIKey() == "" {
		provider := a.Config.GetMainProvider()
		providerName := config.ProviderDisplayName(provider)
		ui.PrintInfo(fmt.Sprintf("No API key found for %s.", providerName))
		ui.PrintInfo(config.ProviderAPIKeyHelp(provider))
		apiKey, err := ui.AskForSecret(fmt.Sprintf("Enter your %s API key: ", providerName))
		if err != nil {
			return err
		}
		if err := config.SaveProviderAPIKeyToUserConfig(provider, apiKey); err != nil {
			ui.PrintError(fmt.Sprintf("Warning: Failed to save API key to config file: %v", err))
		}
		a.Config.SetAPIKey(apiKey)
	}
	return nil
}

func (a *App) prepareChanges() (bool, error) {
	hasStaged, err := a.GitClient.HasStagedChanges()
	if err != nil {
		return false, err
	}
	if hasStaged {
		return true, a.ensureAPIKey()
	}
	status, err := a.GitClient.GetStatusShort()
	if err != nil || status == "" {
		return false, err
	}
	if err := a.ensureAPIKey(); err != nil {
		return false, err
	}
	if a.Config.AutoStage {
		ui.PrintInfo(fmt.Sprintf("Auto-staging changes (enabled via %s)...", a.Config.GetConfigSource("AutoStage")))
	} else if !ui.AskYesNo("You have unstaged changes. Would you like to stage them?", true) {
		return false, fmt.Errorf("staging required to proceed")
	}
	if staged, err := a.GitClient.HasStagedChanges(); err != nil || staged {
		return staged, err
	}
	if err := a.GitClient.StageChanges(); err != nil {
		return false, err
	}
	ui.PrintSuccess("Successfully staged changes.")
	return true, nil
}

func (a *App) generateAndCommitChanges(ctx context.Context) error {
	snapshot, err := a.GitClient.SnapshotStaged()
	if err != nil {
		return fmt.Errorf("inspecting staged changes: %w", err)
	}
	diff, err := a.GitClient.StagedDiff("")
	if err != nil {
		return fmt.Errorf("getting staged changes: %w", err)
	}
	if diff.Text == "" || len(snapshot.Paths) == 0 {
		return fmt.Errorf("no staged changes to commit")
	}
	if err := a.GitClient.CheckStagedSnapshot(snapshot); err != nil {
		return err
	}
	ui.PrintPreGenerationInfo(snapshot.BranchName(), diff.Additions, diff.Deletions, a.Config.GetModelLabel())
	return a.commitSnapshot(ctx, snapshot, diff.Text)
}

func (a *App) commitSnapshot(ctx context.Context, snapshot git.StagedSnapshot, diff string) error {
	aiClient, err := a.newAIClient()
	if err != nil {
		return fmt.Errorf("failed to create AI client: %w", err)
	}

	groups, err := a.chooseGroups(ctx, aiClient, snapshot, diff)
	if err != nil {
		return err
	}
	if len(groups) > 1 {
		done, err := a.GitClient.CommitGroups(ctx, snapshot, groups)
		if err == nil {
			ui.PrintSuccess(fmt.Sprintf("Successfully created %d commits.", done.Count))
			return a.pushCommitted(snapshot, pushExpectation{head: done.Head})
		}
		if err := a.handleSplitFailure(snapshot, done.Count, err); err != nil {
			return err
		}
	}
	var message string
	if len(groups) == 1 {
		message = groups[0].Message
	} else {
		message, err = a.generate(ctx, aiClient, commitMessage, diff)
		if err != nil {
			return err
		}
	}
	if err := a.GitClient.CheckStagedSnapshot(snapshot); err != nil {
		return fmt.Errorf("not committing: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := a.GitClient.Commit(message); err != nil {
		return err
	}
	ui.PrintSuccess("Successfully committed changes.")

	if err := ctx.Err(); err != nil {
		return err
	}
	parents := strings.TrimSpace(snapshot.Head + " " + snapshot.MergeHeads)
	return a.pushCommitted(snapshot, pushExpectation{parents: parents})
}

func printLinks(links git.PushResult) {
	if links.RepoLink != "" {
		ui.PrintRepoLink("View repository:", links.RepoLink)
	}
	if links.PRLink != "" {
		ui.PrintRepoLink("View pull request:", links.PRLink)
	} else if links.SuggestPRLink != "" {
		ui.PrintRepoLink("Create pull request:", links.SuggestPRLink)
	}
}

func (a *App) Run(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := a.ensureSSHRemote(); err != nil {
		return err
	}
	hasChanges, err := a.prepareChanges()
	if err != nil {
		return err
	}
	if !hasChanges {
		return a.handleUnpushedCommits()
	}

	return a.generateAndCommitChanges(ctx)
}
