# Security

想定脅威と現在の対策、および運用上の推奨事項。HomeLab 向けの single-tenant
前提ですが、社内向けに公開する場合にも参考になる粒度でまとめます。

## 1. 認証・認可

### 1.1 SMTP AUTH

- **TLS 必須**: 非 TLS では `AUTH` を advertise しません
  (`AuthMechanisms()` が空配列を返す)。AUTH を直接送ると 538 でエラー。
- **argon2id**: デフォルトパラメータ (`t=1, m=64MB, p=2`) で保存。強度は
  `alexedwards/argon2id.DefaultParams` に従います。
- **固定最小レイテンシ**: `APP_SMTP_AUTH_MIN_LATENCY` (既定 200ms) まで
  待ってから応答を返し、ユーザー存在判定のタイミング攻撃を緩和。
- **アカウントロックなし**: ブルートフォースは上流 (Ingress / fail2ban 等)
  で IP ベースの制限をかけてください。大量失敗は `auth_failed_total` の
  アラートで検知可能。
- **レート制限**: 1 ユーザーあたり既定 30 msg/min。`APP_SMTP_RATE_LIMIT_PER_MIN`
  で調整。

### 1.2 管理 UI

- **OIDC authorization_code + PKCE**: `code_challenge_method=S256`
- **nonce 検証**: ID トークンの `nonce` がセッション開始時の値と一致する
  ことを確認
- **ロールチェック**: `groups` クレームか `realm_access.roles` に
  `APP_OIDC_ADMIN_ROLE` (既定 `smtp-gateway-admin`) があるユーザーのみ許可
- **セッション Cookie**: HMAC-SHA256 署名 + `HttpOnly` + `SameSite=Lax`
  + `Secure` (既定)。鍵は `APP_ADMIN_SESSION_KEY` から sha256 で派生。
- **CSRF**: 状態変更 POST 全てにトークンを要求。定数時間比較。

### 1.3 Microsoft Graph

- **Client Credentials**: ユーザーコンテキスト不要。クライアントシークレット
  (または証明書認証に将来拡張) で tenant/app を認証。
- **`ApplicationAccessPolicy` 必須**: Azure AD アプリの `Mail.Send` 権限は
  テナント全体のメールボックスを送れてしまうため、**必ず共有メールボックス
  のみに絞る** ポリシーを事前設定してください (docs/operations.md §1)。

## 2. 秘密情報の扱い

- 秘匿値 (`APP_DB_DSN`, `APP_ADMIN_SESSION_KEY`, `APP_OIDC_CLIENT_SECRET`,
  `APP_AZURE_CLIENT_SECRET`) は Kubernetes Secret 経由で注入。Helm chart は
  `existingSecret` 参照を第一推奨とし、values 直書きは開発時のみ想定。
- External Secrets Operator 等を使って Vault / SOPS と連携するのが望ましい。
- **ログに秘密を書かない**: slog でユーザー名・remote アドレス・エラー
  メッセージは残すが、パスワード / ハッシュ / アクセストークンは出力しない
  ことを `internal/smtpd/backend.go` / `internal/sender/graph.go` で担保。

## 3. ネットワーク分離

- Helm chart の `networkPolicy.enabled` を `true` にすると、`allowedNamespaces`
  のみからの ingress を許可し、egress は `- {}` で全許可 (Graph / Keycloak
  への outbound を許す)。必要に応じて egress も絞ってください。
- 管理 UI は Ingress 経由の HTTPS のみ推奨。LAN 内の無制限アクセスを
  前提にしないこと。
- SMTP Service は `type: ClusterIP` が既定。MetalLB / NodePort で外部公開
  するときは送信元 IP を絞る (HomeLab 内 VLAN 限定) か、クライアント認証を
  追加してください。

## 4. TLS

- SMTP: 587/STARTTLS 必須。非 TLS の AUTH は拒否。
- 465/implicit TLS も有効化可能 (`smtp.implicitTLS.enabled`)。
- cert-manager で発行した証明書を Secret mount、`fsnotify` でホットリロード
  (最小ダウンタイム)。`MinVersion: TLS 1.2`。
- 管理 UI は Ingress の TLS で終端。`Secure` Cookie が保たれるよう HTTPS
  強制 (nginx annotation `force-ssl-redirect`)。

## 5. 依存ライブラリ

主要な外部依存:

| Package | 目的 | 備考 |
| --- | --- | --- |
| `github.com/emersion/go-smtp` | SMTP サーバ | v0.24.x |
| `github.com/emersion/go-sasl` | SASL 基盤 (PLAIN) | LOGIN は本リポジトリ内で実装 |
| `github.com/alexedwards/argon2id` | パスワードハッシュ | Default params |
| `github.com/AzureAD/microsoft-authentication-library-for-go` | MSAL (Graph) | |
| `github.com/coreos/go-oidc/v3` | OIDC | |
| `golang.org/x/oauth2` | PKCE authorize flow | |
| `github.com/jackc/pgx/v5` | PostgreSQL | pgxpool |
| `github.com/pressly/goose/v3` | マイグレーション | |
| `github.com/prometheus/client_golang` | メトリクス | |

CVE 対応は `go list -m -u all` で素早く確認し、パッチバージョンを上げた
`go.mod` を PR で出すことを推奨。

## 6. 監査証跡

- 監査は PostgreSQL の `audit_log` に残すため、DB バックアップが監査保全の
  最終手段になります。`APP_DB_AUDIT_RETENTION` (既定 180 日) を自社ポリシー
  に合わせて調整し、長期保全が必要なら DB 全体の論理バックアップを定期化
  してください。
- 認証成功も `smtp.auth.ok` として記録されるので、長時間ログインして
  いなかったアカウントが突然送信し始めたなどのパターンを検知可能。

## 7. 障害・インシデント対応

- **認証情報漏洩**:
  - 管理 UI: Keycloak 側でユーザーを無効化 + Gateway のセッション Cookie を
    短期化 (`APP_ADMIN_SESSION_MAX_AGE`)。必要なら `APP_ADMIN_SESSION_KEY`
    をローテートして全セッション失効。
  - SMTP: 管理 UI で当該 user を Disabled に。必要なら `user.delete`。
- **Azure クライアントシークレット漏洩**:
  - Entra 管理センターで当該 Secret を失効し、新しい Secret を発行。
  - Helm chart の `azure.clientSecret` / Secret を更新して再デプロイ。
  - `ApplicationAccessPolicy` が機能しているかを `Test-ApplicationAccessPolicy`
    で確認。

## 8. 本 MVP での制限 (セキュリティ観点)

- DSN / Secret のマウント先は read-only ファイルマウントを前提としていて、
  `/tmp` のみ書込可 (`readOnlyRootFilesystem: true`)。
- DSN や Client Secret のローテートは Pod 再起動を伴います (envFrom のため)。
- WebAuthn 等の追加 MFA は未サポート。Keycloak 側で MFA を強制してください。
- Rate limit は **1 pod 内のメモリ** で管理するため、multi-replica 化する
  場合は Redis 等の共有ストレージに差し替えが必要。

## 9. 推奨運用ルール

1. Keycloak で管理者アカウントには MFA を強制
2. レガシー機器のパスワードはデバイスごとにユニーク、32 文字以上
3. 送信量・失敗率を Prometheus アラートで監視
   (例: `rate(auth_failed_total[5m]) > 5`)
4. 四半期に 1 回 `ApplicationAccessPolicy` の有効性を `Test-` で再検証
5. 四半期に 1 回 `APP_ADMIN_SESSION_KEY` をローテーション
6. SMTP 公開サブネットは HomeLab 内 VLAN (10.0.0.0/8 等) に限定
