package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Mayurifag/yawn/internal/ai"
	"github.com/Mayurifag/yawn/internal/git"
	"github.com/Mayurifag/yawn/internal/ui"
)

func GroupPrompt(prompt string) string {
	return `Analyze whether the staged files contain unrelated purposes. Plan one commit per independent change.
First partition the files by purpose. If a change can be reverted independently, give it its own commit, even for a small fix.
Keep an implementation with its tests and related documentation, a dependency update with its lockfile, and both sides of a rename or file/directory replacement together.
Use one group only if all files serve the same purpose. Assign each staged path exactly once, including redacted files. Never split a file.

Apply the following style instructions separately to each group's message, after grouping. They do not control the number of groups or the output format:

` + prompt + `

Return only JSON, without markdown fences. Example for two independent changes:
{"groups":[{"message":"feat(search): filter results by date","files":["search.go","search_test.go"]},{"message":"fix(ui): align footer links","files":["footer.css"]}]}
Use only paths from the supplied diff. Do not combine unrelated changes into one message.`
}

func askSingleCommit(reason string) error {
	ui.PrintInfo("Cannot safely split this index: " + reason)
	if !ui.AskYesNo("Generate one normal commit instead?", false) {
		return fmt.Errorf("commit cancelled")
	}
	return nil
}

func (a *App) handleSplitFailure(snapshot git.StagedSnapshot, done int, err error) error {
	if done > 0 || errors.Is(err, git.ErrCommitAttempted) {
		return fmt.Errorf("%d group(s) reported committed; inspect HEAD and the staged changes before retrying: %w", done, err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if checkErr := a.GitClient.CheckStagedSnapshot(snapshot); checkErr != nil {
		return checkErr
	}
	return askSingleCommit(err.Error())
}

func (a *App) chooseGroups(ctx context.Context, client ai.Client, snapshot git.StagedSnapshot, diff string) ([]git.CommitGroup, error) {
	if len(snapshot.Paths) == 1 {
		return nil, nil
	}
	if snapshot.SplitBlocker != "" {
		return nil, askSingleCommit(snapshot.SplitBlocker)
	}
	response, err := a.generate(ctx, client, commitGroups, diff)
	if err != nil {
		return nil, err
	}
	var proposal struct {
		Groups []git.CommitGroup `json:"groups"`
	}
	err = json.Unmarshal([]byte(response), &proposal)
	if err == nil {
		err = git.ValidateGroups(proposal.Groups, snapshot.Paths)
	}
	if err != nil {
		return nil, askSingleCommit("invalid grouping proposal: " + err.Error())
	}
	if len(proposal.Groups) == 1 {
		ui.PrintInfo("Generated commit message:")
		fmt.Println(proposal.Groups[0].Message)
		return proposal.Groups, nil
	}
	if a.Config.AutoSplit {
		printGroups(proposal.Groups)
		return proposal.Groups, nil
	}
	return reviewGroups(proposal.Groups, snapshot.Paths)
}

func reviewGroups(groups []git.CommitGroup, paths []string) ([]git.CommitGroup, error) {
	for {
		printGroups(groups)
		action, err := ui.ReadLine("[a] accept  [e] edit groups  [o] one commit  [c] cancel:")
		if err != nil {
			return nil, fmt.Errorf("commit cancelled: %w", err)
		}
		switch strings.ToLower(action) {
		case "a":
			return groups, nil
		case "e":
			groups, err = editGroups(groups, paths)
			if err != nil {
				return nil, err
			}
		case "o":
			return nil, nil
		case "c", "":
			return nil, fmt.Errorf("commit cancelled")
		default:
			ui.PrintInfo("Choose a, e, o, or c.")
		}
	}
}

func printGroups(groups []git.CommitGroup) {
	fmt.Println("Proposed commits:")
	for i, group := range groups {
		fmt.Printf("\n%d. %s\n", i+1, group.Message)
		for _, path := range group.Files {
			fmt.Printf("   %q\n", path)
		}
	}
}

func editGroups(groups []git.CommitGroup, paths []string) ([]git.CommitGroup, error) {
	assignments := make(map[string]int, len(paths))
	for i, group := range groups {
		for _, path := range group.Files {
			assignments[path] = i + 1
		}
	}
	edited := make([]git.CommitGroup, len(paths))
	for _, path := range paths {
		n, err := readGroupNumber(path, assignments[path], len(paths))
		if err != nil {
			return nil, err
		}
		edited[n-1].Files = append(edited[n-1].Files, path)
	}
	var result []git.CommitGroup
	for i, group := range edited {
		if len(group.Files) == 0 {
			continue
		}
		if i < len(groups) {
			group.Message = groups[i].Message
		}
		message, err := readGroupMessage(i+1, group.Message)
		if err != nil {
			return nil, err
		}
		group.Message = message
		result = append(result, group)
	}
	return result, git.ValidateGroups(result, paths)
}

func readGroupNumber(path string, current, maxNumber int) (int, error) {
	for {
		value, err := ui.ReadLine(fmt.Sprintf("Group number for %q [%d] (0 cancels):", path, current))
		if err != nil || value == "0" {
			return 0, fmt.Errorf("editing cancelled")
		}
		n := current
		if value != "" {
			n, err = strconv.Atoi(value)
		}
		if err == nil && n >= 1 && n <= maxNumber {
			return n, nil
		}
		ui.PrintInfo(fmt.Sprintf("Enter a number from 1 to %d.", maxNumber))
	}
}

func readGroupMessage(number int, message string) (string, error) {
	fmt.Printf("Group %d message: %s\n", number, message)
	for {
		value, err := ui.ReadLine("New single-line message (Enter keeps current; 0 cancels):")
		if err != nil || value == "0" {
			return "", fmt.Errorf("editing cancelled")
		}
		if value != "" {
			message = value
		}
		if strings.TrimSpace(message) != "" {
			return message, nil
		}
		ui.PrintInfo("A commit message is required.")
	}
}
