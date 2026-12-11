package messaging

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ahmed-wassim/wassimo-order/internal/events"
)

const (
	outboxPoll     = time.Second
	outboxClaimTTL = 30
)

type outboxRow struct {
	ID            int64
	EventID       string
	EventType     string
	Payload       []byte
	CorrelationID string
	Producer      string
	OccurredAt    time.Time
}

func RunPublisher(ctx context.Context, url string, pool *pgxpool.Pool) {
	for {
		if ctx.Err() != nil {
			return
		}
		if err := publishPending(ctx, url, pool); err != nil {
			log.Printf("outbox: publish batch failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(outboxPoll):
		}
	}
}

func publishPending(ctx context.Context, url string, pool *pgxpool.Pool) error {
	rows, err := claimOutbox(ctx, pool, 20)
	if err != nil || len(rows) == 0 {
		return err
	}

	conn, err := amqp.Dial(url)
	if err != nil {
		releaseClaims(ctx, pool, rows)
		return err
	}
	defer conn.Close()

	ch, err := conn.Channel()
	if err != nil {
		releaseClaims(ctx, pool, rows)
		return err
	}
	defer ch.Close()

	if err := ch.ExchangeDeclare(ExchangeName, "topic", true, false, false, false, nil); err != nil {
		releaseClaims(ctx, pool, rows)
		return err
	}
	if err := ch.Confirm(false); err != nil {
		releaseClaims(ctx, pool, rows)
		return err
	}

	for _, row := range rows {
		body, err := json.Marshal(map[string]any{
			"event_id":       row.EventID,
			"event_type":     row.EventType,
			"version":        events.EventVersion1,
			"occurred_at":    row.OccurredAt.UTC().Format(time.RFC3339),
			"correlation_id": row.CorrelationID,
			"producer":       row.Producer,
			"payload":        json.RawMessage(row.Payload),
		})
		if err != nil {
			markOutboxFailed(ctx, pool, row.ID, err.Error())
			continue
		}
		confirmation, err := ch.PublishWithDeferredConfirmWithContext(ctx,
			ExchangeName, row.EventType, false, false, amqp.Publishing{
				ContentType:  "application/json",
				DeliveryMode: amqp.Persistent,
				MessageId:    row.EventID,
				Body:         body,
			})
		if err != nil {
			markOutboxFailed(ctx, pool, row.ID, err.Error())
			continue
		}
		acked, err := confirmation.WaitContext(ctx)
		if err != nil {
			markOutboxFailed(ctx, pool, row.ID, err.Error())
			continue
		}
		if !acked {
			markOutboxFailed(ctx, pool, row.ID, "broker nacked the event")
			continue
		}
		if _, err := pool.Exec(ctx,
			`UPDATE order_outbox SET published_at=NOW(), claimed_at=NULL,
			        attempts=attempts+1, last_error=NULL
			 WHERE id=$1`, row.ID); err != nil {
			log.Printf("outbox: mark published id=%d: %v", row.ID, err)
		}
	}
	return nil
}

func claimOutbox(ctx context.Context, pool *pgxpool.Pool, limit int) ([]outboxRow, error) {
	rows, err := pool.Query(ctx,
		`UPDATE order_outbox SET claimed_at=NOW()
		 WHERE id IN (
		     SELECT id FROM order_outbox
		     WHERE published_at IS NULL
		       AND (claimed_at IS NULL OR claimed_at < NOW() - ($2 * INTERVAL '1 second'))
		     ORDER BY id
		     LIMIT $1
		     FOR UPDATE SKIP LOCKED
		 )
		 RETURNING id, event_id::text, event_type, payload, correlation_id,
		           producer, occurred_at`,
		limit, outboxClaimTTL,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []outboxRow{}
	for rows.Next() {
		var row outboxRow
		if err := rows.Scan(&row.ID, &row.EventID, &row.EventType, &row.Payload,
			&row.CorrelationID, &row.Producer, &row.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func releaseClaims(ctx context.Context, pool *pgxpool.Pool, rows []outboxRow) {
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	_, _ = pool.Exec(ctx, `UPDATE order_outbox SET claimed_at=NULL WHERE id = ANY($1)`, ids)
}

func markOutboxFailed(ctx context.Context, pool *pgxpool.Pool, id int64, message string) {
	_, _ = pool.Exec(ctx,
		`UPDATE order_outbox SET claimed_at=NULL, attempts=attempts+1, last_error=$2
		 WHERE id=$1`, id, message)
}
