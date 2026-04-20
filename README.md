# smtp-oauth-gateway

HomeLab SMTP-to-OAuth ゲートウェイ。Microsoft 365 / Exchange Online が
Basic Auth SMTP を廃止した環境で、SMTP AUTH しか喋れないレガシーな
HomeLab 内サービスと Exchange Online の共有メールボックスを橋渡しします。

## 何をするもの?

```
Legacy service ──SMTP AUTH──▶ smtp-oauth-gateway ──Graph sendMail──▶ Microsoft 365
                                     │ (OIDC)
                                 Keycloak SSO
```

- `587 / STARTTLS` または `465 / implicit TLS` で SMTP Submission を受け付け
- AUTH PLAIN / LOGIN をサポート（TLS 必須）
- 認証後、Microsoft Graph `/users/{sharedMailbox}/sendMail` で Client
  Credentials フローを使って送信
- 送信元アドレスは 3 モード (`none` / `plus` / `full`) をユーザーごとに設定
- 管理コンソールは Keycloak OIDC で SSO、ユーザー CRUD / 監査ログ表示
- Prometheus `/metrics` と `/healthz` / `/readyz` を公開

## 構成図

詳細は [docs/operations.md](docs/operations.md) を参照。

## 前提 (外部側で実施)

1. **Azure AD アプリ登録**: `Mail.Send` Application 権限 + admin consent、
   `New-ApplicationAccessPolicy` で対象アプリを共有メールボックスに限定。
2. **共有メールボックス**: plus-addressing は既定で有効。`full` モードで使う
   アドレスは共有メールボックスの SendAs / Email Alias として追加。
3. **Keycloak**: `confidential` クライアント、`smtp-gateway-admin` ロール割当。
4. **cert-manager**: HomeLab の `ClusterIssuer` (Let's Encrypt DNS01 等)。
5. **PostgreSQL**: 外部で用意した DSN を values で注入。

## Helm でデプロイ

```sh
helm upgrade --install smtp-oauth-gateway ./deploy/helm/smtp-oauth-gateway \
  --namespace smtp-oauth-gateway --create-namespace \
  -f values.homelab.yaml
```

`values.homelab.yaml` の雛形は `deploy/helm/smtp-oauth-gateway/values.yaml`。

## SMTP 送信テスト

```sh
swaks --server smtp-gateway.homelab.lan:587 --tls \
  --auth LOGIN -au alice -ap "<password>" \
  --from homelab+scanner@example.ne.jp \
  --to me@example.com \
  --header "Subject: hello from homelab"
```

## 開発

```sh
go test ./...
go build ./cmd/gateway
```

## ライセンス

MIT (or project default).
