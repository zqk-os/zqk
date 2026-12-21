package llm

import (
	"context"
	"errors"
	"testing"
	"time"
)

type releaseCoverageStreamClient struct {
	StaticMockClient
	chunks []StreamChunk
	err    error
}

func (c *releaseCoverageStreamClient) StreamChatCompletion(ctx context.Context, req ChatCompletionRequest) (<-chan StreamChunk, error) {
	if c.err != nil {
		return nil, c.err
	}
	ch := make(chan StreamChunk, len(c.chunks))
	for _, chunk := range c.chunks {
		ch <- chunk
	}
	close(ch)
	return ch, nil
}

func collectReleaseStream(t *testing.T, ch <-chan StreamChunk) []StreamChunk {
	t.Helper()
	var got []StreamChunk
	timeout := time.After(5 * time.Second)
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				return got
			}
			got = append(got, chunk)
		case <-timeout:
			t.Fatal("stream did not close")
		}
	}
}

func TestReleaseCoverageExtraResilientStream(t *testing.T) {
	primary := &releaseCoverageStreamClient{chunks: []StreamChunk{{Delta: "hello"}, {Delta: " world", Done: true}}}
	client := NewResilientClient(primary, nil, time.Second)
	client.provider = "local"
	ch, err := client.StreamChatCompletion(context.Background(), ChatCompletionRequest{})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	got := collectReleaseStream(t, ch)
	if len(got) != 2 || got[0].Delta != "hello" || got[1].Delta != " world" || !got[1].Done {
		t.Fatalf("stream chunks = %+v", got)
	}

	failing := &releaseCoverageStreamClient{chunks: []StreamChunk{{Delta: "partial"}, {Err: errors.New("stream interrupted")}}}
	client = NewResilientClient(failing, nil, time.Second)
	ch, err = client.StreamChatCompletion(context.Background(), ChatCompletionRequest{})
	if err != nil {
		t.Fatalf("stream with chunk error: %v", err)
	}
	got = collectReleaseStream(t, ch)
	if len(got) != 2 || got[1].Err == nil {
		t.Fatalf("stream chunks with error = %+v", got)
	}

	startErr := errors.New("connection refused")
	client = NewResilientClient(&releaseCoverageStreamClient{err: startErr}, nil, time.Second)
	client.endpoint = "http://127.0.0.1:1"
	if _, err := client.StreamChatCompletion(context.Background(), ChatCompletionRequest{}); err == nil {
		t.Fatal("stream start failure succeeded")
	} else {
		var serverErr *ServerNotListeningError
		if !errors.As(err, &serverErr) {
			t.Fatalf("stream start failure = %v", err)
		}
	}

	client = NewResilientClient(StaticMockClient{}, nil, time.Second)
	if _, err := client.StreamChatCompletion(context.Background(), ChatCompletionRequest{}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("non-streaming primary error = %v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	client = NewResilientClient(primary, nil, time.Second)
	ch, err = client.StreamChatCompletion(cancelled, ChatCompletionRequest{})
	if err == nil {
		collectReleaseStream(t, ch)
	}
}
