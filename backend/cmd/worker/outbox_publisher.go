package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultOutboxPublisherInterval = time.Second
	defaultOutboxPublisherBatch    = 100
)

type OutboxPublisher struct {
	pool      *pgxpool.Pool
	logger    *slog.Logger
	interval  time.Duration
	batchSize int
}

type outboxDispatch struct {
	OutboxID int64
	JobID    int64
	Topic    string
}

func newOutboxPublisher(pool *pgxpool.Pool, logger *slog.Logger) *OutboxPublisher {
	if logger == nil {
		logger = slog.Default()
	}

	return &OutboxPublisher{
		pool:      pool,
		logger:    logger,
		interval:  defaultOutboxPublisherInterval,
		batchSize: defaultOutboxPublisherBatch,
	}
}

func (p *OutboxPublisher) Run(ctx context.Context) {
	if p == nil {
		return
	}

	p.enqueueAndLog(ctx)

	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.enqueueAndLog(ctx)
		}
	}
}

func (p *OutboxPublisher) enqueueAndLog(ctx context.Context) {
	dispatches, err := p.EnqueueDue(ctx)
	if err != nil {
		p.logger.WarnContext(ctx, "outbox_publish_failed", "error", err)
		return
	}
	if len(dispatches) == 0 {
		return
	}

	p.logger.InfoContext(ctx, "outbox_dispatched", "count", len(dispatches))
	for _, dispatch := range dispatches {
		p.logger.InfoContext(ctx, "outbox_dispatch_enqueued",
			"outbox_id", dispatch.OutboxID,
			"job_id", dispatch.JobID,
			"topic", dispatch.Topic,
		)
	}
}

func (p *OutboxPublisher) EnqueueDue(ctx context.Context) ([]outboxDispatch, error) {
	if p == nil || p.pool == nil {
		return nil, fmt.Errorf("outbox publisher database pool is nil")
	}
	batchSize := p.batchSize
	if batchSize <= 0 {
		batchSize = defaultOutboxPublisherBatch
	}

	rows, err := p.pool.Query(ctx, `
		SELECT outbox_id, job_id, topic
		FROM enqueue_unpublished_alert_outbox($1)
	`, batchSize)
	if err != nil {
		return nil, fmt.Errorf("enqueue unpublished alert outbox: %w", err)
	}
	defer rows.Close()

	dispatches := []outboxDispatch{}
	for rows.Next() {
		var dispatch outboxDispatch
		if err := rows.Scan(&dispatch.OutboxID, &dispatch.JobID, &dispatch.Topic); err != nil {
			return nil, fmt.Errorf("scan outbox dispatch: %w", err)
		}
		dispatches = append(dispatches, dispatch)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate outbox dispatches: %w", err)
	}

	return dispatches, nil
}
