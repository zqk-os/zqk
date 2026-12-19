package query

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/zqk-os/zqk/pkg/traversal"
)

const planOnlyPropertyHeaderSep = "."

// StreamQueryResult writes portable header/chunk/trailer NDJSON envelopes for a query result.
// Uses bounded-buffer backpressure from pkg/traversal.StreamProducer (C_cap × B = O(1) memory).
// Optional plan embeds physical_plan in the header (for --explain --format stream).
func StreamQueryResult(
	ctx context.Context,
	w io.Writer,
	queryText string,
	result *traversal.QueryResult,
	chunkSize int,
	bufferCapacity int,
	plan ...*traversal.PhysicalPlan,
) error {
	return streamQueryResult(ctx, w, queryText, result, chunkSize, bufferCapacity, plan, nil)
}

// StreamQueryResultAnalyze writes portable stream envelopes with ExplainAnalyzeReport
// fields (physical_plan, rows_returned, elapsed_ms, operators) embedded in the header.
func StreamQueryResultAnalyze(
	ctx context.Context,
	w io.Writer,
	queryText string,
	result *traversal.QueryResult,
	chunkSize int,
	bufferCapacity int,
	report *ExplainAnalyzeReport,
) error {
	return streamQueryResult(ctx, w, queryText, result, chunkSize, bufferCapacity, nil, report)
}

func streamQueryResult(
	ctx context.Context,
	w io.Writer,
	queryText string,
	result *traversal.QueryResult,
	chunkSize int,
	bufferCapacity int,
	plan []*traversal.PhysicalPlan,
	report *ExplainAnalyzeReport,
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
	if report != nil {
		if report.Plan != nil {
			header.Plan = report.Plan
		}
		rows := report.RowsReturned
		elapsed := report.ElapsedMs
		header.RowsReturned = &rows
		header.ElapsedMs = &elapsed
		header.Operators = headerOperatorsFromReport(report.Operators)
	} else if len(plan) > 0 && plan[0] != nil {
		header.Plan = plan[0]
	}
	return traversal.StreamRecordsToWriter(ctx, w, header, result.Rows, chunkSize, bufferCapacity)
}

// writeStreamExplainPlan emits a portable header/trailer stream with physical_plan
// and no result chunks. Callers must plan without executing.
func writeStreamExplainPlan(
	ctx context.Context,
	w io.Writer,
	queryText string,
	ast *traversal.QueryAST,
	plan *traversal.PhysicalPlan,
) error {
	if plan == nil {
		return fmt.Errorf("query planning failed: physical plan is nil")
	}
	return StreamQueryResult(
		ctx,
		w,
		queryText,
		planOnlyStreamResult(ast),
		traversal.DefaultStreamChunkSize,
		traversal.DefaultStreamBufferCapacity,
		plan,
	)
}

func planOnlyStreamResult(ast *traversal.QueryAST) *traversal.QueryResult {
	result := &traversal.QueryResult{}
	if ast == nil {
		return result
	}
	headers := make([]string, 0, len(ast.Returns))
	for _, ret := range ast.Returns {
		headers = append(headers, planOnlyHeaderName(ret))
	}
	result.Headers = headers
	return result
}

func planOnlyHeaderName(ret traversal.ProjectionItem) string {
	if ret.Alias != "" {
		return ret.Alias
	}
	if ret.Property != "" {
		return ret.Variable + planOnlyPropertyHeaderSep + ret.Property
	}
	if ret.Variable != "" {
		return ret.Variable
	}
	return ret.Expression
}

func headerOperatorsFromReport(ops []OperatorActual) []traversal.HeaderOperatorActual {
	if len(ops) == 0 {
		return nil
	}
	out := make([]traversal.HeaderOperatorActual, 0, len(ops))
	for _, op := range ops {
		out = append(out, traversal.HeaderOperatorActual{
			OpType:    op.OpType,
			ID:        op.ID,
			Rows:      op.Rows,
			ElapsedMs: op.ElapsedMs,
		})
	}
	return out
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
