package gateway

import (
	"html/template"
	stdhttp "net/http"
	"net/url"
	"strings"
	"time"
)

// The login page is the human entry point when the browser cannot (or will not)
// show the native Basic-auth dialog. It is a plain, dependency-free HTML form so
// it renders in embedded WebViews (WeChat, in-app browsers) that never prompt
// for HTTP credentials. On success it plants a signed session cookie (see
// session.go) and redirects back to the page the user was trying to reach.

var loginTmpl = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sign in · niq</title>
<style>
*{box-sizing:border-box}
html,body{height:100%}
body{margin:0;display:flex;align-items:center;justify-content:center;
font:16px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;
background:#f5f5f7;color:#1d1d1f}
.card{width:100%;max-width:360px;margin:16px;padding:28px;background:#fff;
border-radius:16px;box-shadow:0 1px 3px rgba(0,0,0,.08),0 8px 32px rgba(0,0,0,.06)}
h1{margin:0 0 4px;font-size:20px}
p.sub{margin:0 0 20px;color:#6e6e73;font-size:14px}
label{display:block;margin:14px 0 6px;font-size:13px;color:#6e6e73}
input{width:100%;padding:12px 14px;font-size:16px;border:1px solid #d2d2d7;
border-radius:10px;background:#fff;outline:none}
input:focus{border-color:#0071e3;box-shadow:0 0 0 3px rgba(0,113,227,.15)}
button{width:100%;margin-top:22px;padding:13px;font-size:16px;font-weight:600;
color:#fff;background:#0071e3;border:0;border-radius:10px;cursor:pointer}
button:active{opacity:.85}
.err{margin:0 0 4px;padding:10px 12px;font-size:14px;color:#c0392b;
background:#fdecea;border-radius:10px}
</style>
</head>
<body>
<form class="card" method="post" action="/login">
<h1>niq</h1>
<p class="sub">Sign in to continue</p>
{{if .Error}}<p class="err">{{if .Token}}Incorrect API token.{{else}}Incorrect username or password.{{end}}</p>{{end}}
<input type="hidden" name="next" value="{{.Next}}">
{{if .Token}}
<label for="t">API token</label>
<input id="t" name="t" type="password" autocomplete="off" autocapitalize="none"
autocorrect="off" spellcheck="false" autofocus>
{{else}}
<label for="u">Username</label>
<input id="u" name="u" autocomplete="username" autocapitalize="none"
autocorrect="off" spellcheck="false" autofocus>
<label for="p">Password</label>
<input id="p" name="p" type="password" autocomplete="current-password">
{{end}}
<button type="submit">Sign in</button>
</form>
</body>
</html>
`))

// loginPageData is what the form template needs: where to go after signing in,
// whether the last attempt failed, and which credential the gateway accepts.
// A token-only gateway asks for a token; one with basic auth keeps the
// username/password form.
type loginPageData struct {
	Next  string
	Error bool
	Token bool
}

// handleLoginPage renders the form. Any already-valid session is sent back to
// where it was heading.
func (g *Gateway) handleLoginPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	user, pass := g.currentBasicAuth()
	basic := authEnabled(user, pass)
	hasTokens := g.tokens != nil && g.tokens.Len() > 0
	if !basic && !hasTokens {
		// No credential to check: a login page here would only loop. Say so.
		stdhttp.Error(w, "niq: this gateway is not configured for password sign-in", stdhttp.StatusNotFound)
		return
	}
	if basic {
		if validSessionValue(user, pass, cookieValue(r, sessionCookieName), time.Now()) {
			stdhttp.Redirect(w, r, next, stdhttp.StatusSeeOther)
			return
		}
	} else if _, valid := g.tokens.Verify(cookieValue(r, tokenCookieName)); valid {
		stdhttp.Redirect(w, r, next, stdhttp.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	loginTmpl.Execute(w, loginPageData{
		Next:  next,
		Error: r.URL.Query().Get("error") != "",
		Token: !basic,
	})
}

// handleLoginSubmit validates the posted credential and, on success, sets the
// matching cookie. `t` carries an API token; `u`/`p` carry the basic-auth pair.
// Failures bounce back to the form with an error flag.
func (g *Gateway) handleLoginSubmit(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if err := r.ParseForm(); err != nil {
		stdhttp.Error(w, "bad form", stdhttp.StatusBadRequest)
		return
	}
	next := safeNext(r.PostForm.Get("next"))

	if tok := strings.TrimSpace(r.PostForm.Get("t")); tok != "" {
		if g.tokens == nil {
			stdhttp.Redirect(w, r,
				"/login?error=1&next="+url.QueryEscape(next), stdhttp.StatusSeeOther)
			return
		}
		if _, valid := g.tokens.Verify(tok); !valid {
			stdhttp.Redirect(w, r,
				"/login?error=1&next="+url.QueryEscape(next), stdhttp.StatusSeeOther)
			return
		}
		setTokenCookie(w, r, tok)
		stdhttp.Redirect(w, r, next, stdhttp.StatusSeeOther)
		return
	}

	wantUser, wantPass := g.currentBasicAuth()
	user, pass := r.PostForm.Get("u"), r.PostForm.Get("p")
	if !authEnabled(wantUser, wantPass) ||
		!secureEqual(user, wantUser) || !secureEqual(pass, wantPass) {
		stdhttp.Redirect(w, r,
			"/login?error=1&next="+url.QueryEscape(next), stdhttp.StatusSeeOther)
		return
	}

	stdhttp.SetCookie(w, &stdhttp.Cookie{
		Name:     sessionCookieName,
		Value:    sessionValue(wantUser, wantPass, time.Now()),
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: stdhttp.SameSiteLaxMode,
		MaxAge:   int(sessionTTL / time.Second),
	})
	stdhttp.Redirect(w, r, next, stdhttp.StatusSeeOther)
}

// setTokenCookie plants the token cookie after a successful token sign-in. It
// holds the plaintext token (the store keeps only digests, so it cannot mint a
// signed value the way basic-auth sessions do); the cookie is HttpOnly and
// same-site, so page scripts cannot read it.
func setTokenCookie(w stdhttp.ResponseWriter, r *stdhttp.Request, token string) {
	stdhttp.SetCookie(w, &stdhttp.Cookie{
		Name:     tokenCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: stdhttp.SameSiteLaxMode,
		MaxAge:   int(sessionTTL / time.Second),
	})
}

// handleLogout clears the session cookie.
func (g *Gateway) handleLogout(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	for _, name := range []string{sessionCookieName, tokenCookieName} {
		stdhttp.SetCookie(w, &stdhttp.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecureRequest(r),
			SameSite: stdhttp.SameSiteLaxMode,
			MaxAge:   -1,
		})
	}
	stdhttp.Redirect(w, r, "/login", stdhttp.StatusSeeOther)
}

// isAuthPath reports the endpoints the auth gate must let through untouched:
// the login form, its submit, and logout. Everything else stays gated.
func isAuthPath(r *stdhttp.Request) bool {
	switch r.URL.Path {
	case "/login", "/logout":
		return true
	}
	return false
}

// browserNavigation reports whether the request is a top-level page load, the
// case worth answering with a redirect to the login form. Assets and API calls
// are not navigations and keep the plain 401 (they carry no HTML to show).
func browserNavigation(r *stdhttp.Request) bool {
	if r.Method != stdhttp.MethodGet && r.Method != stdhttp.MethodHead {
		return false
	}
	if r.Header.Get("Sec-Fetch-Mode") == "navigate" {
		return true
	}
	return wantsHTML(r)
}

// safeNext clamps a post-login redirect target to a same-origin absolute path so
// the `next` parameter cannot be used as an open redirect. Anything suspicious
// falls back to the site root.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.Contains(next, "\\") || strings.ContainsAny(next, "\r\n") {
		return "/"
	}
	return next
}

func cookieValue(r *stdhttp.Request, name string) string {
	if c, err := r.Cookie(name); err == nil {
		return c.Value
	}
	return ""
}

// isSecureRequest reports whether the client believes it is on HTTPS. Direct
// TLS is obvious; behind a typical tunnel/reverse proxy the scheme arrives in
// X-Forwarded-Proto. Setting the cookie Secure only when true keeps an http LAN
// deployment working while still hardening an https one.
func isSecureRequest(r *stdhttp.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
