package sender

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/kurotch321/smtp-oauth-gateway/internal/audit"
	"github.com/kurotch321/smtp-oauth-gateway/internal/mailqueue"
)

// Sender abstracts the transport so the worker can be unit-tested.
type Sender interface {
	SendRaw(ctx context.Context, fromAddr string, to []string, raw []byte) error
}

// Metrics are the counters the worker updates.
type WorkerMetrics struct {
	Sent    func()
	Failed  func(reason string)
	Retried func()
	Dropped func()
}

func (m WorkerMetrics) sent()        { if m.Sent != nil { m.Sent() } }
func (m WorkerMetrics) failed(r string) { if m.Failed != nil { m.Failed(r) } }
func (m WorkerMetrics) retried()     { if m.Retried != nil { m.Retried() } }
func (m WorkerMetrics) dropped()     { if m.Dropped != nil { m.Dropped() } }

type Worker struct {
	q         *mailqueue.Queue
	sender    Sender
	audit     *audit.Logger
	log       *slog.Logger
	maxRetry  int
	baseDelay time.Duration
	poll      time.Duration
	batch     int
	metrics   WorkerMetrics
}

type WorkerConfig struct {
	MaxRetries int
	BaseDelay  time.Duration
	PollEvery  time.Duration
	BatchSize  int
	Metrics    WorkerMetrics
}

func NewWorker(q *mailqueue.Queue, s Sender, auditLog *audit.Logger, cfg WorkerConfig, log *slog.Logger) *Worker {
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 3
	}
	if cfg.BaseDelay <= 0 {
		cfg.BaseDelay = 30 * time.Second
	}
	if cfg.PollEvery <= 0 {
		cfg.PollEvery = 5 * time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 8
	}
	return &Worker{
		q: q, sender: s, audit: auditLog, log: log,
		maxRetry: cfg.MaxRetries, baseDelay: cfg.BaseDelay,
		poll: cfg.PollEvery, batch: cfg.BatchSize, metrics: cfg.Metrics,
	}
}

// Run loops until ctx is cancelled, polling for due messages.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(w.poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.tick(ctx)
		}
	}
}

func (w *Worker) tick(ctx context.Context) {
	msgs, err := w.q.ClaimDue(ctx, w.batch)
	if err != nil {
		w.log.Error("claim due failed", "err", err)
		return
	}
	for _, m := range msgs {
		w.process(ctx, m)
	}
}

func (w *Worker) process(ctx context.Context, m mailqueue.Message) {
	sendCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	err := w.sender.SendRaw(sendCtx, m.FromAddr, m.ToAddrs, m.RawMessage)
	if err == nil {
		if err := w.q.Delete(ctx, m.ID); err != nil {
			w.log.Warn("delete queue entry failed", "err", err, "id", m.ID)
		}
		w.metrics.sent()
		w.audit.Write(ctx, audit.Entry{
			Actor: audit.ActorSystem, Action: audit.ActionMailSent,
			Target: firstOr(m.ToAddrs, ""),
			Details: map[string]any{
				"queue_id": m.ID.String(), "from": m.FromAddr, "bytes": len(m.RawMessage),
			},
		})
		return
	}
	retryable := isRetryable(err)
	w.log.Warn("send failed", "err", err, "id", m.ID, "attempts", m.Attempts, "retryable", retryable)

	if !retryable || m.Attempts >= w.maxRetry {
		reason := "permanent"
		if !retryable {
			reason = "non_retryable"
		} else {
			reason = "max_retries"
		}
		w.metrics.failed(reason)
		w.metrics.dropped()
		w.audit.Write(ctx, audit.Entry{
			Actor: audit.ActorSystem, Action: audit.ActionMailFailed,
			Target: firstOr(m.ToAddrs, ""),
			Details: map[string]any{
				"queue_id": m.ID.String(), "from": m.FromAddr,
				"attempts": m.Attempts, "reason": reason, "error": err.Error(),
			},
		})
		// Drop permanently; in a future rev we'd generate a DSN.
		if err := w.q.Delete(ctx, m.ID); err != nil {
			w.log.Warn("delete after permanent failure failed", "err", err, "id", m.ID)
		}
		return
	}

	next := time.Now().Add(backoff(w.baseDelay, m.Attempts))
	if err := w.q.Reschedule(ctx, m.ID, next, err.Error()); err != nil {
		w.log.Warn("reschedule failed", "err", err, "id", m.ID)
	}
	w.metrics.retried()
}

func backoff(base time.Duration, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	pow := math.Pow(2, float64(attempt-1))
	d := time.Duration(float64(base) * pow)
	maxDelay := 30 * time.Minute
	if d > maxDelay {
		d = maxDelay
	}
	return d
}

func firstOr(s []string, fallback string) string {
	if len(s) == 0 {
		return fallback
	}
	return s[0]
}

func isRetryable(err error) bool {
	if err == nil {
		return false
	}
	var ge *GraphError
	if errors.As(err, &ge) {
		return ge.Retryable
	}
	// Network errors: retry.
	return true
}

// ensureUnused silences go linters for worker-only types that admin UI may reference later.
var _ = uuid.UUID{}
