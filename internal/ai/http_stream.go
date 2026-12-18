package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

const maxErrorBodyBytes = 4096

var jsonStreamHTTPClient = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}

func startJSONStream(ctx context.Context, endpoint, apiKey string, payload geminiChatRequest) (Stream, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := jsonStreamHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return nil, statusError{StatusCode: resp.StatusCode, Body: string(body)}
	}

	return providerStream{ctx, func(emit func(string)) error {
		defer func() { _ = resp.Body.Close() }()
		return scanSSE(resp.Body, emit)
	}}, nil
}

func scanSSE(body io.Reader, emit func(string)) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, 1024*1024)
	for scanner.Scan() {
		data, ok := bytes.CutPrefix(bytes.TrimSpace(scanner.Bytes()), []byte("data:"))
		if !ok {
			continue
		}
		data = bytes.TrimSpace(data)
		if string(data) == "[DONE]" {
			return nil
		}
		text, done, err := parseGeminiChatEvent(data)
		if err != nil {
			return err
		}
		if text != "" {
			emit(text)
		}
		if done {
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}
