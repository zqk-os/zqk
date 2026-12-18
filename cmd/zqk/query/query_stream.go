package query

import (
	"context"

	"github.com/zqk-os/zqk/pkg/traversal"
)

// ConsumeZPARQLResultStream drains a ZPARQL result envelope stream and enforces
// fail-closed EOS_FINALIZED / checksum / sequence integrity (SPEC-ZPARQL-RESULT-STREAMING).
func ConsumeZPARQLResultStream(ctx context.Context, frames <-chan traversal.StreamFrame) (*traversal.ConsumedResult, error) {
	return traversal.NewStreamConsumer().Consume(ctx, frames)
}

// DecodePortableStreamFrame validates and decodes one portable wire envelope frame.
func DecodePortableStreamFrame(raw []byte) (traversal.StreamFrame, error) {
	return traversal.DecodePortableFrame(raw)
}

// EncodePortableStreamFrame encodes a StreamFrame into the portable SPEC wire format.
func EncodePortableStreamFrame(frame traversal.StreamFrame) ([]byte, error) {
	return traversal.EncodePortableFrame(frame)
}
