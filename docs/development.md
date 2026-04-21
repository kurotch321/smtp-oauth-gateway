# Development Guide

ローカルで Gateway を開発・テスト・デバッグするための手順。

## 1. 必要なツール

| ツール | バージョン | 用途 |
| --- | --- | --- |
| Go | 1.25+ (go.mod は `go 1.25.0`) | ビルド・テスト |
| Docker | 20.x+ | PostgreSQL / MailHog を立ち上げる用 |
| Helm | 3.14+ | chart の lint / template |
| swaks | 任意版 | SMTP 疎通テスト |
| openssl | 任意版 | テスト用自己署名証明書 |

## 2. リポジトリ構成

```
cmd/gateway/            entrypoint (main.go)
internal/
  admin/                OIDC middleware + HTML handlers + templates
  alias/                alias_mode の From 決定ロジック
  audit/                audit_log writer
  config/               env パース (caarlos0/env)
  db/                   pgxpool + goose マイグレーション
  db/migrations/*.sql   embed されるマイグレーション
  mailqueue/            mail_queue CRUD + ClaimDue
  sender/               Graph client + retry worker
  smtpd/                SMTP backend + TLS reloader + rate limit
  users/                gateway_users CRUD + argon2id
deploy/docker/          Dockerfile
deploy/helm/smtp-oauth-gateway/   chart
docs/                   (この文書群)
```

## 3. ローカルの PostgreSQL

```sh
docker run --rm -d --name sog-pg \
  -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=sog \
  -p 5432:5432 postgres:16
```

## 4. 自己署名 TLS (開発用)

```sh
mkdir -p .local/tls
openssl req -x509 -newkey rsa:2048 -nodes -sha256 \
  -days 365 \
  -subj "/CN=smtp-gateway.local" \
  -addext "subjectAltName=DNS:smtp-gateway.local,DNS:localhost,IP:127.0.0.1" \
  -keyout .local/tls/tls.key -out .local/tls/tls.crt
```

## 5. 最小起動

```sh
export APP_DB_DSN="postgres://postgres:postgres@localhost:5432/sog?sslmode=disable"
export APP_ADMIN_SESSION_KEY="$(openssl rand -hex 32)"
export APP_ADMIN_COOKIE_SECURE=false    # ローカル http のため
export APP_SMTP_TLS_CERT_FILE=$PWD/.local/tls/tls.crt
export APP_SMTP_TLS_KEY_FILE=$PWD/.local/tls/tls.key
export APP_AZURE_SHARED_MAILBOX=homelab@example.local
# OIDC / Azure を未設定だと admin init / sender init で落ちる。
# 開発は以下を適宜偽値で埋める:
export APP_OIDC_ISSUER_URL="https://keycloak.example/realms/local"
export APP_OIDC_CLIENT_ID="dev"
export APP_OIDC_CLIENT_SECRET="dev"
export APP_OIDC_REDIRECT_URL="http://localhost:8080/oidc/callback"
export APP_AZURE_TENANT_ID="00000000-0000-0000-0000-000000000000"
export APP_AZURE_CLIENT_ID="00000000-0000-0000-0000-000000000000"
export APP_AZURE_CLIENT_SECRET="dev"

go run ./cmd/gateway
```

> Graph / Keycloak が無いと該当機能は動きませんが、起動時のエラーで
> どこが欠けているか確認できます。SMTP 受信だけを試したい場合は
> `sender` worker がキューに積まれた状態で再送し続ける挙動になります
> (キューは残るので後で成功させられます)。

## 6. swaks で SMTP を叩く

```sh
swaks --server localhost:587 \
  --tls --tls-skip-verify \
  --auth LOGIN -au alice -ap "alice-password" \
  --from homelab+scanner@example.local \
  --to me@example.com \
  --header "Subject: dev test"
```

ユーザーは事前に管理 UI または psql で作成してください:

```sh
# argon2id ハッシュは gateway が作るので、開発中は管理 UI 経由で作成するのが楽。
# DB 直接の場合は以下のようにコード経由で hash 生成:
go run ./cmd/dev/hashpw -- "alice-password"
```

(※ `cmd/dev/hashpw` は現在リポジトリには入っていません。必要であれば
`internal/users.Store.Hash` を呼ぶ小さな補助コマンドを追加してください。)

## 7. テスト

```sh
go vet ./...
go test -race -count=1 ./...
```

カバーされている領域:

- `internal/alias` — `Decide` / `ValidateAlias` の全モード
- `internal/smtpd` — `ensureFromHeader` (新規挿入 / 置換 / 折り畳み / 区切り無し)
- `internal/sender` — `buildSendMailPayload` / `backoff`

E2E テスト (testcontainers) は未整備。将来追加する場合は `internal/users` と
`internal/mailqueue` が最も価値が高いです。

## 8. Helm chart の検証

```sh
helm lint deploy/helm/smtp-oauth-gateway
helm template test deploy/helm/smtp-oauth-gateway \
  --set azure.tenantID=x --set azure.clientID=x \
  --set azure.sharedMailbox=homelab@example.com \
  --set session.key=x --set postgres.dsn=postgres://x/y \
  --set oidc.clientSecret=x --set azure.clientSecret=x
```

## 9. Docker ビルド

```sh
docker build -f deploy/docker/Dockerfile -t smtp-oauth-gateway:dev .
```

distroless `nonroot` ユーザー (65532) で起動。特権ポート 587/465 は
Kubernetes Service 側で 25/587 へ NAT/LB する想定。直接 25 を listen したい
場合は `CAP_NET_BIND_SERVICE` を付与した上で port config を変更してください。

## 10. Commit / PR

- ブランチ: `claude/homelab-email-gateway-*` もしくは `feat/*`
- コミットメッセージ: imperative (`add smtp rate limiting`,
  `fix alias mismatch handling`)
- CI: `go vet`, `go build`, `go test -race`, `helm lint`, `helm template`

## 11. よくあるエラー

| エラー | 原因 | 対処 |
| --- | --- | --- |
| `config: parse env: ... required` | `APP_DB_DSN` / `APP_ADMIN_SESSION_KEY` 欠落 | env を設定 |
| `alias resolver: shared mailbox must be a full email` | `APP_AZURE_SHARED_MAILBOX` 不正 | `local@domain` 形式 |
| `oidc discover: ...` | Keycloak の `/.well-known/openid-configuration` に到達不可 | URL / DNS 確認 |
| `tls reloader: load keypair: no such file` | Cert パスが間違い | `ls` で存在確認 |
| `goose up: ... pq: SSL required` | DSN に `sslmode=disable` を付け忘れ | DSN 修正 |
