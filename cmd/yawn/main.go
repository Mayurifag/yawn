package main

import (
	"fmt"
	"os"
	"runtime/debug"

	"github.com/Mayurifag/yawn/internal/ai"
	"github.com/Mayurifag/yawn/internal/app"
	"github.com/Mayurifag/yawn/internal/config"
	"github.com/Mayurifag/yawn/internal/git"
	"github.com/Mayurifag/yawn/internal/ui"
	"github.com/spf13/cobra"
)

var (
	version = "dev"
	commit  = ""
	builtBy = ""

	flagAPIKey         string
	flagAutoStage      bool
	flagAutoSplit      bool
	flagAutoPush       bool
	flagGenerateConfig bool
	flagSquashBase     string
)

func main() {
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func loadRepository(flags config.CLIFlags) (*git.ExecGitClient, config.Config, error) {
	projectPath, err := os.Getwd()
	if err != nil {
		return nil, config.Config{}, fmt.Errorf("getting current directory: %w", err)
	}
	gitClient, err := git.NewExecGitClient()
	if err != nil {
		return nil, config.Config{}, err
	}
	cfg, err := config.LoadConfig(projectPath, flags)
	if err != nil {
		return nil, config.Config{}, fmt.Errorf("loading configuration: %w", err)
	}
	gitClient.ConfigFiles = cfg.ConfigFiles
	return gitClient, cfg, nil
}

var rootCmd = &cobra.Command{
	Use:   "yawn",
	Args:  cobra.NoArgs,
	Short: "yawn 🥱 - AI Git Committer",
	Long: "Yawn analyzes your staged Git changes, sends them to a configured AI\n" +
		"provider, and proposes separate commits for unrelated changes.\n\n" +
		"Configuration is loaded from ~/.config/yawn/config.toml, ./.yawn.toml, and environment\n" +
		"variables (YAWN_*)",
	Version: version,
	RunE: func(cmd *cobra.Command, args []string) error {
		if flagGenerateConfig {
			fmt.Print(string(config.GenerateConfigContent()))
			return nil
		}

		flags := config.CLIFlags{}
		if cmd.Flags().Changed("api-key") {
			flags.APIKey = &flagAPIKey
		}
		if cmd.Flags().Changed("auto-stage") {
			flags.AutoStage = &flagAutoStage
		}
		if cmd.Flags().Changed("auto-split") {
			flags.AutoSplit = &flagAutoSplit
		}
		if cmd.Flags().Changed("auto-push") {
			flags.AutoPush = &flagAutoPush
		}

		gitClient, cfg, err := loadRepository(flags)
		if err != nil {
			return err
		}
		return app.NewApp(cfg, gitClient).Run(cmd.Context())
	},
}

var forcePushCmd = &cobra.Command{
	Use:   "force-push",
	Args:  cobra.NoArgs,
	Short: "Force-push current branch with --force-with-lease and print repo/PR links",
	RunE: func(cmd *cobra.Command, args []string) error {
		flags := config.CLIFlags{}
		if cmd.Flags().Changed("auto-push") {
			flags.AutoPush = &flagAutoPush
		}

		gitClient, cfg, err := loadRepository(flags)
		if err != nil {
			return err
		}
		return app.NewApp(cfg, gitClient).RunForcePush()
	},
}

var squashCmd = &cobra.Command{
	Use:   "squash",
	Args:  cobra.NoArgs,
	Short: "Squash all commits on current branch into one AI-generated commit",
	RunE: func(cmd *cobra.Command, args []string) error {
		gitClient, cfg, err := loadRepository(config.CLIFlags{})
		if err != nil {
			return err
		}
		return app.NewApp(cfg, gitClient).RunSquash(cmd.Context(), flagSquashBase)
	},
}

var previewCmd = &cobra.Command{
	Use:   "preview",
	Args:  cobra.NoArgs,
	Short: "Show the staged input that would be sent to AI without contacting a provider",
	RunE: func(cmd *cobra.Command, args []string) error {
		gitClient, cfg, err := loadRepository(config.CLIFlags{})
		if err != nil {
			return err
		}
		diff, err := gitClient.StagedDiff("")
		if err != nil {
			return fmt.Errorf("getting staged changes: %w", err)
		}
		if diff.Text == "" {
			return fmt.Errorf("no staged changes to preview")
		}
		staged, err := gitClient.InspectStaged()
		if err != nil {
			return fmt.Errorf("inspecting staged changes: %w", err)
		}
		prompt := cfg.Prompt
		if len(staged.Paths) > 1 && staged.SplitBlocker == "" {
			prompt = app.GroupPrompt(prompt)
		}
		fmt.Printf("Staged changes only; unstaged and untracked changes are not included.\nIf splitting is unavailable or you choose one commit, yawn uses the configured prompt without grouping instructions.\n\nSystem prompt:\n%s\n\nInput:\n%s\n", prompt, diff.Text)
		if cfg.GetMainProvider() == config.ProviderOpenCodeCLI || cfg.GetFallbackProvider() == config.ProviderOpenCodeCLI {
			fmt.Printf("\nOpenCode CLI also uses these instructions:\n%s\n%s\n", ai.OpenCodeCLIAgentInstructions, ai.OpenCodeCLIInstructions)
		}
		return nil
	},
}

func init() {
	if builtBy == "goreleaser" {
		ui.Version = version
	} else {
		sha := commit
		if sha == "" {
			if info, ok := debug.ReadBuildInfo(); ok {
				for _, s := range info.Settings {
					if s.Key == "vcs.revision" {
						sha = s.Value
						break
					}
				}
			}
		}
		if len(sha) > 7 {
			sha = sha[:7]
		}
		if sha != "" {
			ui.Version = version + " (" + sha + ")"
		} else {
			ui.Version = version
		}
	}

	rootCmd.Flags().StringVar(&flagAPIKey, "api-key", "", "AI provider API key (overrides config/env)")
	rootCmd.Flags().BoolVar(&flagAutoStage, "auto-stage", false, "Automatically stage changes when nothing is already staged")
	rootCmd.Flags().BoolVar(&flagAutoSplit, "auto-split", config.DefaultAutoSplit, "Accept separate commits for unrelated files without prompting")
	rootCmd.Flags().BoolVar(&flagAutoPush, "auto-push", false, "Automatically push after commit")
	rootCmd.Flags().BoolVar(&flagGenerateConfig, "generate-config", false, "Print default configuration TOML to stdout and exit")

	rootCmd.SetVersionTemplate(`{{printf "%s version %s\n" .Name .Version}}`)
	rootCmd.AddCommand(squashCmd)
	rootCmd.AddCommand(previewCmd)
	squashCmd.Flags().StringVar(&flagSquashBase, "base", "", "Squash commits since the merge-base with this branch or commit")

	forcePushCmd.Flags().BoolVar(&flagAutoPush, "auto-push", false, "Skip confirmation only when no destination commits would be overwritten")
	rootCmd.AddCommand(forcePushCmd)
}
