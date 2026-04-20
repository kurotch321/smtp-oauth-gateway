# Admin Guide

SMTP-to-OAuth ゲートウェイの管理コンソール (`/admin/*`) の使い方。

## 1. サインイン

`https://smtp-gateway-admin.homelab.example.ne.jp/admin` にアクセス →
「Sign in with Keycloak」を押すと OIDC (authorization_code + PKCE) で
Keycloak へリダイレクトされます。

- Keycloak 側で **`smtp-gateway-admin`** ロールを持つユーザーでログインして
  ください。ロールが無い場合は 403 で拒否され、監査ログに残ります。
- セッション有効期間は既定 12h (`APP_ADMIN_SESSION_MAX_AGE` で変更)。
- 「Logout」は Gateway 側のセッション Cookie を破棄するだけです。Keycloak
  側からもログアウトしたい場合は Keycloak アカウントコンソールを使います。

## 2. ユーザー管理 (`/admin/users`)

### 2.1 新規作成

1. `+ New User` → `username` に SMTP AUTH ログイン名を入力
   (英数・`.-_+@` のみ、128 字まで)。
2. `password` フィールドはランダム文字列が既定で入ります。必要なら独自の
   値に書き換え可能。
3. `alias_mode` を選択:
   - **none** — 共有メールボックスの primary (例: `homelab@example.ne.jp`) で送信
   - **plus** — `local+label@domain` 形式。`alias_value` には label のみ
     (例: `scanner`)
   - **full** — 完全なアドレス。`alias_value` に使いたいアドレスを入れる。
     **Exchange 側で共有メールボックスの SendAs エイリアスに事前登録が必要**
4. `Enabled` をチェックして Create。

> パスワードは作成直後の画面 / 監査ログ (hash のみ) の 2 箇所でしか見る
> 機会がありません。レガシー機器の設定に転記したら忘れてください。
> 忘れた場合は「Reset PW」で新しい値を発行できます。

### 2.2 編集

- `alias_mode`, `alias_value`, `enabled` の変更のみ可。`username` は読み取り
  専用 (変更したければ削除してから作り直し)。
- 変更は `user.update` として監査ログに記録。

### 2.3 削除 / 無効化

- **Delete** — 即座にレコードを削除。以後の SMTP AUTH は `user_not_found`
  で失敗。
- **Disable (Enabled をオフ)** — レコードは残したまま SMTP AUTH を拒否
  (`user_disabled`)。一時的に止めたい用途に。

### 2.4 パスワード再発行

`Reset PW` ボタン → 新しいパスワードが 1 度だけ表示されます。これを安全
チャネルでデバイス管理者に渡してください。

## 3. 監査ログ (`/admin/audit`)

最新 200 件を時系列 (新しい順) で表示。DB 上の保持期間は
`APP_DB_AUDIT_RETENTION` (既定 180 日)、6 時間おきに purge goroutine が
削除します。

主なアクション:

| action | 発生元 | details の主キー |
| --- | --- | --- |
| `admin.login` | 管理 UI | `sub`, `email` |
| `user.create` / `user.update` / `user.delete` | 管理 UI | `id`, `alias_mode`, `alias_value`, `enabled` |
| `password.reset` | 管理 UI | `id` |
| `smtp.auth.ok` / `smtp.auth.fail` | SMTP | `remote`, `reason` |
| `mail.sent` | SMTP / sender | `queue_id`, `from`, `to`, `bytes` |
| `mail.from_rewritten` | SMTP | `alias_mode`, 書換後の `from` |
| `mail.failed` | sender | `queue_id`, `attempts`, `reason`, `error` |

監査ログを外部 SIEM へ転送したい場合は PostgreSQL のレプリケーションや
`pg_dump` + 定期 rsync、もしくは別途 slog 出力をファイル経由で収集して
ください (本 MVP では外部 SIEM 連携を直接サポートしません)。

## 4. ヘルス (`/admin/health`)

- **Database** — `pgxpool.Ping` 結果
- **Microsoft Graph token** — Client Credentials でトークン取得できるか

本番監視には `/metrics` + Prometheus を使い、管理 UI のヘルスは障害時の
人による確認用としてください。

## 5. 運用上のベストプラクティス

- ユーザーは **デバイス/サービス単位** で 1 つ作るのが推奨。共有すると
  監査ログで責任追跡が困難になります。
- `alias_mode=plus` を積極的に使うと、受信側でフィルタやアドレス帳管理
  が楽になります (例: `homelab+nas@...`, `homelab+printer@...`)。
- `full` モードは Exchange 側で SendAs を通した実在アドレスに限定される
  ため、業務メール系 (`home@example.ne.jp` 等) にのみ使ってください。
- パスワードは **英数 + 記号 32 文字以上** を推奨。レガシー機器が短い
  パスワードしか受け付けない場合は plus モードで論理的に分離しつつ、
  利用シーンを最小権限 (レート制限 + SendAs 範囲) で囲うこと。

## 6. よくある質問

**Q. 管理 UI にログインできたのにユーザー CRUD できない。**
A. Keycloak の `smtp-gateway-admin` ロールは持っていますか?
CSRF ミスマッチ (ブラウザで Cookie をブロックしている) でも失敗します。

**Q. `full` モードで送ると Exchange 側で 5.7.x エラーになる。**
A. `alias_value` のアドレスが共有メールボックスの SendAs エイリアスとして
登録されていることを Exchange 管理センターで確認してください。

**Q. パスワード画面で password の値を記録し忘れた。**
A. `Reset PW` で再発行してください。旧パスワードは取り出せません
(argon2id ハッシュ保存)。

**Q. 同じ username を再利用してユーザーを作り直したい。**
A. 古いレコードを削除 → 新規作成してください。`username UNIQUE` 制約で
削除前は作れません。
