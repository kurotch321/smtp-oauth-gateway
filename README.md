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

- `587 / STARTTLS` または `465 / implicit TLS` で SMTP Submission を受付
- AUTH PLAIN / LOGIN をサポート（TLS 必須）
- 認証後、Microsoft Graph `/users/{sharedMailbox}/sendMail` で Client
  Credentials フローを使って送信
- 送信元アドレスは 3 モード (`none` / `plus` / `full`) をユーザーごとに設定
- 管理コンソールは Keycloak OIDC で SSO、ユーザー CRUD / 監査ログ表示
- Prometheus `/metrics` と `/healthz` / `/readyz` を公開
- Docker (distroless) + Helm chart (cert-manager 連携) で HomeLab K8s にデプロイ

## ドキュメント

| 対象 | ドキュメント |
| --- | --- |
| アーキテクチャ全体と内部フロー | [docs/architecture.md](docs/architecture.md) |
| 環境変数 / Helm values リファレンス | [docs/configuration.md](docs/configuration.md) |
| 管理 UI の使い方 (ユーザー CRUD, 監査) | [docs/admin-guide.md](docs/admin-guide.md) |
| 開発者向けセットアップ / テスト | [docs/development.md](docs/development.md) |
| 脅威モデル / セキュリティ運用 | [docs/security.md](docs/security.md) |
| Azure / Keycloak / 運用ランブック | [docs/operations.md](docs/operations.md) |

## 前提 (外部側で実施)

1. **Azure AD アプリ登録**: `Mail.Send` Application 権限 + admin consent、
   `New-ApplicationAccessPolicy` で対象アプリを共有メールボックスに限定
2. **共有メールボックス**: plus-addressing は既定で有効。`full` モードで
   使うアドレスは共有メールボックスの SendAs / Email Alias として追加
3. **Keycloak**: `confidential` クライアント、`smtp-gateway-admin` ロール割当
4. **cert-manager**: HomeLab の `ClusterIssuer` (Let's Encrypt DNS01 等)
5. **PostgreSQL**: 外部で用意した DSN を Helm values で注入

詳しくは [docs/operations.md](docs/operations.md) を参照。

## Helm でデプロイ

```sh
helm upgrade --install smtp-oauth-gateway ./deploy/helm/smtp-oauth-gateway \
  --namespace smtp-oauth-gateway --create-namespace \
  -f values.homelab.yaml
```

`values.homelab.yaml` の書き方は [docs/configuration.md](docs/configuration.md)
の最小構成例を参照。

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
helm lint deploy/helm/smtp-oauth-gateway
```

詳しくは [docs/development.md](docs/development.md)。

## ステータス

MVP (v0.1.0): SMTP 受信 / Graph 送信 / 管理 UI / メトリクス / 監査ログ /
Helm chart まで実装済。今後の拡張候補:

- 3MB 超過メッセージの `uploadSession` 対応
- 配送失敗時の DSN 返信
- multi-replica 対応 (rate limit を Redis に外出し)
- WebAuthn / TOTP など追加 MFA (現状は Keycloak 側で対応)
- 複数共有メールボックスへの動的ルーティング

## ライセンス

MIT (or project default).
