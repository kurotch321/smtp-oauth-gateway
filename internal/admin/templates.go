package admin

import (
	"html/template"
)

const baseLayout = `<!doctype html>
<html lang="ja">
<head>
<meta charset="utf-8">
<title>{{.Title}} - SMTP OAuth Gateway</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>
body { font-family: system-ui, -apple-system, sans-serif; margin: 0; background: #f6f7f9; color: #1f2328; }
header { background: #0f172a; color: #fff; padding: 12px 20px; display: flex; gap: 16px; align-items: center; }
header a { color: #fff; text-decoration: none; margin-right: 12px; }
header .spacer { flex: 1; }
main { max-width: 1080px; margin: 24px auto; padding: 0 20px; }
h1 { font-size: 20px; margin: 0 0 16px; }
table { width: 100%; border-collapse: collapse; background: #fff; box-shadow: 0 1px 2px rgba(0,0,0,.05); border-radius: 6px; overflow: hidden; }
th, td { padding: 10px 12px; border-bottom: 1px solid #e5e7eb; text-align: left; font-size: 14px; vertical-align: top; }
th { background: #f1f5f9; }
form.inline { display: inline; }
button, .btn { background: #0f172a; color: #fff; border: 0; padding: 6px 10px; border-radius: 4px; cursor: pointer; font-size: 13px; text-decoration: none; display: inline-block; }
button.danger, .btn.danger { background: #b91c1c; }
button.muted, .btn.muted { background: #64748b; }
label { display: block; margin: 12px 0 4px; font-weight: 600; font-size: 13px; }
input, select, textarea { padding: 6px 8px; border: 1px solid #cbd5e1; border-radius: 4px; font-size: 14px; width: 100%; box-sizing: border-box; }
.card { background: #fff; padding: 20px; border-radius: 6px; box-shadow: 0 1px 2px rgba(0,0,0,.05); }
.flash { background: #dcfce7; color: #166534; padding: 10px 12px; border-radius: 4px; margin-bottom: 12px; }
.error { background: #fee2e2; color: #991b1b; padding: 10px 12px; border-radius: 4px; margin-bottom: 12px; }
.muted { color: #64748b; font-size: 12px; }
code { background: #e2e8f0; padding: 2px 4px; border-radius: 3px; }
</style>
</head>
<body>
<header>
  <strong>SMTP OAuth Gateway</strong>
  <a href="/admin/users">Users</a>
  <a href="/admin/audit">Audit</a>
  <a href="/admin/health">Health</a>
  <span class="spacer"></span>
  {{if .User}}<span>{{.User}}</span> <a href="/admin/logout">Logout</a>{{end}}
</header>
<main>
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
{{if .Error}}<div class="error">{{.Error}}</div>{{end}}
{{template "content" .}}
</main>
</body></html>`

const usersListTpl = `{{define "content"}}
<h1>Gateway Users</h1>
<p><a class="btn" href="/admin/users/new">+ New User</a></p>
<table>
<thead><tr><th>Username</th><th>Alias Mode</th><th>Alias Value</th><th>Enabled</th><th>Last Used</th><th></th></tr></thead>
<tbody>
{{range .Users}}
<tr>
  <td><a href="/admin/users/{{.ID}}">{{.Username}}</a></td>
  <td>{{.AliasMode}}</td>
  <td>{{if .AliasValue}}<code>{{.AliasValue}}</code>{{else}}<span class="muted">—</span>{{end}}</td>
  <td>{{if .Enabled}}yes{{else}}<span class="muted">no</span>{{end}}</td>
  <td>{{if .LastUsedAt}}{{.LastUsedAt.Format "2006-01-02 15:04:05"}}{{else}}<span class="muted">—</span>{{end}}</td>
  <td>
    <a class="btn muted" href="/admin/users/{{.ID}}">Edit</a>
    <form class="inline" method="POST" action="/admin/users/{{.ID}}/reset">
      <input type="hidden" name="csrf" value="{{$.CSRF}}">
      <button class="muted" type="submit" onclick="return confirm('Reset password for {{.Username}}?')">Reset PW</button>
    </form>
    <form class="inline" method="POST" action="/admin/users/{{.ID}}/delete">
      <input type="hidden" name="csrf" value="{{$.CSRF}}">
      <button class="danger" type="submit" onclick="return confirm('Delete {{.Username}}?')">Delete</button>
    </form>
  </td>
</tr>
{{else}}
<tr><td colspan="6" class="muted">No users yet.</td></tr>
{{end}}
</tbody>
</table>
{{end}}`

const userFormTpl = `{{define "content"}}
<h1>{{if .IsNew}}Create User{{else}}Edit {{.Form.Username}}{{end}}</h1>
<div class="card">
<form method="POST" action="{{.Action}}">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<label>Username (SMTP AUTH login)</label>
<input name="username" value="{{.Form.Username}}" {{if not .IsNew}}readonly{{end}} required>

{{if .IsNew}}
<label>Password</label>
<input name="password" type="text" value="{{.GeneratedPW}}" required>
<p class="muted">Auto-generated; share once with the client. It will not be shown again.</p>
{{end}}

<label>Alias mode</label>
<select name="alias_mode">
  <option value="none" {{if eq .Form.AliasMode "none"}}selected{{end}}>none (shared mailbox primary)</option>
  <option value="plus" {{if eq .Form.AliasMode "plus"}}selected{{end}}>plus (local+label)</option>
  <option value="full" {{if eq .Form.AliasMode "full"}}selected{{end}}>full (SendAs email)</option>
</select>

<label>Alias value</label>
<input name="alias_value" value="{{.Form.AliasValue}}">
<p class="muted">plus: label only (e.g. <code>scanner</code>). full: a full address that must already be configured as a SendAs alias on the shared mailbox in Exchange.</p>

<label><input type="checkbox" name="enabled" {{if .Form.Enabled}}checked{{end}}> Enabled</label>
<p></p>
<button type="submit">{{if .IsNew}}Create{{else}}Save{{end}}</button>
<a class="btn muted" href="/admin/users">Cancel</a>
</form>
</div>
{{if .NewPassword}}
<div class="card" style="margin-top:20px">
<strong>Password (only shown once)</strong>
<pre><code>{{.NewPassword}}</code></pre>
</div>
{{end}}
{{end}}`

const auditTpl = `{{define "content"}}
<h1>Audit Log</h1>
<table>
<thead><tr><th>Timestamp</th><th>Actor</th><th>Action</th><th>Target</th><th>Details</th></tr></thead>
<tbody>
{{range .Entries}}
<tr>
<td>{{.At.Format "2006-01-02 15:04:05"}}</td>
<td>{{.Actor}}</td>
<td><code>{{.Action}}</code></td>
<td>{{.Target}}</td>
<td><pre style="margin:0;font-size:12px;white-space:pre-wrap">{{.DetailsJSON}}</pre></td>
</tr>
{{else}}
<tr><td colspan="5" class="muted">No entries.</td></tr>
{{end}}
</tbody>
</table>
{{end}}`

const healthTpl = `{{define "content"}}
<h1>Health</h1>
<table>
<tr><th>Check</th><th>Status</th><th>Details</th></tr>
<tr><td>Database</td><td>{{if .DBOK}}OK{{else}}FAIL{{end}}</td><td>{{.DBError}}</td></tr>
<tr><td>Microsoft Graph token</td><td>{{if .GraphOK}}OK{{else}}FAIL{{end}}</td><td>{{.GraphError}}</td></tr>
</table>
{{end}}`

const loginTpl = `{{define "content"}}
<div class="card">
<h1>Sign in</h1>
<p>Administrative console. Sign in with your Keycloak account.</p>
<form method="POST" action="/admin/login">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<button type="submit">Sign in with Keycloak</button>
</form>
</div>
{{end}}`

var (
	tplUsersList = template.Must(template.New("base").Parse(baseLayout))
	tplUserForm  = template.Must(template.New("base").Parse(baseLayout))
	tplAudit     = template.Must(template.New("base").Parse(baseLayout))
	tplHealth    = template.Must(template.New("base").Parse(baseLayout))
	tplLogin     = template.Must(template.New("base").Parse(baseLayout))
)

func init() {
	template.Must(tplUsersList.Parse(usersListTpl))
	template.Must(tplUserForm.Parse(userFormTpl))
	template.Must(tplAudit.Parse(auditTpl))
	template.Must(tplHealth.Parse(healthTpl))
	template.Must(tplLogin.Parse(loginTpl))
}
