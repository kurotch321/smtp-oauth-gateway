package mailqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Message is a row of mail_queue representing a message awaiting delivery.
type Message struct {
	ID         uuid.UUID
	UserID     *uuid.UUID
	FromAddr   string
	ToAddrs    []string
	RawMessage []byte
	Attempts   int
	LastError  string
	NextTryAt  time.Time
	CreatedAt  time.Time
}

var ErrNotFound = errors.New("mail queue entry not found")

type Queue struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Queue { return &Queue{pool: pool} }

// Enqueue inserts a new queued message for immediate delivery attempt.
func (q *Queue) Enqueue(ctx context.Context, m Message) (uuid.UUID, error) {
	var id uuid.UUID
	var uid any
	if m.UserID != nil {
		uid = *m.UserID
	}
	err := q.pool.QueryRow(ctx,
		`INSERT INTO mail_queue (user_id, from_addr, to_addrs, raw_message, next_try_at)
		 VALUES ($1,$2,$3,$4, now())
		 RETURNING id`,
		uid, m.FromAddr, m.ToAddrs, m.RawMessage).Scan(&id)
	return id, err
}

// ClaimDue fetches messages whose next_try_at <= now and increments their
// attempt count atomically. Up to limit rows are returned.
func (q *Queue) ClaimDue(ctx context.Context, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 16
	}
	rows, err := q.pool.Query(ctx, `
		WITH due AS (
		  SELECT id FROM mail_queue
		  WHERE next_try_at <= now()
		  ORDER BY next_try_at
		  FOR UPDATE SKIP LOCKED
		  LIMIT $1
		)
		UPDATE mail_queue mq SET attempts = mq.attempts + 1
		FROM due WHERE mq.id = due.id
		RETURNING mq.id, mq.user_id, mq.from_addr, mq.to_addrs, mq.raw_message,
		          mq.attempts, COALESCE(mq.last_error,''), mq.next_try_at, mq.created_at
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m := Message{}
		var uid pgtypeUUID
		if err := rows.Scan(&m.ID, &uid, &m.FromAddr, &m.ToAddrs, &m.RawMessage,
			&m.Attempts, &m.LastError, &m.NextTryAt, &m.CreatedAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.UUID
			m.UserID = &v
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Delete removes a delivered message.
func (q *Queue) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := q.pool.Exec(ctx, `DELETE FROM mail_queue WHERE id = $1`, id)
	return err
}

// Reschedule sets next_try_at and last_error for a failed attempt.
func (q *Queue) Reschedule(ctx context.Context, id uuid.UUID, nextTry time.Time, lastErr string) error {
	_, err := q.pool.Exec(ctx,
		`UPDATE mail_queue SET next_try_at=$2, last_error=$3 WHERE id=$1`,
		id, nextTry, lastErr)
	return err
}

// pgtypeUUID lets us scan a possibly-null uuid column.
type pgtypeUUID struct {
	UUID  uuid.UUID
	Valid bool
}

func (u *pgtypeUUID) Scan(src any) error {
	if src == nil {
		u.Valid = false
		return nil
	}
	switch v := src.(type) {
	case [16]byte:
		u.UUID = v
		u.Valid = true
		return nil
	case []byte:
		if len(v) == 16 {
			copy(u.UUID[:], v)
			u.Valid = true
			return nil
		}
		pu, err := uuid.ParseBytes(v)
		if err != nil {
			return err
		}
		u.UUID = pu
		u.Valid = true
		return nil
	case string:
		pu, err := uuid.Parse(v)
		if err != nil {
			return err
		}
		u.UUID = pu
		u.Valid = true
		return nil
	}
	return fmt.Errorf("unsupported scan src type %T", src)
}
