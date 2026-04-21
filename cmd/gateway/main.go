package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	esmtp "github.com/emersion/go-smtp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/kurotch321/smtp-oauth-gateway/internal/admin"
	"github.com/kurotch321/smtp-oauth-gateway/internal/alias"
	"github.com/kurotch321/smtp-oauth-gateway/internal/audit"
	"github.com/kurotch321/smtp-oauth-gateway/internal/config"
	"github.com/kurotch321/smtp-oauth-gateway/internal/db"
	"github.com/kurotch321/smtp-oauth-gateway/internal/mailqueue"
	"github.com/kurotch321/smtp-oauth-gateway/internal/sender"
	"github.com/kurotch321/smtp-oauth-gateway/internal/smtpd"
	"github.com/kurotch321/smtp-oauth-gateway/internal/users"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		os.Exit(1)
	}
	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg, logger); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(parent context.Context, cfg *config.Config, logger *slog.Logger) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// --- Database ---------------------------------------------------------
	pool, err := db.Open(ctx, cfg.DB.DSN, cfg.DB.MaxConns)
	if err != nil {
		return fmt.Errorf("db open: %w", err)
	}
	defer pool.Close()
	if cfg.DB.MigrateOnStart {
		if err := db.Migrate(ctx, pool, logger); err != nil {
			return fmt.Errorf("db migrate: %w", err)
		}
	}

	auditLog := audit.New(pool, logger)
	usersStore := users.NewStore(pool)
	queue := mailqueue.New(pool)

	resolver, err := alias.NewResolver(cfg.Azure.SharedMailbox)
	if err != nil {
		return fmt.Errorf("alias resolver: %w", err)
	}

	// --- Metrics ----------------------------------------------------------
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewGoCollector(), prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))
	m := newMetrics(reg)

	// --- Graph sender + worker -------------------------------------------
	graph, err := sender.NewGraphClient(sender.GraphConfig{
		TenantID:      cfg.Azure.TenantID,
		ClientID:      cfg.Azure.ClientID,
		ClientSecret:  cfg.Azure.ClientSecret,
		SharedMailbox: cfg.Azure.SharedMailbox,
		BaseURL:       cfg.Azure.GraphBaseURL,
		SaveToSent:    cfg.Azure.SaveToSent,
	})
	if err != nil {
		return fmt.Errorf("graph client: %w", err)
	}
	worker := sender.NewWorker(queue, graph, auditLog, sender.WorkerConfig{
		MaxRetries: cfg.Mail.MaxRetries,
		BaseDelay:  cfg.Mail.RetryBaseDelay,
		PollEvery:  5 * time.Second,
		BatchSize:  8,
		Metrics: sender.WorkerMetrics{
			Sent:    func() { m.mailSent.Inc() },
			Failed:  func(r string) { m.mailFailed.WithLabelValues(r).Inc() },
			Retried: func() { m.mailRetried.Inc() },
		},
	}, logger)

	// --- SMTP listener ----------------------------------------------------
	backend := smtpd.NewBackend(smtpd.Options{
		Users:          usersStore,
		Queue:          queue,
		Audit:          auditLog,
		Alias:          resolver,
		MaxMessageSize: cfg.SMTP.MaxMessageSize,
		RatePerMin:     cfg.SMTP.RateLimitPerMin,
		AuthMinLatency: cfg.SMTP.AuthMinLatency,
		OverrideFrom:   cfg.Mail.OverrideFromMismatch,
		Metrics: smtpd.Metrics{
			AuthOK:        func() { m.authOK.Inc() },
			AuthFailed:    func() { m.authFail.Inc() },
			MessageQueued: func() { m.mailQueued.Inc() },
			MessageReject: func(r string) { m.mailRejected.WithLabelValues(r).Inc() },
		},
	}, logger)

	var tlsReloaderDone chan struct{}
	var reloader *smtpd.CertReloader
	if cfg.SMTP.TLSCertFile != "" && cfg.SMTP.TLSKeyFile != "" {
		reloader, err = smtpd.NewCertReloader(cfg.SMTP.TLSCertFile, cfg.SMTP.TLSKeyFile, logger)
		if err != nil {
			return fmt.Errorf("tls reloader: %w", err)
		}
		tlsReloaderDone = make(chan struct{})
	}

	smtpSrv := smtpd.Server(backend, cfg.SMTP.SubmissionAddr,
		nilOrTLS(reloader),
		smtpd.ServerConfig{
			Domain:         cfg.SMTP.Domain,
			MaxMessageSize: cfg.SMTP.MaxMessageSize,
			ReadTimeout:    cfg.SMTP.ReadTimeout,
			WriteTimeout:   cfg.SMTP.WriteTimeout,
		})

	var implicitSrv *esmtp.Server
	if cfg.SMTP.ImplicitTLSAddr != "" && reloader != nil {
		implicitSrv = smtpd.Server(backend, cfg.SMTP.ImplicitTLSAddr, reloader.TLSConfig(),
			smtpd.ServerConfig{
				Domain: cfg.SMTP.Domain, MaxMessageSize: cfg.SMTP.MaxMessageSize,
				ReadTimeout: cfg.SMTP.ReadTimeout, WriteTimeout: cfg.SMTP.WriteTimeout,
			})
	}

	// --- Admin web --------------------------------------------------------
	adminSrv, err := admin.New(ctx, admin.Options{
		Users:         usersStore,
		Audit:         auditLog,
		Graph:         graph,
		DB:            &dbPing{pool: pool},
		SessionSecret: cfg.Admin.SessionKey,
		SessionMaxAge: cfg.Admin.SessionMaxAge,
		CookieSecure:  cfg.Admin.Secure,
		OIDC: admin.OIDCOptions{
			IssuerURL:    cfg.OIDC.IssuerURL,
			ClientID:     cfg.OIDC.ClientID,
			ClientSecret: cfg.OIDC.ClientSecret,
			RedirectURL:  cfg.OIDC.RedirectURL,
			Scopes:       cfg.OIDC.Scopes,
			AdminRole:    cfg.OIDC.AdminRole,
		},
		Logger: logger,
	})
	if err != nil {
		return fmt.Errorf("admin: %w", err)
	}

	httpMux := http.NewServeMux()
	httpMux.Handle("/admin/", adminSrv.Handler())
	httpMux.Handle("/admin", adminSrv.Handler())
	httpMux.Handle("/oidc/callback", adminSrv.Handler())
	httpMux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	httpMux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(ctx); err != nil {
			http.Error(w, "db: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	})
	httpMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
	})
	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpMux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	metricsServer := &http.Server{Addr: cfg.MetricsAddr, Handler: metricsMux, ReadHeaderTimeout: 5 * time.Second}

	// --- Goroutines -------------------------------------------------------
	var wg sync.WaitGroup
	errCh := make(chan error, 6)

	if reloader != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := reloader.Watch(tlsReloaderDone); err != nil {
				logger.Warn("tls watcher exited", "err", err)
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Info("smtp submission listening", "addr", cfg.SMTP.SubmissionAddr)
		if err := smtpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("smtp submission: %w", err)
		}
	}()

	if implicitSrv != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("smtp implicit tls listening", "addr", cfg.SMTP.ImplicitTLSAddr)
			if err := implicitSrv.ListenAndServeTLS(); err != nil {
				errCh <- fmt.Errorf("smtp implicit tls: %w", err)
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Info("http admin listening", "addr", cfg.HTTPAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http admin: %w", err)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Info("metrics listening", "addr", cfg.MetricsAddr)
		if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("metrics: %w", err)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		worker.Run(ctx)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		purgeTicker := time.NewTicker(6 * time.Hour)
		defer purgeTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-purgeTicker.C:
				if n, err := auditLog.Purge(ctx, cfg.DB.AuditRetention); err != nil {
					logger.Warn("audit purge failed", "err", err)
				} else if n > 0 {
					logger.Info("audit purged", "rows", n)
				}
			}
		}
	}()

	// --- Shutdown ---------------------------------------------------------
	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
	case err := <-errCh:
		logger.Error("listener failed", "err", err)
		cancel()
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer shutdownCancel()
	_ = smtpSrv.Shutdown(shutdownCtx)
	if implicitSrv != nil {
		_ = implicitSrv.Close()
	}
	_ = httpServer.Shutdown(shutdownCtx)
	_ = metricsServer.Shutdown(shutdownCtx)
	if tlsReloaderDone != nil {
		close(tlsReloaderDone)
	}
	wg.Wait()
	return nil
}

type dbPinger interface {
	Ping(ctx context.Context) error
}

type dbPing struct {
	pool interface {
		Ping(ctx context.Context) error
	}
}

func (p *dbPing) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }

func newLogger(level string) *slog.Logger {
	var l slog.Level
	switch strings.ToLower(level) {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

func nilOrTLS(r *smtpd.CertReloader) *tls.Config {
	if r == nil {
		return nil
	}
	return r.TLSConfig()
}

type metrics struct {
	authOK       prometheus.Counter
	authFail     prometheus.Counter
	mailQueued   prometheus.Counter
	mailRejected *prometheus.CounterVec
	mailSent     prometheus.Counter
	mailFailed   *prometheus.CounterVec
	mailRetried  prometheus.Counter
}

func newMetrics(reg *prometheus.Registry) *metrics {
	m := &metrics{
		authOK:      prometheus.NewCounter(prometheus.CounterOpts{Name: "auth_ok_total", Help: "Successful SMTP AUTH attempts."}),
		authFail:    prometheus.NewCounter(prometheus.CounterOpts{Name: "auth_failed_total", Help: "Failed SMTP AUTH attempts."}),
		mailQueued:  prometheus.NewCounter(prometheus.CounterOpts{Name: "mail_queued_total", Help: "Messages accepted and queued for delivery."}),
		mailRejected: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "mail_rejected_total", Help: "Messages rejected at SMTP ingress."}, []string{"reason"}),
		mailSent:    prometheus.NewCounter(prometheus.CounterOpts{Name: "mail_sent_total", Help: "Messages delivered via Graph."}),
		mailFailed:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "mail_failed_total", Help: "Messages that failed permanently."}, []string{"reason"}),
		mailRetried: prometheus.NewCounter(prometheus.CounterOpts{Name: "mail_retried_total", Help: "Messages rescheduled for retry."}),
	}
	reg.MustRegister(m.authOK, m.authFail, m.mailQueued, m.mailRejected, m.mailSent, m.mailFailed, m.mailRetried)
	return m
}

var _ dbPinger = (*dbPing)(nil)
