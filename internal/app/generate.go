package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Mayurifag/yawn/internal/ai"
	"github.com/Mayurifag/yawn/internal/ui"
)

const maxCommitGenRetries = 3

type generationKind int

const (
	commitMessage generationKind = iota
	commitGroups
)

var errRequestTimeout = errors.New("request timeout")

func (a *App) newAIClient() (ai.Client, error) {
	return ai.NewClient(a.Config, func(err error) {
		provider := a.Config.GetFallbackProvider()
		ui.PrintInfo(fmt.Sprintf("Primary provider failed: %v", err))
		ui.PrintInfo(fmt.Sprintf("Trying fallback provider: %s/%s", provider, a.Config.GetProviderConfig(provider).Model))
	})
}

func (a *App) doGenerateStream(ctx context.Context, aiClient ai.Client, kind generationKind, diff string) (string, error) {
	prompt, status := a.Config.Prompt, "Generating commit message"
	if kind == commitGroups {
		prompt, status = GroupPrompt(prompt), "Grouping staged changes"
	}
	spinner := ui.StartSpinner(status)
	stream, err := aiClient.GenerateCommitMessageStream(ctx, prompt, diff)
	var message string
	if err != nil {
		ui.StopSpinner(spinner)
	} else if kind == commitGroups {
		message, err = stream.Collect(nil)
		ui.StopSpinner(spinner)
	} else {
		ui.StopSpinner(spinner)
		ui.PrintInfo("Generated commit message:")
		message, err = stream.Collect(func(chunk string) { fmt.Print(chunk) })
		fmt.Println()
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("provider request timed out after %s: %w: %w", a.Config.GetRequestTimeout(), errRequestTimeout, err)
		}
		return "", fmt.Errorf("generating commit message: %w", err)
	}
	return message, nil
}

func (a *App) generate(ctx context.Context, aiClient ai.Client, kind generationKind, diff string) (string, error) {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	for attempt := 1; ; attempt++ {
		msg, err := a.doGenerateStream(ctx, aiClient, kind, diff)
		if err == nil {
			return msg, ctx.Err()
		}
		if attempt == maxCommitGenRetries || ctx.Err() != nil || !ai.IsTransientError(err) {
			return msg, err
		}
		pause := time.Duration(attempt) * time.Second
		ui.PrintInfo(fmt.Sprintf("Retrying in %s... (attempt %d/%d)", pause, attempt+1, maxCommitGenRetries))
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}
