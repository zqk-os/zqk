package query

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/zqk-os/zqk/pkg/traversal"
)

// StreamQueryResult writes portable header/chunk/trailer NDJSON envelopes for a query result.
// Uses bounded-buffer backpressure from pkg/traversal.StreamProducer (C_cap × B = O(1) memory).
func StreamQueryResult(
	ctx context.Context,
	w io.Writer,
	queryText string,
	result *traversal.QueryResult,
	chunkSize int,
	bufferCapacity int,
	plan ...*traversal.PhysicalPlan,
) error {
	if w == nil {
		return fmt.Errorf("nil writer")
	}
	if result == nil {
		result = &traversal.QueryResult{}
	}
	if chunkSize <= 0 {
		chunkSize = traversal.DefaultStreamChunkSize
	}
	if bufferCapacity <= 0 {
		bufferCapacity = traversal.DefaultStreamBufferCapacity
	}

	header := traversal.HeaderFromQueryResult(queryText, result)
	if len(plan) > 0 && plan[0] != nil {
		header.Plan = plan[0]
	}
	return traversal.StreamRecordsToWriter(ctx, w, header, result.Rows, chunkSize, bufferCapacity)
}

// VerifyPortableStream fail-closed validates a portable NDJSON envelope stream.
// Missing EOS_FINALIZED yields ErrStreamTruncated; count/checksum mismatch yields
// ErrStreamChecksumMismatch.
func VerifyPortableStream(r io.Reader) error {
	if r == nil {
		return fmt.Errorf("%w: nil reader", traversal.ErrStreamTruncated)
	}

	frames, err := decodePortableFrames(r)
	if err != nil {
		return err
	}

	ch := make(chan traversal.StreamFrame, len(frames)+1)
	for _, frame := range frames {
		ch <- frame
	}
	close(ch)

	consumer := traversal.NewStreamConsumer()
	_, err = consumer.Consume(context.Background(), ch)
	return err
}

func decodePortableFrames(r io.Reader) ([]traversal.StreamFrame, error) {
	scanner := bufio.NewScanner(r)
	const maxFrameBytes = 4 * 1024 * 1024
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, maxFrameBytes)

	frames := make([]traversal.StreamFrame, 0)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var pf traversal.PortableFrame
		if err := json.Unmarshal(line, &pf); err != nil {
			return nil, fmt.Errorf("%w: malformed portable frame: %v", traversal.ErrStreamTruncated, err)
		}
		frame, err := traversal.PortableFrameToStream(pf)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", traversal.ErrStreamTruncated, err)
	}
	return frames, nil
}
