package storage

import (
	"context"
	"strings"

	"github.com/zqk-os/zqk/pkg/storage/filecas"
)

// CASIndexInvalidationTarget captures the minimal in-memory CAS index operations
// needed by CASIndexInvalidationSubscriber.
type CASIndexInvalidationTarget interface {
	GetKind() string
	GetKindDir() string
	RemoveIndexMappingInMemory(objectID string)
	SetIndexMappingInMemory(objectID, hash string, bucketDir ...string)
}

// CASIndexInvalidationSubscriber listens for mutation events on the InvalidationShockwaveBus
// and immediately updates the in-memory CAS index for the corresponding kind.
// TRACK: follow-up in kernel backlog
type CASIndexInvalidationSubscriber struct {
	cas CASIndexInvalidationTarget
}

// NewCASIndexInvalidationSubscriber creates a new subscriber for the given CAS instance.
func NewCASIndexInvalidationSubscriber(cas CASIndexInvalidationTarget) *CASIndexInvalidationSubscriber {
	if isNilCASIndexTarget(cas) {
		return &CASIndexInvalidationSubscriber{}
	}
	return &CASIndexInvalidationSubscriber{cas: cas}
}

func isNilCASIndexTarget(target CASIndexInvalidationTarget) bool {
	if target == nil {
		return true
	}
	if typed, ok := target.(*filecas.ContentAddressableStorage); ok {
		return typed == nil
	}
	return false
}

// HandleMutation updates the in-memory CAS index upon receiving an object mutation event.
func (s *CASIndexInvalidationSubscriber) HandleMutation(ctx context.Context, event MutationEvent) error {
	if s.cas == nil {
		return nil
	}
	if event.Kind != "" && !strings.EqualFold(s.cas.GetKind(), event.Kind) {
		return nil
	}
	if event.Path != "" && s.cas.GetKindDir() != "" && !strings.HasPrefix(event.Path, s.cas.GetKindDir()) {
		return nil
	}
	switch event.Op {
	case MutationOpDelete:
		s.cas.RemoveIndexMappingInMemory(event.ID)
	case MutationOpPut:
		if event.NewHash != "" && filecas.CasHashFilenameRe.MatchString(event.NewHash+".yaml") {
			s.cas.SetIndexMappingInMemory(event.ID, event.NewHash)
		}
	}
	return nil
}
