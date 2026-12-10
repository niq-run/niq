package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestNavigationRedirectsToLogin: an unauthenticated top-level page load from a
// remote peer is redirected to our form, not handed a bare 401 (the case that
// breaks in WeChat's WebView, which never shows the Basic-auth prompt).
func TestNavigationRedirectsToLogin(t *testing.T) {
	hit := false
	h := BasicAuth("alice", "s3cret", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))

	navigate := func() *httptest.ResponseRecorder {
		hit = false
		req := httptest.NewRequest("GET", "/p/abc/", nil)
		req.RemoteAddr = "203.0.113.7:5555"
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	rr := navigate()
	if hit {
		t.Fatal("unauthenticated navigation reached the handler")
	}
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rr.Code)
	}
	loc := rr.Header().Get("Location")
	if !strings.HasPrefix(loc, "/login?next=") {
		t.Fatalf("Location = %q, want /login?next=...", loc)
	}
	if u, err := url.Parse(loc); err == nil && u.Query().Get("next") != "/p/abc/" {
		t.Fatalf("next = %q, want /p/abc/", u.Query().Get("next"))
	}

	// A non-navigational request (asset/API) keeps the plain challenge.
	hit = false
	req := httptest.NewRequest("GET", "/p/abc/main.js", nil)
	req.RemoteAddr = "203.0.113.7:5555"
	req.Header.Set("Accept", "*/*")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if hit || rr.Code != http.StatusUnauthorized || rr.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("asset: hit=%v code=%d www=%q, want 401 challenge", hit, rr.Code, rr.Header().Get("WWW-Authenticate"))
	}
}

// TestLoginFormSetsWorkingSession: a correct POST plants a cookie that the gate
// then accepts without any Authorization header.
func TestLoginFormSetsWorkingSession(t *testing.T) {
	g := New("")
	g.SetBasicAuth("alice", "s3cret")

	form := url.Values{"u": {"alice"}, "p": {"s3cret"}, "next": {"/p/abc/"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "203.0.113.7:5555"
	rr := httptest.NewRecorder()
	g.handleLoginSubmit(rr, req)

	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/p/abc/" {
		t.Fatalf("login: code=%d loc=%q", rr.Code, rr.Header().Get("Location"))
	}
	cookies := rr.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName {
		t.Fatalf("no session cookie set: %+v", cookies)
	}
	session := cookies[0]

	// The cookie alone passes the gate from a remote peer.
	hit := false
	h := BasicAuth("alice", "s3cret", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	req2 := httptest.NewRequest("GET", "/", nil)
	req2.RemoteAddr = "203.0.113.7:5555"
	req2.AddCookie(session)
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)
	if !hit || rr2.Code != http.StatusOK {
		t.Fatalf("session cookie: hit=%v code=%d, want 200", hit, rr2.Code)
	}

	// A wrong password leaves no cookie and bounces back to the form.
	badForm := url.Values{"u": {"alice"}, "p": {"nope"}, "next": {"/"}}
	req3 := httptest.NewRequest("POST", "/login", strings.NewReader(badForm.Encode()))
	req3.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr3 := httptest.NewRecorder()
	g.handleLoginSubmit(rr3, req3)
	if len(rr3.Result().Cookies()) != 0 {
		t.Fatal("bad password must not set a session cookie")
	}
	if loc := rr3.Header().Get("Location"); !strings.Contains(loc, "error=1") {
		t.Fatalf("bad login Location = %q, want error bounce", loc)
	}
}

// TestSessionInvalidatedByPasswordChange: sessions are keyed by the credentials,
// so rotating the password drops every outstanding cookie.
func TestSessionInvalidatedByPasswordChange(t *testing.T) {
	now := time.Now()
	v := sessionValue("alice", "s3cret", now)
	if !validSessionValue("alice", "s3cret", v, now) {
		t.Fatal("fresh session should verify")
	}
	if validSessionValue("alice", "newpass", v, now) {
		t.Fatal("session survived a password change")
	}
	if validSessionValue("alice", "s3cret", v, now.Add(sessionTTL+time.Minute)) {
		t.Fatal("expired session still verifies")
	}
	if validSessionValue("alice", "s3cret", "garbage", now) {
		t.Fatal("malformed session verified")
	}
}

func TestSafeNext(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", "/"},
		{"/p/abc/", "/p/abc/"},
		{"//evil.com", "/"},
		{"https://evil.com", "/"},
		{"/ok\\evil", "/"},
		{"/ok\nx", "/"},
	} {
		if got := safeNext(tc.in); got != tc.want {
			t.Fatalf("safeNext(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestTokenLogin: a gateway that only has API tokens (no basic-auth pair)
// offers a token form, and a correct token plants a cookie the gate accepts.
// This is how a webview, which cannot attach an Authorization header, signs in.
func TestTokenLogin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	tokens, err := LoadTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := tokens.New("desktop")
	if err != nil {
		t.Fatal(err)
	}
	g := New("")
	g.SetTokenStore(tokens)

	// The form asks for a token, not a username/password.
	req := httptest.NewRequest("GET", "/login", nil)
	req.RemoteAddr = "203.0.113.7:5555"
	rr := httptest.NewRecorder()
	g.handleLoginPage(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `name="t"`) {
		t.Fatalf("token login page: code=%d body=%q", rr.Code, rr.Body.String())
	}

	// A correct token sets the token cookie and redirects to next.
	form := url.Values{"t": {plain}, "next": {"/p/abc/"}}
	req = httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "203.0.113.7:5555"
	rr = httptest.NewRecorder()
	g.handleLoginSubmit(rr, req)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/p/abc/" {
		t.Fatalf("token login: code=%d loc=%q", rr.Code, rr.Header().Get("Location"))
	}
	cookies := rr.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != tokenCookieName {
		t.Fatalf("no token cookie: %+v", cookies)
	}

	// That cookie alone passes the gate from a remote peer.
	hit := false
	h := BasicAuthExempt("", "", tokens, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	req2 := httptest.NewRequest("GET", "/", nil)
	req2.RemoteAddr = "203.0.113.7:5555"
	req2.AddCookie(cookies[0])
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)
	if !hit || rr2.Code != http.StatusOK {
		t.Fatalf("token cookie: hit=%v code=%d, want 200", hit, rr2.Code)
	}

	// A wrong token leaves no cookie and bounces back to the form.
	bad := url.Values{"t": {"niq_wrong"}, "next": {"/"}}
	req3 := httptest.NewRequest("POST", "/login", strings.NewReader(bad.Encode()))
	req3.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr3 := httptest.NewRecorder()
	g.handleLoginSubmit(rr3, req3)
	if len(rr3.Result().Cookies()) != 0 {
		t.Fatal("bad token must not set a cookie")
	}
	if loc := rr3.Header().Get("Location"); !strings.Contains(loc, "error=1") {
		t.Fatalf("bad token Location = %q, want error bounce", loc)
	}
}

// TestTokenOnlyNavigationReachesLoginPage: a token-only gateway has no
// basic-auth pair, but its login form can still accept a token, so a page
// navigation must be sent there rather than handed a bare 401.
func TestTokenOnlyNavigationReachesLoginPage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	tokens, err := LoadTokenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.New("browser"); err != nil {
		t.Fatal(err)
	}
	hit := false
	h := BasicAuthExempt("", "", tokens, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))

	req := httptest.NewRequest("GET", "/p/abc/", nil)
	req.RemoteAddr = "203.0.113.7:5555"
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if hit {
		t.Fatal("unauthenticated navigation reached the handler")
	}
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rr.Code)
	}
	if loc := rr.Header().Get("Location"); !strings.HasPrefix(loc, "/login?next=") {
		t.Fatalf("Location = %q, want /login?next=...", loc)
	}
}
