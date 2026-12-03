package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	outboxPoll     = time.Second
	outboxClaimTTL = 30 // seconds; stale claims are retried after this
)

type outboxRow struct {
	ID            int64
	EventID       string
	EventType     string
	Payload       []byte
	CorrelationID string
	Producer      string
	OccurredAt    time.Time
	Attempts      int
}

type outboxEnvelope struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	Version       string          `json:"version"`
	OccurredAt    string          `json:"occurred_at"`
	CorrelationID string          `json:"correlation_id"`
	Producer      string          `json:"producer"`
	Payload       json.RawMessage `json:"payload"`
}

// RunPublisher drains order_outbox into the shared topic exchange. It runs
// beside the payment consumer; the two share the broker but not a queue.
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
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	conn, err := amqp.Dial(url)
	if err != nil {
		releaseClaims(ctx, pool, rows)
		return fmt.Errorf("dial broker: %w", err)
	}
	defer conn.Close()

	ch, err := conn.Channel()
	if err != nil {
		releaseClaims(ctx, pool, rows)
		return fmt.Errorf("open channel: %w", err)
	}
	defer ch.Close()

	if err := ch.ExchangeDeclare(ExchangeName, "topic", true, false, false, false, nil); err != nil {
		releaseClaims(ctx, pool, rows)
		return fmt.Errorf("declare exchange: %w", err)
	}
	if err := ch.Confirm(false); err != nil {
		releaseClaims(ctx, pool, rows)
		return fmt.Errorf("enable confirms: %w", err)
	}

	for _, row := range rows {
		body, err := envelopeBody(row)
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
		if err := markPublished(ctx, pool, row.ID); err != nil {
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
		           producer, occurred_at, attempts`,
		limit, outboxClaimTTL,
	)
	if err != nil {
		return nil, fmt.Errorf("claim outbox: %w", err)
	}
	defer rows.Close()

	out := []outboxRow{}
	for rows.Next() {
		var row outboxRow
		if err := rows.Scan(&row.ID, &row.EventID, &row.EventType, &row.Payload,
			&row.CorrelationID, &row.Producer, &row.OccurredAt, &row.Attempts); err != nil {
			return nil, fmt.Errorf("scan outbox: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func releaseClaims(ctx context.Context, pool *pgxpool.Pool, rows []outboxRow) {
	for _, row := range rows {
		if _, err := pool.Exec(ctx,
			`UPDATE order_outbox SET claimed_at=NULL WHERE id=$1`, row.ID); err != nil {
			log.Printf("outbox: release claim id=%d: %v", row.ID, err)
		}
	}
}

func markPublished(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	_, err := pool.Exec(ctx,
		`UPDATE order_outbox SET published_at=NOW(), claimed_at=NULL,
		        attempts=attempts+1, last_error=NULL
		 WHERE id=$1`, id)
	return err
}

func markOutboxFailed(ctx context.Context, pool *pgxpool.Pool, id int64, message string) {
	if len(message) > 500 {
		message = message[:500]
	}
	if _, err := pool.Exec(ctx,
		`UPDATE order_outbox SET claimed_at=NULL, attempts=attempts+1, last_error=$2
		 WHERE id=$1`, id, message); err != nil {
		log.Printf("outbox: mark failed id=%d: %v", id, err)
	}
}

func envelopeBody(row outboxRow) ([]byte, error) {
	return json.Marshal(outboxEnvelope{
		EventID:       row.EventID,
		EventType:     row.EventType,
		Version:       EventVersion1,
		OccurredAt:    row.OccurredAt.UTC().Format(time.RFC3339),
		CorrelationID: row.CorrelationID,
		Producer:      row.Producer,
		Payload:       json.RawMessage(row.Payload),
	})
}
