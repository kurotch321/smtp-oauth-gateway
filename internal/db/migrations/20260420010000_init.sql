-- +goose Up
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE gateway_users (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    username      text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    alias_mode    text NOT NULL CHECK (alias_mode IN ('none','plus','full')),
    alias_value   text NULL,
    enabled       bool NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    last_used_at  timestamptz NULL
);

CREATE TABLE audit_log (
    id        bigserial PRIMARY KEY,
    at        timestamptz NOT NULL DEFAULT now(),
    actor     text NOT NULL,
    action    text NOT NULL,
    target    text NULL,
    details   jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX audit_log_at_idx ON audit_log (at DESC);
CREATE INDEX audit_log_action_idx ON audit_log (action);

CREATE TABLE mail_queue (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     uuid NULL REFERENCES gateway_users(id) ON DELETE SET NULL,
    from_addr   text NOT NULL,
    to_addrs    text[] NOT NULL,
    raw_message bytea NOT NULL,
    attempts    int NOT NULL DEFAULT 0,
    last_error  text NULL,
    next_try_at timestamptz NOT NULL DEFAULT now(),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX mail_queue_next_try_idx ON mail_queue (next_try_at);

-- +goose Down
DROP TABLE IF EXISTS mail_queue;
DROP TABLE IF EXISTS audit_log;
DROP TABLE IF EXISTS gateway_users;
