# Configuration Reference

Gateway の設定は **環境変数 (`APP_*`)** で注入します。Helm chart では
`ConfigMap` + `Secret` にまとめ、Pod に `envFrom` で渡します。

## 1. 環境変数一覧

すべて `APP_` prefix。`required` 以外は既定値あり。Duration は Go の
`time.ParseDuration` 記法 (`30s`, `5m`, `2160h` など)。

### 1.1 ランタイム

| Key | Default | 説明 |
| --- | --- | --- |
| `APP_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `APP_HTTP_ADDR` | `:8080` | 管理 UI + ヘルスチェック |
| `APP_METRICS_ADDR` | `:9090` | Prometheus `/metrics` |

### 1.2 SMTP

| Key | Default | 説明 |
| --- | --- | --- |
| `APP_SMTP_SUBMISSION_ADDR` | `:587` | STARTTLS 必須 Submission |
| `APP_SMTP_IMPLICIT_TLS_ADDR` | (空) | 設定すると 465/implicit TLS を追加で listen |
| `APP_SMTP_DOMAIN` | `smtp-gateway.local` | EHLO で返すドメイン |
| `APP_SMTP_MAX_MESSAGE_SIZE` | `26214400` (25 MiB) | これを超えると `552` |
| `APP_SMTP_RATE_LIMIT_PER_MIN` | `30` | 1 ユーザー/分。超過は `452` |
| `APP_SMTP_READ_TIMEOUT` | `60s` | ソケット read タイムアウト |
| `APP_SMTP_WRITE_TIMEOUT` | `60s` | ソケット write タイムアウト |
| `APP_SMTP_TLS_CERT_FILE` | (空) | PEM 形式の証明書パス |
| `APP_SMTP_TLS_KEY_FILE` | (空) | 秘密鍵パス |
| `APP_SMTP_AUTH_MIN_LATENCY` | `200ms` | AUTH 応答の最小レイテンシ |

Cert/Key は fsnotify で監視されるため、Kubernetes Secret がローテートされ
ても再起動不要です。

### 1.3 メール送信ポリシー

| Key | Default | 説明 |
| --- | --- | --- |
| `APP_MAIL_OVERRIDE_FROM_MISMATCH` | `true` | `true`=書換えて通す / `false`=550 拒否 |
| `APP_MAIL_MAX_RETRIES` | `3` | Graph 失敗時の再送回数 |
| `APP_MAIL_RETRY_BASE_DELAY` | `30s` | 指数バックオフの基準 (`base*2^(n-1)`, 上限 30 分) |

### 1.4 PostgreSQL

| Key | Default | 説明 |
| --- | --- | --- |
| `APP_DB_DSN` | **required** | `postgres://user:pw@host:5432/db?sslmode=require` |
| `APP_DB_MAX_CONNS` | `10` | pgxpool の最大接続数 |
| `APP_DB_MIGRATE_ON_START` | `true` | 起動時 goose up |
| `APP_DB_QUERY_TIMEOUT` | `10s` | クエリのソフトタイムアウト (予約: 現状未使用) |
| `APP_DB_AUDIT_RETENTION` | `4320h` (180d) | `audit_log` 削除対象のしきい値 |

### 1.5 OIDC (管理 UI)

| Key | Default | 説明 |
| --- | --- | --- |
| `APP_OIDC_ISSUER_URL` | (空) | 例: `https://kc.example/realms/homelab` |
| `APP_OIDC_CLIENT_ID` | (空) | Keycloak Client ID |
| `APP_OIDC_CLIENT_SECRET` | (空) | Keycloak Client Secret |
| `APP_OIDC_REDIRECT_URL` | (空) | `https://admin.example/oidc/callback` |
| `APP_OIDC_ADMIN_ROLE` | `smtp-gateway-admin` | groups もしくは realm_access.roles 内での要求ロール |
| `APP_OIDC_SCOPES` | `openid,profile,email` | カンマ区切り |

### 1.6 Azure AD / Microsoft Graph

| Key | Default | 説明 |
| --- | --- | --- |
| `APP_AZURE_TENANT_ID` | (空) | Entra ID テナント ID |
| `APP_AZURE_CLIENT_ID` | (空) | アプリ登録の Application (Client) ID |
| `APP_AZURE_CLIENT_SECRET` | (空) | Client Secret |
| `APP_AZURE_SHARED_MAILBOX` | (空) | 送信に使う共有メールボックスの primary |
| `APP_AZURE_GRAPH_BASE_URL` | `https://graph.microsoft.com/v1.0` | 特殊クラウド向けに変更可 |
| `APP_AZURE_SAVE_TO_SENT` | `true` | `sendMail` の `saveToSentItems` |

### 1.7 管理 UI セッション

| Key | Default | 説明 |
| --- | --- | --- |
| `APP_ADMIN_SESSION_KEY` | **required** | HMAC-SHA256 署名鍵 (32 byte 以上推奨) |
| `APP_ADMIN_SESSION_MAX_AGE` | `12h` | セッション Cookie の有効期間 |
| `APP_ADMIN_COOKIE_SECURE` | `true` | Secure 属性 (HTTP で開発するなら false) |

## 2. Helm values から env への対応

| values.yaml | 環境変数 |
| --- | --- |
| `app.logLevel` | `APP_LOG_LEVEL` |
| `app.smtp.*` | `APP_SMTP_*` |
| `app.mail.*` | `APP_MAIL_*` |
| `smtp.submission.addr` | `APP_SMTP_SUBMISSION_ADDR` |
| `smtp.implicitTLS.addr` (enabled 時) | `APP_SMTP_IMPLICIT_TLS_ADDR` |
| `smtp.tls.mountPath` + `certKey` / `keyKey` | `APP_SMTP_TLS_CERT_FILE` / `_KEY_FILE` |
| `oidc.*` | `APP_OIDC_*` |
| `azure.*` | `APP_AZURE_*` |
| `postgres.dsn` | `APP_DB_DSN` (Secret 経由) |
| `postgres.migrateOnStart` | `APP_DB_MIGRATE_ON_START` |
| `postgres.auditRetention` | `APP_DB_AUDIT_RETENTION` |
| `session.key` | `APP_ADMIN_SESSION_KEY` (Secret 経由) |
| `admin.sessionMaxAge` | `APP_ADMIN_SESSION_MAX_AGE` |
| `admin.cookieSecure` | `APP_ADMIN_COOKIE_SECURE` |

シークレット注入には 2 通り:

1. **values 直接指定** — `session.key`, `oidc.clientSecret`,
   `azure.clientSecret`, `postgres.dsn` に値を書く。chart が Opaque Secret
   を生成して `envFrom` に乗せる。
2. **既存 Secret 参照** — `session.existingSecret`, `oidc.existingSecret`,
   `azure.existingSecret`, `postgres.existingSecret` に Secret 名を指定
   (キーは `APP_*` と同じ名前)。External Secrets Operator との連携はこちら。

## 3. values の最小構成例

```yaml
image:
  repository: ghcr.io/kurotch321/smtp-oauth-gateway
  tag: "0.1.0"

smtp:
  tls:
    certManager:
      enabled: true
      issuerRef:
        kind: ClusterIssuer
        name: homelab-letsencrypt-dns01
      dnsNames:
        - smtp-gateway.homelab.example.ne.jp

admin:
  ingress:
    enabled: true
    host: smtp-gateway-admin.homelab.example.ne.jp

oidc:
  issuerURL: https://keycloak.homelab.example.ne.jp/realms/homelab
  clientID: smtp-oauth-gateway
  redirectURL: https://smtp-gateway-admin.homelab.example.ne.jp/oidc/callback
  existingSecret: smtp-oauth-gateway-oidc   # key: APP_OIDC_CLIENT_SECRET

azure:
  tenantID: 00000000-0000-0000-0000-000000000000
  clientID: 11111111-1111-1111-1111-111111111111
  sharedMailbox: homelab@example.ne.jp
  existingSecret: smtp-oauth-gateway-azure  # key: APP_AZURE_CLIENT_SECRET

postgres:
  existingSecret: smtp-oauth-gateway-pg     # key: APP_DB_DSN

session:
  existingSecret: smtp-oauth-gateway-session # key: APP_ADMIN_SESSION_KEY
```

## 4. ランタイムで検証される必須項目

| 検証 | 失敗時の挙動 |
| --- | --- |
| `APP_DB_DSN` が空 | 起動時エラー (`config: env parse ...`) |
| `APP_ADMIN_SESSION_KEY` が空 | 起動時エラー |
| `APP_AZURE_SHARED_MAILBOX` が email でない | `alias resolver` 初期化でエラー |
| `APP_OIDC_ISSUER_URL` が無効 | `admin.New` 時に OIDC discovery 失敗 |
| TLS Cert/Key が読めない | `CertReloader` 初期化でエラー |

## 5. 動的に変わる値

- TLS 証明書: cert-manager が更新 → Pod 再起動不要 (fsnotify 自動再読込)
- Graph アクセストークン: MSAL のキャッシュ (メモリ)、expiry 前に自動更新
- OIDC 公開鍵: `oidc.Provider.Verifier` 内で定期的にリフレッシュ

Pod 再起動が必要な変更: `APP_*` env の変更、`APP_ADMIN_SESSION_KEY` の
ローテーション (セッション全失効を意図した場合)。
