package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const openCodeCLILowReasoningVariant = "low"
const OpenCodeCLIAgentInstructions = "Generate only the requested output from the supplied diff. Never use tools."
const OpenCodeCLIInstructions = "Do not use tools. Do not include reasoning, analysis, or commentary. Return only the requested output."

// A private server applies these permissions without changing the user's service.
const openCodeCLIConfig = `{"snapshots":false,"agents":{"yawn":{"mode":"primary","system":"` + OpenCodeCLIAgentInstructions + `","permissions":[{"action":"*","resource":"*","effect":"deny"}]}}}`

type openCodeCLIClient struct {
	model string
}

type openCodeCLIEvent struct {
	Type  string `json:"type"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Part struct {
		Type  string `json:"type"`
		Text  string `json:"text"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"part"`
}

func newOpenCodeCLIClient(model string) *openCodeCLIClient {
	return &openCodeCLIClient{model: model}
}

func (c *openCodeCLIClient) GenerateCommitMessageStream(ctx context.Context, systemPrompt, userContent string) (Stream, error) {
	cmd := exec.CommandContext(ctx, "opencode", openCodeCLIArgs(c.model)...)
	cmd.Env = append(os.Environ(), "OPENCODE_CONFIG_CONTENT="+openCodeCLIConfig)
	prompt := openCodeCLIPrompt(systemPrompt, userContent)
	cmd.Stdin = strings.NewReader(prompt)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to capture opencode output: %w", err)
	}
	cmd.WaitDelay = 250 * time.Millisecond
	terminate := providerTerminator(cmd)
	cmd.Cancel = func() error {
		_ = stdout.Close()
		return terminate()
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, openCodeCLICommandError(err, stderr.String())
	}

	return providerStream{ctx, func(emit func(string)) error {
		scanErr := scanOpenCodeCLIOutput(stdout, emit)
		if scanErr != nil {
			_ = cmd.Cancel()
		}
		waitErr := cmd.Wait()
		if scanErr != nil {
			return scanErr
		}
		if waitErr != nil {
			return openCodeCLICommandError(waitErr, stderr.String())
		}
		return nil
	}}, nil
}

func openCodeCLIArgs(model string) []string {
	if !strings.Contains(model, "#") {
		model += "#" + openCodeCLILowReasoningVariant
	}
	return []string{
		"run",
		"--standalone",
		"--agent", "yawn",
		"--model", model,
		"--format", "json",
	}
}

func openCodeCLIPrompt(systemPrompt, userContent string) string {
	parts := []string{
		strings.TrimSpace(systemPrompt),
		OpenCodeCLIInstructions,
		strings.TrimSpace(userContent),
	}
	return strings.Join(parts, "\n\n")
}

func scanOpenCodeCLIOutput(output io.Reader, emit func(string)) error {
	scanner := bufio.NewScanner(output)
	scanner.Buffer(nil, 1024*1024)
	for scanner.Scan() {
		text, err := parseOpenCodeCLIEvent(scanner.Bytes())
		if err != nil {
			return err
		}
		if text != "" {
			emit(text)
		}
	}
	return scanner.Err()
}

func parseOpenCodeCLIEvent(line []byte) (string, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return "", nil
	}

	var event openCodeCLIEvent
	if err := json.Unmarshal(line, &event); err != nil {
		return "", fmt.Errorf("failed to parse opencode JSON output: %w", err)
	}
	if event.Error != nil {
		return "", fmt.Errorf("opencode error: %s", event.Error.Message)
	}
	if event.Part.Error != nil {
		return "", fmt.Errorf("opencode error: %s", event.Part.Error.Message)
	}
	if event.Type == "text" && event.Part.Type == "text" {
		return event.Part.Text, nil
	}
	return "", nil
}

func openCodeCLICommandError(err error, stderr string) error {
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		return err
	}
	return fmt.Errorf("opencode run failed: %w: %s", err, detail)
}
