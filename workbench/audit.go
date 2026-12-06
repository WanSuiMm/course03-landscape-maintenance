package workspace

import (
	"context"
	"strconv"
	"time"

	api "creatordesk.local/workspace/api"
)

type auditActorKey struct{}

// WithAuditActor attaches a server-verified account ID, never a renderer-supplied ID.
func WithAuditActor(ctx context.Context, accountID int64) context.Context {
	return context.WithValue(ctx, auditActorKey{}, accountID)
}

func (l *Landscape) writeOrder(ctx context.Context, query string, args ...any) (*api.Record, error) {
	actor, _ := ctx.Value(auditActorKey{}).(int64)
	if actor <= 0 {
		return scanWorkOrderRecord(l.db.QueryRow(ctx, query, args...))
	}
	tx, err := l.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	if _, err := tx.Exec(ctx, "SELECT pg_catalog.set_config('course03.audit_actor', $1, true)", strconv.FormatInt(actor, 10)); err != nil {
		return nil, err
	}
	record, err := scanWorkOrderRecord(tx.QueryRow(ctx, query, args...))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return record, nil
}
