package graph

import (
	"context"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
)

const (
	queryAcquireLock = `
		MERGE (l:Lock {id: $resourceID})
		ON CREATE SET l.owner = $ownerID, l.expiresAt = $expiresAt
		ON MATCH SET l.owner = CASE WHEN l.expiresAt < $now THEN $ownerID ELSE l.owner END,
					 l.expiresAt = CASE WHEN l.expiresAt < $now THEN $expiresAt ELSE l.expiresAt END
		WITH l
		RETURN l.owner = $ownerID AS acquired
	`
	queryReleaseLock = `
		MATCH (l:Lock {id: $resourceID, owner: $ownerID})
		DELETE l
	`
)

type graphStateLocker struct {
	pool    provider.ConnectionPool
	ownerID string
}

// NewGraphStateLocker creates a StateLocker backed by the graph database.
func NewGraphStateLocker(pool provider.ConnectionPool, ownerID string) StateLocker {
	return &graphStateLocker{
		pool:    pool,
		ownerID: ownerID,
	}
}

func (l *graphStateLocker) Lock(ctx context.Context, resourceID string, lockTTL time.Duration, waitTimeout time.Duration) (func() error, error) {
	deadline := time.Now().Add(waitTimeout)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		acquired, err := l.tryAcquire(ctx, resourceID, lockTTL)
		if err != nil {
			return nil, err
		}
		if acquired {
			// Return a release function
			return func() error {
				return l.release(ctx, resourceID)
			}, nil
		}

		if time.Now().After(deadline) {
			return nil, ErrLockTimeout
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			// Retry
		}
	}
}

func (l *graphStateLocker) withConnection(ctx context.Context, fn func(provider.GraphConnection) error) (err error) {
	conn, err := l.pool.GetConnection(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if retErr := l.pool.ReturnConnection(conn); retErr != nil {
			if err == nil {
				err = retErr
			} else {
				logging.LogSwallowedError(retErr)
			}
		}
	}()
	return fn(conn)
}

func (l *graphStateLocker) tryAcquire(ctx context.Context, resourceID string, lockTTL time.Duration) (bool, error) {
	var acquired bool
	err := l.withConnection(ctx, func(conn provider.GraphConnection) error {
		now := time.Now().UnixNano()
		expiresAt := time.Now().Add(lockTTL).UnixNano()

		query := provider.Query{
			Language: provider.QueryLanguageCypher,
			Query:    queryAcquireLock,
			Params: map[string]any{
				"resourceID": resourceID,
				"ownerID":    l.ownerID,
				"now":        now,
				"expiresAt":  expiresAt,
			},
		}

		result, execErr := conn.ExecuteQuery(ctx, query)
		if execErr != nil {
			return execErr
		}

		var extractErr error
		acquired, extractErr = result.ExtractBooleanField("acquired")
		return extractErr
	})
	return acquired, err
}

func (l *graphStateLocker) release(ctx context.Context, resourceID string) error {
	return l.withConnection(ctx, func(conn provider.GraphConnection) error {
		query := provider.Query{
			Language: provider.QueryLanguageCypher,
			Query:    queryReleaseLock,
			Params: map[string]any{
				"resourceID": resourceID,
				"ownerID":    l.ownerID,
			},
		}

		_, err := conn.ExecuteQuery(ctx, query)
		return err
	})
}
