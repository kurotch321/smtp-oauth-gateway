# Architecture

SMTP-to-OAuth ゲートウェイの内部構造と、リクエストがどのように流れるかを
詳細に説明します。運用担当が「メールが届かない」「AUTH できない」といった
トラブルを切り分けられる粒度でコンポーネントを分解しています。

## 1. コンポーネント構成

Gateway は **単一 Go バイナリ** (`cmd/gateway`) で、内部で次の goroutine が
並行動作します。

```
                 ┌───────── Pod (single replica) ─────────┐
                 │                                         │
 Legacy service ─┼─▶ :587  ┌─────────────┐                │
                 │         │ smtpd       │─ enqueue ──┐   │
 Legacy service ─┼─▶ :465  │ Backend     │            │   │
                 │         └──────▲──────┘            │   │
                 │                │ AUTH              ▼   │
                 │         ┌──────┴─────┐       ┌──────────┐
                 │         │ users      │       │ mailqueue │──▶ PostgreSQL
                 │         │ (argon2id) │       └──────┬────┘
                 │         └────────────┘              │
                 │                                     │
                 │         ┌─────────────┐        claim due
                 │   Admin │ admin.Server│             │
                 │   HTTP ─┼▶ /admin/*   │             ▼
                 │         │ /oidc/*     │      ┌─────────────┐
                 │         └──────▲──────┘      │ sender      │──HTTPS──▶ Microsoft Graph
                 │                │ OIDC        │ Worker      │            /sendMail
                 │         ┌──────┴─────┐       └──────┬──────┘
                 │         │ Keycloak   │              │
                 │         └────────────┘              │ token cache
                 │                                     ▼
                 │                               ┌────────────┐
                 │   Prometheus ─── :9090 ──────▶│ metrics    │
                 │                               └────────────┘
                 └─────────────────────────────────────────┘
```

各 goroutine の責務:

| Goroutine | 責務 | ソース |
| --- | --- | --- |
| `smtp submission` | 587/STARTTLS で SMTP Submission を受け付け | `cmd/gateway/main.go`, `internal/smtpd` |
| `smtp implicit tls` | 465/implicit TLS (任意) | 同上 |
| `admin http` | 管理 UI / OIDC / healthz | `internal/admin`, `cmd/gateway/main.go` |
| `metrics http` | `/metrics` 公開 | `cmd/gateway/main.go` |
| `sender worker` | キュー消化 + Graph 送信 | `internal/sender/worker.go` |
| `tls watcher` | `fsnotify` で証明書 Secret の更新検知 | `internal/smtpd/tls.go` |
| `audit purger` | 保持期間を超えた監査ログ削除 | `cmd/gateway/main.go` |

## 2. SMTP 受信 → 送信までのシーケンス

```
Client                 smtpd                    mailqueue         sender              Graph
  │── EHLO ───────────▶│                                                               │
  │── STARTTLS ───────▶│ (TLS handshake, cert from fsnotify-reloadable reloader)       │
  │── AUTH PLAIN ─────▶│── Authenticate(user, pw) ──▶ users (argon2id)                 │
  │                    │   + audit smtp.auth.ok / fail                                 │
  │── MAIL FROM ──────▶│── alias.Decide(user, from) ─▶ 書き換え要否を判定              │
  │                    │   レート制限 (per-user)                                       │
  │── RCPT TO ────────▶│   mail.ParseAddress                                           │
  │── DATA ───────────▶│── ensureFromHeader (rewritten なら From ヘッダ差替)           │
  │                    │── Enqueue(msg) ───────────▶│                                  │
  │                    │                            │ INSERT mail_queue, next_try_at = now
  │◀── 250 queued ─────│                            │                                  │
  │                                                 │                                  │
  (ポーリング 5s おき)                               │◀── ClaimDue (SKIP LOCKED) ─────│
                                                    │                                  │
                                                    │── SendRaw(from, to, raw) ───────▶│  POST /users/{mbx}/sendMail
                                                    │                                  │  Authorization: Bearer <cached>
                                                    │◀── 2xx / 4xx / 5xx ──────────────│
                                                    │                                  │
                                                    │   2xx: DELETE + audit mail.sent  │
                                                    │   429/5xx: Reschedule(+backoff)  │
                                                    │   4xx非429 / 最大リトライ超過:   │
                                                    │      DELETE + audit mail.failed  │
```

重要ポイント:

- **AUTH の最小レイテンシ**: `doAuth` は `APP_SMTP_AUTH_MIN_LATENCY` (既定
  200ms) まで成功/失敗問わずパディングし、タイミング攻撃を抑制します。
- **From ヘッダ書換**: `ensureFromHeader` は折り畳みヘッダ (RFC 5322 Section
  2.2.3) に対応し、元の DATA バイト列の他の部分は改変しません。Graph の
  `sendMail` には `.eml` 添付として原本を送りつつ、`from` / `toRecipients`
  はパース結果を使います。
- **キュー排他**: PostgreSQL の `FOR UPDATE SKIP LOCKED` を使うため、将来
  複数 replica 化しても二重配信にはなりません (MVP は single replica)。
- **再送戦略**: 指数バックオフ `base * 2^(attempt-1)`、`MaxRetries` を超えたら
  監査ログに `mail.failed{reason=max_retries}` を残して行を削除します。

## 3. 管理 UI の OIDC フロー

```
Browser                   admin.Server                   Keycloak
  │── GET /admin/login ───▶│ render loginTpl                 │
  │── POST /admin/login ──▶│ generate PKCE verifier + state + nonce
  │                        │ Set-Cookie: sog_oauth (signed)
  │◀── 303 to Keycloak ────│                                 │
  │── GET /auth?... ─────────────────────────────────────────▶│
  │◀── 303 back to /oidc/callback?code=...state=... ─────────│
  │── GET /oidc/callback ─▶│ verify state cookie (HMAC-SHA256)
  │                        │ Exchange(code, code_verifier) ─▶│
  │                        │◀── id_token + access_token ─────│
  │                        │ verifier.Verify(id_token)       │
  │                        │ check nonce, admin role         │
  │                        │ Set-Cookie: sog_session (12h)   │
  │◀── 303 /admin/users ───│                                 │
```

- セッション Cookie は JSON payload を HMAC-SHA256 で署名。
- Keycloak の `realm_access.roles` または `groups` クレームに
  `smtp-gateway-admin` が含まれないと 403。
- CSRF は `sog_csrf` Cookie とフォームの `csrf` 隠しフィールドの定数時間
  比較。

## 4. データ永続化

| テーブル | 用途 | 保持 |
| --- | --- | --- |
| `gateway_users` | SMTP AUTH ユーザーとエイリアス設定 | 手動削除まで |
| `audit_log` | 認証・CRUD・送信などの全監査イベント | `APP_DB_AUDIT_RETENTION` (既定 180 日) |
| `mail_queue` | 送信中/再送中/配送失敗前のメッセージ | 送信成功/恒久失敗で即削除 |

すべてのマイグレーションは `internal/db/migrations/*.sql` に置き、
`embed.FS` 経由で起動時に `goose up` されます (MigrateOnStart=true)。

## 5. 設定の流れ

```
Helm values (values.yaml)
   │
   ├─ ConfigMap (APP_* env, 非秘匿)
   ├─ Secret   (APP_DB_DSN, APP_*_CLIENT_SECRET, APP_ADMIN_SESSION_KEY)
   │
   └─ Deployment.envFrom で Pod に注入
         │
         └─ internal/config (caarlos0/env) が APP_* をパース
```

`APP_ADMIN_SESSION_KEY` と `APP_DB_DSN` は **required** 指定のため、欠落時は
起動に失敗してすぐに検知できます。

## 6. 観測性

- **メトリクス** (`:9090/metrics`): `auth_ok_total`, `auth_failed_total`,
  `mail_queued_total`, `mail_rejected_total{reason}`, `mail_sent_total`,
  `mail_failed_total{reason}`, `mail_retried_total`、加えて
  `go_*` / `process_*`。
- **ログ**: `log/slog` の JSON handler。フィールドは `msg`, `err`, `user`,
  `remote`, `id` など。`APP_LOG_LEVEL` で `debug/info/warn/error` を切替。
- **監査**: DB に永続化 + 管理 UI `/admin/audit` で閲覧。JSON `details` に
  remote アドレス, bytes, from/to などを載せます。
- **ヘルス**: `/healthz` (always 200)、`/readyz` (DB Ping を待つ)、
  `/admin/health` (DB と Graph の Ping 結果を表示)。

## 7. 既知の制限 (MVP)

- 3MB を超えるメッセージは即エラー (`552`)。Graph の
  `uploadSession` 対応は将来。
- 複数共有メールボックスへの動的ルーティングは未サポート。
- 恒久失敗時に送信元へ DSN を返す機能は TODO (監査ログのみ)。
- `full` モードの SendAs 実在確認は管理者責務 (Exchange API 検証は未実装)。
- single replica 前提 (mail_queue の SKIP LOCKED は実装済みなので将来 scale
  に耐える想定)。
