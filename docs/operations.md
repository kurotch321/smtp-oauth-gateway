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

## 9. デプロイ・アップグレード

### 9.1 初回デプロイ

```sh
kubectl create namespace smtp-oauth-gateway
helm upgrade --install smtp-oauth-gateway \
  ./deploy/helm/smtp-oauth-gateway \
  -n smtp-oauth-gateway \
  -f values.homelab.yaml
kubectl -n smtp-oauth-gateway rollout status deploy/smtp-oauth-gateway
kubectl -n smtp-oauth-gateway logs deploy/smtp-oauth-gateway --tail=50
```

`readyz` が 200 を返すまで待機 (DB Ping + マイグレーション完了が条件)。

### 9.2 アップグレード

1. 新しい image tag を push
2. `helm upgrade` で `image.tag` を更新
3. `strategy: Recreate` のため旧 Pod が停止してから新 Pod が起動
   (single-replica で mail_queue の排他を保証)
4. ダウンタイム中のメールは Legacy service 側で SMTP 再送 (多くの機器は
   25/retry を備える)

### 9.3 マイグレーション

- 起動時に `goose up` (`APP_DB_MIGRATE_ON_START=true`)
- マイグレーション履歴は `goose_db_version` テーブルで追跡
- 破壊的変更を避けたい場合は `APP_DB_MIGRATE_ON_START=false` にして、
  `goose -dir internal/db/migrations postgres "$DSN" up` を手動実行

### 9.4 バックアップ

**必ずバックアップ対象にするもの**:

- `gateway_users` — 全ユーザー設定 (復旧しないと AUTH 不能)
- `audit_log` — 監査証跡
- `mail_queue` — 未配送メール (データロスト時、送信側が再送しない場合は
  失われる)

推奨: PostgreSQL の論理バックアップを日次 (`pg_dump`) + WAL アーカイブ。
`gateway_users.password_hash` は argon2id のため安全に保存できますが、
DSN / Secret と合わせて暗号化ストレージに入れるのが安全です。

## 10. ランブック

### 10.1 「メールが届かない」

1. `swaks` で 250 が返るか確認 (SMTP ingress までは OK?)
2. `/admin/audit` で `mail.sent` または `mail.failed` を探す
3. `mail.failed` の場合:
   - `reason=max_retries` → Graph 側を確認 (400/403/404 など Retryable 判定
     されない応答)
   - `reason=non_retryable` → `error` フィールドを確認 (多くは
     `ApplicationAccessPolicy` で拒否、`Mail.Send` 権限不足)
4. `mail_queue` に残っている場合: ワーカーが届いていない = sender goroutine
   が落ちている疑い → `kubectl logs` で `worker` のログ確認

### 10.2 「AUTH がすべて失敗する」

1. `/admin/audit` で `smtp.auth.fail` の `reason`:
   - `user_not_found` — ユーザー ID が間違い/削除済み
   - `user_disabled` — 管理 UI で `Enabled` をオン
   - `bad_password` — パスワードを `Reset PW` で再発行
2. TLS ネゴシエーション失敗の可能性:
   - `kubectl logs` に TLS ハンドシェイクエラー
   - cert-manager Secret が更新されているか (`fsnotify` が拾ったかは
     `tls certificate reloaded` ログで確認)

### 10.3 「管理 UI にログインできない」

1. Keycloak 側で該当ユーザーが有効か
2. `smtp-gateway-admin` ロールが付与されているか
3. Gateway のログに `access denied: missing admin role` があれば Role 不足
4. `id_token verify failed` なら IdP のクロックずれ / issuer URL 設定ミス

### 10.4 「TLS 証明書が失効しそう」

- cert-manager は `renewBefore` で自動更新 (既定 720h 前)
- 自動更新が失敗している場合: `kubectl describe certificate <name>` で
  失敗理由 (DNS01 チャレンジ応答不能など) を確認
- 強制更新: `kubectl -n smtp-oauth-gateway delete secret smtp-oauth-gateway-smtp-tls`
  → cert-manager が即時再発行 → Gateway が fsnotify で再読込

### 10.5 「Pod が CrashLoopBackOff」

1. `kubectl logs --previous` で前回の終了理由を確認
2. よくある原因:
   - `config: parse env` — values の `required` 項目が未設定
   - `db open: dial tcp: ...` — DSN / PostgreSQL 側が到達不能
   - `oidc discover: ...` — Keycloak URL 誤りまたは到達不能
   - `alias resolver: ...` — `azure.sharedMailbox` が email 形式でない

## 11. トラブルシュート索引

| 症状 | 確認点 |
| --- | --- |
| AUTH が 530 で拒否 | STARTTLS 前に AUTH を送っていないか確認 |
| 535 認証失敗 | `audit_log` で `smtp.auth.fail` の `reason` を確認 |
| mail が送られない | Graph 側の Application Access Policy と `Mail.Send` 権限 |
| 450/429 で詰まる | ワーカーログと `mail_queue.last_error` を確認 |
| 共有メールボックス以外に送れてしまう | `New-ApplicationAccessPolicy` 未設定 |
| 3MB 以上で 552 | MVP 制限。分割送信または将来 `uploadSession` 対応を待つ |
| 552 size exceeded | `APP_SMTP_MAX_MESSAGE_SIZE` より大きい |
| 452 rate limit | `APP_SMTP_RATE_LIMIT_PER_MIN` を調整 |
| `full` モードで拒否される | Exchange 側 SendAs 未登録 |
| 管理 UI で 403 | Keycloak のロール割当を確認 |
| Metrics が取れない | `monitoring.serviceMonitor.enabled` / `APP_METRICS_ADDR` 疎通 |
