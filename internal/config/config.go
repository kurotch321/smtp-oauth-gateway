package config

import (
	"fmt"
	"time"

	"github.com/caarlos0/env/v10"
)

type Config struct {
	LogLevel string `env:"APP_LOG_LEVEL" envDefault:"info"`

	HTTPAddr    string `env:"APP_HTTP_ADDR" envDefault:":8080"`
	MetricsAddr string `env:"APP_METRICS_ADDR" envDefault:":9090"`

	SMTP SMTP
	DB   DB
	OIDC OIDC
	Azure Azure
	Admin Admin
	Mail MailPolicy
}

type SMTP struct {
	SubmissionAddr string        `env:"APP_SMTP_SUBMISSION_ADDR" envDefault:":587"`
	ImplicitTLSAddr string       `env:"APP_SMTP_IMPLICIT_TLS_ADDR" envDefault:""`
	Domain         string        `env:"APP_SMTP_DOMAIN" envDefault:"smtp-gateway.local"`
	MaxMessageSize int64         `env:"APP_SMTP_MAX_MESSAGE_SIZE" envDefault:"26214400"`
	RateLimitPerMin int          `env:"APP_SMTP_RATE_LIMIT_PER_MIN" envDefault:"30"`
	ReadTimeout    time.Duration `env:"APP_SMTP_READ_TIMEOUT" envDefault:"60s"`
	WriteTimeout   time.Duration `env:"APP_SMTP_WRITE_TIMEOUT" envDefault:"60s"`
	TLSCertFile    string        `env:"APP_SMTP_TLS_CERT_FILE"`
	TLSKeyFile     string        `env:"APP_SMTP_TLS_KEY_FILE"`
	AuthMinLatency time.Duration `env:"APP_SMTP_AUTH_MIN_LATENCY" envDefault:"200ms"`
}

type DB struct {
	DSN             string        `env:"APP_DB_DSN,required"`
	MaxConns        int32         `env:"APP_DB_MAX_CONNS" envDefault:"10"`
	MigrateOnStart  bool          `env:"APP_DB_MIGRATE_ON_START" envDefault:"true"`
	QueryTimeout    time.Duration `env:"APP_DB_QUERY_TIMEOUT" envDefault:"10s"`
	AuditRetention  time.Duration `env:"APP_DB_AUDIT_RETENTION" envDefault:"4320h"` // 180 days
}

type OIDC struct {
	IssuerURL    string   `env:"APP_OIDC_ISSUER_URL"`
	ClientID     string   `env:"APP_OIDC_CLIENT_ID"`
	ClientSecret string   `env:"APP_OIDC_CLIENT_SECRET"`
	RedirectURL  string   `env:"APP_OIDC_REDIRECT_URL"`
	AdminRole    string   `env:"APP_OIDC_ADMIN_ROLE" envDefault:"smtp-gateway-admin"`
	Scopes       []string `env:"APP_OIDC_SCOPES" envDefault:"openid,profile,email" envSeparator:","`
}

type Azure struct {
	TenantID      string `env:"APP_AZURE_TENANT_ID"`
	ClientID      string `env:"APP_AZURE_CLIENT_ID"`
	ClientSecret  string `env:"APP_AZURE_CLIENT_SECRET"`
	SharedMailbox string `env:"APP_AZURE_SHARED_MAILBOX"`
	GraphBaseURL  string `env:"APP_AZURE_GRAPH_BASE_URL" envDefault:"https://graph.microsoft.com/v1.0"`
	SaveToSent    bool   `env:"APP_AZURE_SAVE_TO_SENT" envDefault:"true"`
}

type Admin struct {
	SessionKey    string        `env:"APP_ADMIN_SESSION_KEY,required"`
	SessionMaxAge time.Duration `env:"APP_ADMIN_SESSION_MAX_AGE" envDefault:"12h"`
	Secure        bool          `env:"APP_ADMIN_COOKIE_SECURE" envDefault:"true"`
}

type MailPolicy struct {
	// If true, when client-supplied From does not match the user's alias policy,
	// gateway rewrites it and logs the reason. If false, the message is rejected.
	OverrideFromMismatch bool `env:"APP_MAIL_OVERRIDE_FROM_MISMATCH" envDefault:"true"`
	// Max attempts for transient failures.
	MaxRetries int `env:"APP_MAIL_MAX_RETRIES" envDefault:"3"`
	// Base delay for exponential backoff.
	RetryBaseDelay time.Duration `env:"APP_MAIL_RETRY_BASE_DELAY" envDefault:"30s"`
}

func Load() (*Config, error) {
	cfg := &Config{}
	if err := env.Parse(cfg); err != nil {
		return nil, fmt.Errorf("parse env: %w", err)
	}
	return cfg, nil
}
