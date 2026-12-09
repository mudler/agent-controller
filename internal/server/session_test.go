package server

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock is a clock the tests move by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type sessionEnv struct {
	t      *testing.T
	srv    *httptest.Server
	tokens staticTokens
	store  *sessionStore
	clock  *fakeClock
}

func newSessionEnv(t *testing.T) *sessionEnv {
	t.Helper()
	clock := &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	store := newSessionStore()
	store.now = clock.now
	tokens := staticTokens{
		"owner-token":  {Name: "owner", Scopes: allScopes()},
		"reader-token": {Name: "reader", Scopes: map[Scope]bool{ScopeRunsRead: true}},
	}
	mux := http.NewServeMux()
	// A write route that needs no cluster, behind the same middleware.
	echo := http.NewServeMux()
	echo.HandleFunc("/v1/echo", func(w http.ResponseWriter, r *http.Request) {
		id, _ := IdentityFrom(r.Context())
		_, _ = w.Write([]byte(r.Method + " " + id.Name))
	})
	mux.Handle("/v1/echo", authMiddleware(tokens, store, echo))
	mux.Handle("/", newHandler(&Store{}, tokens, &fakeStreamer{}, store))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &sessionEnv{t: t, srv: srv, tokens: tokens, store: store, clock: clock}
}

type reqOpt func(*http.Request)

func header(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }
func bearer(tok string) reqOpt  { return header("Authorization", "Bearer "+tok) }
func cookieOf(sid string) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: SessionCookie, Value: sid}) }
}

var csrf = header(csrfHeader, csrfValue)

func (e *sessionEnv) do(method, path string, opts ...reqOpt) (*http.Response, string) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func (e *sessionEnv) status(want int, method, path string, opts ...reqOpt) string {
	e.t.Helper()
	resp, body := e.do(method, path, opts...)
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, want, body)
	}
	return body
}

func (e *sessionEnv) signIn(tok string, opts ...reqOpt) (string, *http.Cookie) {
	e.t.Helper()
	resp, body := e.do("POST", "/ui/session", append([]reqOpt{bearer(tok)}, opts...)...)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("sign in = %d: %s", resp.StatusCode, body)
	}
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookie {
			return c.Value, c
		}
	}
	e.t.Fatal("no session cookie")
	return "", nil
}

func TestSessionCreateRestoreAndAPIUse(t *testing.T) {
	e := newSessionEnv(t)
	sid, c := e.signIn("owner-token")
	if len(sid) != 43 { // 32 bytes, base64url without padding
		t.Errorf("session id length = %d", len(sid))
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Secure {
		t.Errorf("cookie = %+v", c)
	}
	if body := e.status(200, "GET", "/ui/session", cookieOf(sid)); !strings.Contains(body, `"owner"`) {
		t.Errorf("restore = %s", body)
	}
	if body := e.status(200, "GET", "/v1/whoami", cookieOf(sid)); !strings.Contains(body, `"owner"`) {
		t.Errorf("whoami = %s", body)
	}
	e.status(401, "GET", "/ui/session")
	e.status(401, "GET", "/ui/session", cookieOf("unknown"))
	e.status(401, "GET", "/v1/whoami", cookieOf("unknown"))
	e.status(401, "POST", "/ui/session", bearer("wrong"))
	e.status(401, "POST", "/ui/session")
	// The cookie cannot sign in: only a bearer token can.
	e.status(401, "POST", "/ui/session", cookieOf(sid), csrf)
}

func TestSessionIdleAndAbsoluteLimits(t *testing.T) {
	e := newSessionEnv(t)
	sid, _ := e.signIn("owner-token")
	// Each use slides the idle timer.
	for i := 0; i < 20; i++ {
		e.clock.advance(sessionIdle - time.Minute)
		e.status(200, "GET", "/v1/whoami", cookieOf(sid))
		if e.clock.now().Sub(e.store.m[sid].created) > sessionMax-sessionIdle {
			break
		}
	}
	// Past seven days from creation the busy session ends.
	e.clock.advance(sessionIdle - time.Minute)
	e.status(401, "GET", "/v1/whoami", cookieOf(sid))

	sid, _ = e.signIn("owner-token")
	e.clock.advance(sessionIdle + time.Second)
	e.status(401, "GET", "/ui/session", cookieOf(sid))
	if _, ok := e.store.m[sid]; ok {
		t.Error("expired session was kept")
	}
}

func TestSessionCapAndPurge(t *testing.T) {
	e := newSessionEnv(t)
	first, _ := e.signIn("owner-token")
	for i := 1; i < sessionCap; i++ {
		e.clock.advance(time.Second)
		if _, err := e.store.create("owner-token", "owner"+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.store.m) != sessionCap {
		t.Fatalf("sessions = %d", len(e.store.m))
	}
	e.clock.advance(time.Second)
	e.signIn("owner-token")
	if len(e.store.m) != sessionCap {
		t.Errorf("sessions = %d after the cap", len(e.store.m))
	}
	if _, ok := e.store.m[first]; ok {
		t.Error("the oldest session was not evicted")
	}
	// Expired sessions are purged on create.
	e.clock.advance(sessionIdle + time.Minute)
	e.signIn("owner-token")
	if len(e.store.m) != 1 {
		t.Errorf("sessions = %d after purge", len(e.store.m))
	}
}

func TestSessionEndsWithTheToken(t *testing.T) {
	e := newSessionEnv(t)
	sid, _ := e.signIn("reader-token")
	e.status(200, "GET", "/v1/whoami", cookieOf(sid))
	delete(e.tokens, "reader-token")
	e.status(401, "GET", "/v1/whoami", cookieOf(sid))
	if _, ok := e.store.m[sid]; ok {
		t.Error("session of a removed token was kept")
	}
	e.tokens["reader-token"] = &Identity{Name: "reader", Scopes: map[Scope]bool{}}
	e.status(401, "GET", "/v1/whoami", cookieOf(sid))
}

func TestBearerWinsOverCookie(t *testing.T) {
	e := newSessionEnv(t)
	sid, _ := e.signIn("owner-token")
	if body := e.status(200, "GET", "/v1/whoami", cookieOf(sid), bearer("reader-token")); !strings.Contains(body, `"reader"`) {
		t.Errorf("whoami = %s", body)
	}
	// A bad bearer is not rescued by a good cookie.
	e.status(401, "GET", "/v1/whoami", cookieOf(sid), bearer("wrong"))
	// A bearer client needs no CSRF header, even with a cookie around.
	e.status(200, "POST", "/v1/echo", cookieOf(sid), bearer("reader-token"))
}

func TestMCPDoesNotAcceptTheCookie(t *testing.T) {
	e := newSessionEnv(t)
	sid, _ := e.signIn("owner-token")
	e.status(401, "POST", "/mcp", cookieOf(sid), csrf, header("Content-Type", "application/json"), header("Accept", "application/json, text/event-stream"))
	e.status(401, "GET", "/mcp", cookieOf(sid))
}

func TestCSRFChecksOnCookieWrites(t *testing.T) {
	e := newSessionEnv(t)
	sid, _ := e.signIn("owner-token")
	host := strings.TrimPrefix(e.srv.URL, "http://")
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		t.Run(m, func(t *testing.T) {
			e.status(403, m, "/v1/echo", cookieOf(sid))
			e.status(403, m, "/v1/echo", cookieOf(sid), header(csrfHeader, "true"))
			body := e.status(403, m, "/v1/echo", cookieOf(sid), csrf, header("Origin", "https://evil.example"))
			if !strings.Contains(body, "Origin") || strings.Contains(body, sid) {
				t.Errorf("body = %s", body)
			}
			e.status(403, m, "/v1/echo", cookieOf(sid), csrf, header("Origin", "null"))
			e.status(200, m, "/v1/echo", cookieOf(sid), csrf)
			e.status(200, m, "/v1/echo", cookieOf(sid), csrf, header("Origin", "http://"+host))
		})
	}
	// Reads need neither header, and an Origin on a read is not checked.
	for _, m := range []string{"GET", "HEAD", "OPTIONS"} {
		e.status(200, m, "/v1/echo", cookieOf(sid), header("Origin", "https://evil.example"))
	}
	// No CORS headers are ever added.
	resp, _ := e.do("OPTIONS", "/v1/echo", cookieOf(sid), header("Origin", "https://evil.example"))
	for k := range resp.Header {
		if strings.HasPrefix(k, "Access-Control-") {
			t.Errorf("header %s", k)
		}
	}
}

func TestSessionCookieFlags(t *testing.T) {
	e := newSessionEnv(t)
	_, plain := e.signIn("owner-token")
	if plain.Secure {
		t.Error("Secure over plain HTTP")
	}
	_, proxied := e.signIn("owner-token", header("X-Forwarded-Proto", "https"))
	if !proxied.Secure || !proxied.HttpOnly || proxied.SameSite != http.SameSiteStrictMode {
		t.Errorf("proxied = %+v", proxied)
	}
	if _, c := e.signIn("owner-token", header("X-Forwarded-Proto", "http")); c.Secure {
		t.Error("Secure with X-Forwarded-Proto http")
	}
	tls := httptest.NewTLSServer(newHandler(&Store{}, e.tokens, &fakeStreamer{}, e.store))
	defer tls.Close()
	req, _ := http.NewRequest("POST", tls.URL+"/ui/session", nil)
	req.Header.Set("Authorization", "Bearer owner-token")
	resp, err := tls.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var secure bool
	for _, c := range resp.Cookies() {
		secure = c.Name == SessionCookie && c.Secure && c.HttpOnly
	}
	if !secure {
		t.Error("no Secure cookie over TLS")
	}
}

func TestSignOut(t *testing.T) {
	e := newSessionEnv(t)
	sid, _ := e.signIn("owner-token")
	// The CSRF rules apply to sign out too.
	e.status(403, "DELETE", "/ui/session", cookieOf(sid))
	e.status(200, "GET", "/ui/session", cookieOf(sid))
	resp, _ := e.do("DELETE", "/ui/session", cookieOf(sid), csrf)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("sign out = %d", resp.StatusCode)
	}
	var expired bool
	for _, c := range resp.Cookies() {
		expired = c.Name == SessionCookie && c.MaxAge < 0 && c.Value == ""
	}
	if !expired {
		t.Error("cookie not expired")
	}
	e.status(401, "GET", "/ui/session", cookieOf(sid))
	e.status(401, "GET", "/v1/whoami", cookieOf(sid))
	// Signing out twice, or without a session, is fine.
	e.status(204, "DELETE", "/ui/session", cookieOf(sid), csrf)
	e.status(204, "DELETE", "/ui/session")
}

func TestSignInReplacesTheOldSession(t *testing.T) {
	e := newSessionEnv(t)
	old, _ := e.signIn("owner-token")
	fresh, _ := e.signIn("reader-token", cookieOf(old))
	e.status(401, "GET", "/ui/session", cookieOf(old))
	if body := e.status(200, "GET", "/ui/session", cookieOf(fresh)); !strings.Contains(body, `"reader"`) {
		t.Errorf("body = %s", body)
	}
}

func TestSessionIDAndTokenAreNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(io.Discard)
	e := newSessionEnv(t)
	sid, _ := e.signIn("owner-token")
	var bodies strings.Builder
	for _, call := range []struct {
		m, p string
		o    []reqOpt
	}{
		{"GET", "/ui/session", []reqOpt{cookieOf(sid)}},
		{"POST", "/v1/echo", []reqOpt{cookieOf(sid)}},
		{"POST", "/v1/echo", []reqOpt{cookieOf(sid), csrf, header("Origin", "https://evil.example")}},
		{"GET", "/v1/nothing", []reqOpt{cookieOf(sid)}},
		{"DELETE", "/ui/session", []reqOpt{cookieOf(sid), csrf}},
		{"GET", "/v1/whoami", []reqOpt{cookieOf(sid)}},
	} {
		resp, body := e.do(call.m, call.p, call.o...)
		bodies.WriteString(body + " " + strconv.Itoa(resp.StatusCode) + " ")
	}
	for _, s := range []string{logs.String(), bodies.String()} {
		if strings.Contains(s, sid) || strings.Contains(s, "owner-token") {
			t.Errorf("secret in %q", s)
		}
	}
}

func TestSessionCapPerToken(t *testing.T) {
	e := newSessionEnv(t)
	other, _ := e.signIn("owner-token")
	e.clock.advance(time.Second)
	var mine []string
	for i := 0; i < sessionCapPerToken+5; i++ {
		e.clock.advance(time.Second)
		sid, _ := e.signIn("reader-token")
		mine = append(mine, sid)
	}
	// A low-scope token looping cannot sign out another token.
	e.status(200, "GET", "/ui/session", cookieOf(other))
	// Its own oldest sessions went first.
	for i, sid := range mine {
		want := 200
		if i < 5 {
			want = 401
		}
		e.status(want, "GET", "/ui/session", cookieOf(sid))
	}
	n := 0
	for _, v := range e.store.m {
		if v.name == "reader" {
			n++
		}
	}
	if n != sessionCapPerToken {
		t.Errorf("reader sessions = %d", n)
	}
}
