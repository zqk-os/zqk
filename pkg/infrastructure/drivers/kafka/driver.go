package kafka

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/logging"
)

// KafkaSpine is a stub implementation of the SpinalSpine interface.
type KafkaSpine struct {
	endpoint string
	creds    string
}

// NewKafkaSpine creates a new KafkaSpine.
func NewKafkaSpine(ctx context.Context, endpoint string, creds string) (infrastructure.SpinalSpine, error) {
	endpoint, err := validateKafkaEndpoint(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	logging.LogSwallowedError(fmt.Errorf("engaging Kafka spine at %s", endpoint))
	return &KafkaSpine{
		endpoint: endpoint,
		creds:    creds,
	}, nil
}

func checkKafkaSpineReady(ctx context.Context, isNil bool, nilMsg string) error {
	if isNil {
		return fmt.Errorf("%s", nilMsg)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (s *KafkaSpine) checkReady(ctx context.Context) error {
	return checkKafkaSpineReady(ctx, s == nil, "kafka spine is nil")
}

func (s *KafkaSpine) Publish(ctx context.Context, event infrastructure.Event) error {
	if err := s.checkReady(ctx); err != nil {
		return err
	}
	// In a real implementation, this would use sarama or segmentio/kafka-go
	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("[KAFKA PROXY] Publishing event %s (%s) to %s\n", event.ObjectID, event.Op, s.endpoint)).Log()
	return nil
}

func (s *KafkaSpine) Subscribe(ctx context.Context, kind string, handler infrastructure.Handler) error {
	if err := s.checkReady(ctx); err != nil {
		return err
	}
	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("[KAFKA PROXY] Subscribing to kind %s on %s\n", kind, s.endpoint)).Log()
	return nil
}

func (s *KafkaSpine) Replay(ctx context.Context, appliedSeq int64, handler infrastructure.Handler) error {
	if err := s.checkReady(ctx); err != nil {
		return err
	}
	if appliedSeq < 0 {
		return fmt.Errorf("appliedSeq cannot be negative: %d", appliedSeq)
	}
	return nil
}

func (s *KafkaSpine) Close() error {
	if s == nil {
		return nil
	}
	logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Info(fmt.Sprintf("[KAFKA PROXY] Closing connection to %s\n", s.endpoint)).Log()
	return nil
}

func init() {
	infrastructure.GetRegistry().RegisterDriver("kafka", NewKafkaSpine)
}

func validateKafkaEndpoint(ctx context.Context, endpoint string) (string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return endpoint, err
		}
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return endpoint, fmt.Errorf("kafka endpoint is required")
	}
	return endpoint, nil
}
