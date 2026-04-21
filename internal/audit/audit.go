package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Action constants.
const (
	ActionUserCreate     = "user.create"
	ActionUserUpdate     = "user.update"
	ActionUserDelete     = "user.delete"
	ActionPasswordReset  = "password.reset"
	ActionSMTPAuthFail   = "smtp.auth.fail"
	ActionSMTPAuthOK     = "smtp.auth.ok"
	ActionMailSent       = "mail.sent"
	ActionMailFailed     = "mail.failed"
	ActionMailRewritten  = "mail.from_rewritten"
	ActionAdminLogin     = "admin.login"
)

// Actor constants.
const (
	ActorSystem = "system"
	ActorSMTP   = "smtp"
)

type Entry struct {
	At      time.Time      `json:"at"`
	Actor   string         `json:"actor"`
	Action  string         `json:"action"`
	Target  string         `json:"target,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

type Logger struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

func New(pool *pgxpool.Pool, log *slog.Logger) *Logger {
	return &Logger{pool: pool, log: log}
}

func (l *Logger) Write(ctx context.Context, e Entry) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	details := e.Details
	if details == nil {
		details = map[string]any{}
	}
	b, err := json.Marshal(details)
	if err != nil {
		l.log.Warn("audit marshal", "err", err)
		b = []byte("{}")
	}
	_, err = l.pool.Exec(ctx,
		`INSERT INTO audit_log (at, actor, action, target, details) VALUES ($1,$2,$3,$4,$5)`,
		e.At, e.Actor, e.Action, nullableText(e.Target), b)
	if err != nil {
		l.log.Error("audit insert failed", "err", err, "action", e.Action)
	}
}

// List fetches recent audit entries, most recent first.
func (l *Logger) List(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := l.pool.Query(ctx,
		`SELECT at, actor, action, COALESCE(target,''), details
		 FROM audit_log ORDER BY at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var raw []byte
		if err := rows.Scan(&e.At, &e.Actor, &e.Action, &e.Target, &raw); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &e.Details)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Purge deletes entries older than retention.
func (l *Logger) Purge(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Add(-retention)
	ct, err := l.pool.Exec(ctx, `DELETE FROM audit_log WHERE at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}
