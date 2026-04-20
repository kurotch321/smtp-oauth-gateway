# Operations Guide

SMTP-to-OAuth ゲートウェイの運用前提と外部システム (Azure AD / Exchange
Online / Keycloak / PostgreSQL / cert-manager) の設定手順をまとめます。

## 1. Azure AD アプリ登録

1. Entra 管理センター → アプリの登録 → 新規登録
   - サポートされるアカウントの種類: 単一テナント
   - リダイレクト URI は不要
2. API のアクセス許可 → **Microsoft Graph** → **Application permissions** →
   `Mail.Send` を追加 → **管理者の同意を与える**
3. 証明書とシークレット → 新しいクライアントシークレットを発行し、値を
   `azure.clientSecret` または `azure.existingSecret` に登録
4. **必須**: 共有メールボックスに絞り込むために `ApplicationAccessPolicy`
   を PowerShell で登録:

   ```powershell
   # PowerShell: Exchange Online Management V3
   Connect-ExchangeOnline
   New-DistributionGroup -Name "SmtpOAuthGatewayAllowed" -Type Security -Members homelab@example.ne.jp
   New-ApplicationAccessPolicy -AppId <appId> -PolicyScopeGroupId SmtpOAuthGatewayAllowed \
     -AccessRight RestrictAccess -Description "SMTP OAuth gateway: shared mailbox only"
   Test-ApplicationAccessPolicy -Identity homelab@example.ne.jp -AppId <appId>  # Granted
   Test-ApplicationAccessPolicy -Identity boss@example.ne.jp    -AppId <appId>  # Denied
   ```

## 2. 共有メールボックス / SendAs

- 共有メールボックスは Exchange 管理センターで作成。plus-addressing は
  テナント全体で既定 ON (`Set-OrganizationConfig -AllowPlusAddressInRecipients $true`)。
- `full` モードで使う別アドレスは共有メールボックスの **SendAs エイリアス**
  として事前登録。ゲートウェイ側では実在チェックを行いません。

## 3. Keycloak

1. Realm で `confidential` の Client (Client ID: `smtp-oauth-gateway`) を作成
2. Valid Redirect URI: `https://smtp-gateway-admin.homelab.example.ne.jp/oidc/callback`
3. Client Role `smtp-gateway-admin` を定義、ユーザーに割当
4. Client Scope で `groups` または `realm_access.roles` が ID トークンに
   含まれるよう設定

## 4. cert-manager

- HomeLab 既設の `ClusterIssuer` (例: Let's Encrypt DNS01) が必要
- SMTP 用の FQDN は Helm values `smtp.tls.certManager.dnsNames` に設定
- 管理 UI の FQDN は `admin.ingress.host` と `admin.ingress.annotations` で
  自動発行

## 5. PostgreSQL

- 外部で用意した DSN を `postgres.dsn` または `postgres.existingSecret`
  (`APP_DB_DSN` キー) で注入
- 初回起動時に `APP_DB_MIGRATE_ON_START=true` で自動マイグレーション
- `audit_log` の保持期間は `postgres.auditRetention` (既定 180 日)

## 6. SMTP TLS

- `smtp.tls.certManager.enabled=true` で chart が Certificate CRD を作成
- 既存 Secret を使う場合: `smtp.tls.certManager.enabled=false` +
  `smtp.tls.existingSecret`
- Pod は `fsnotify` で `/tls/smtp` を監視しており、cert-manager が Secret
  を更新すると自動で TLS config を再読込 (再起動不要)

## 7. 監査ログの見方

管理コンソール `/admin/audit` で最新 200 件を表示。主なアクション:

| action | 説明 |
| --- | --- |
| `user.create` / `user.update` / `user.delete` | 管理 UI からの CRUD |
| `password.reset` | パスワード再発行 |
| `smtp.auth.ok` / `smtp.auth.fail` | SMTP AUTH 成否 |
| `mail.sent` / `mail.failed` / `mail.from_rewritten` | 送信結果 |
| `admin.login` | 管理 UI への OIDC ログイン |

## 8. メトリクス

`/metrics` (default `:9090`) で以下を公開:

- `auth_ok_total`, `auth_failed_total`
- `mail_queued_total`, `mail_rejected_total{reason}`
- `mail_sent_total`, `mail_failed_total{reason}`, `mail_retried_total`

Prometheus Operator を利用する場合は `monitoring.serviceMonitor.enabled=true`
を設定。

## 9. トラブルシュート

| 症状 | 確認点 |
| --- | --- |
| AUTH が 530 で拒否 | STARTTLS 前に AUTH を送っていないか確認 |
| 535 認証失敗 | `audit_log` で `smtp.auth.fail` の `reason` を確認 |
| mail が送られない | Graph 側の Application Access Policy と `Mail.Send` 権限 |
| 450/429 で詰まる | ワーカーログと `mail_queue.last_error` を確認 |
| 共有メールボックス以外に送れてしまう | `New-ApplicationAccessPolicy` 未設定 |
