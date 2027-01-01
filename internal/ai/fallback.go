package ai

import (
	"context"
	"fmt"
)

type fallbackClient struct {
	primary    Client
	fallback   func() (Client, error)
	onFallback func(error)
}

type fallbackStream struct {
	primary  Stream
	fallback func(error) (Stream, error)
}

type backupStream struct {
	stream     Stream
	primaryErr error
}

func (s backupStream) Collect(onChunk func(string)) (string, error) {
	message, err := s.stream.Collect(onChunk)
	if err != nil {
		return "", fallbackError(s.primaryErr, err)
	}
	return message, nil
}

func fallbackError(primary, fallback error) error {
	return fmt.Errorf("primary provider failed: %v; fallback provider failed: %w", primary, fallback)
}

func (c *fallbackClient) GenerateCommitMessageStream(ctx context.Context, systemPrompt, userContent string) (Stream, error) {
	primaryStream, err := c.primary.GenerateCommitMessageStream(ctx, systemPrompt, userContent)
	if err != nil {
		return c.startFallback(ctx, systemPrompt, userContent, err)
	}
	return &fallbackStream{
		primary: primaryStream,
		fallback: func(err error) (Stream, error) {
			return c.startFallback(ctx, systemPrompt, userContent, err)
		},
	}, nil
}

func (c *fallbackClient) startFallback(ctx context.Context, systemPrompt, userContent string, primaryErr error) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.onFallback != nil {
		c.onFallback(primaryErr)
	}
	fallback, err := c.fallback()
	if err == nil {
		var stream Stream
		stream, err = fallback.GenerateCommitMessageStream(ctx, systemPrompt, userContent)
		if err == nil {
			return backupStream{stream: stream, primaryErr: primaryErr}, nil
		}
	}
	return nil, fallbackError(primaryErr, err)
}

func (s *fallbackStream) Collect(onChunk func(string)) (string, error) {
	emitted := false
	message, err := s.primary.Collect(func(chunk string) {
		if onChunk != nil {
			emitted = true
			onChunk(chunk)
		}
	})
	if err == nil {
		return message, nil
	}
	if emitted {
		return "", err
	}
	stream, fallbackErr := s.fallback(err)
	if fallbackErr != nil {
		return "", fallbackErr
	}
	return stream.Collect(onChunk)
}
