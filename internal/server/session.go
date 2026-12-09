package server

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// The web UI keeps a session so that a reload or a new tab does not ask for
// the token again. The browser holds only a random session id in an HttpOnly
// cookie. The token stays in server memory, and it is checked against the
// token store on every request, so removing or rotating a token ends its
// sessions at once. A restart of the server ends all sessions.

const (
	// SessionCookie is the name of the session cookie.
	SessionCookie = "ac_session"
	// sessionIdle is how long a session lives without a request.
	sessionIdle = 12 * time.Hour
	// sessionMax is the longest life of a session, however busy.
	sessionMax = 7 * 24 * time.Hour
	// sessionCap bounds the number of sessions in memory.
	sessionCap = 256
	// sessionCapPerToken bounds the sessions of one token identity, so a
	// token that signs in in a loop cannot push out the sessions of others.
	sessionCapPerToken = 16
	// csrfHeader must be on every state-changing request that the cookie
	// authenticates. A cross-site form cannot send it, and a cross-origin
	// fetch needs a preflight that the server never allows.
	csrfHeader = "X-Requested-With"
	csrfValue  = "agent-controller"
)

type session struct {
	token    string
	name     string
	created  time.Time
	lastSeen time.Time
}

// sessionStore holds the sessions in memory. The session id and the token
// are never logged or written to a response body.
type sessionStore struct {
	now func() time.Time
	mu  sync.Mutex
	m   map[string]*session
}

func newSessionStore() *sessionStore {
	return &sessionStore{now: time.Now, m: map[string]*session{}}
}

func (s *sessionStore) expired(v *session, now time.Time) bool {
	return now.Sub(v.lastSeen) > sessionIdle || now.Sub(v.created) > sessionMax
}

// create stores a session for the token and returns its id.
func (s *sessionStore) create(token, name string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	sid := base64.RawURLEncoding.EncodeToString(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, v := range s.m {
		if s.expired(v, now) {
			delete(s.m, k)
		}
	}
	// Make room: first within the identity, then overall.
	s.evictOldest(func(v *session) bool { return v.name == name }, sessionCapPerToken)
	s.evictOldest(func(*session) bool { return true }, sessionCap)
	s.m[sid] = &session{token: token, name: name, created: now, lastSeen: now}
	return sid, nil
}

// evictOldest drops the oldest matching sessions until fewer than limit match.
func (s *sessionStore) evictOldest(match func(*session) bool, limit int) {
	for {
		count, oldest := 0, ""
		for k, v := range s.m {
			if !match(v) {
				continue
			}
			count++
			if oldest == "" || v.created.Before(s.m[oldest].created) {
				oldest = k
			}
		}
		if count < limit {
			return
		}
		delete(s.m, oldest)
	}
}

// use returns the token of a live session and slides its idle timer.
func (s *sessionStore) use(sid string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[sid]
	if !ok {
		return "", false
	}
	now := s.now()
	if s.expired(v, now) {
		delete(s.m, sid)
		return "", false
	}
	v.lastSeen = now
	return v.token, true
}

func (s *sessionStore) end(sid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, sid)
}

func isSafeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// checkCSRF guards a state-changing request that a cookie authenticates.
func checkCSRF(r *http.Request) error {
	if isSafeMethod(r.Method) {
		return nil
	}
	if r.Header.Get(csrfHeader) != csrfValue {
		return newAPIError(http.StatusForbidden, "csrf", "send the header "+csrfHeader+": "+csrfValue+" with a session")
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return newAPIError(http.StatusForbidden, "csrf", "the Origin header does not match this host")
		}
	}
	return nil
}

func secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, sid string, expire bool) {
	c := &http.Cookie{
		Name: SessionCookie, Value: sid, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: secureRequest(r),
	}
	if expire {
		c.Value = ""
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// resolveSession turns the session cookie of a request into an identity. It
// checks the stored token against the token store every time. The bool is
// false when the request carries no session cookie.
func (s *sessionStore) resolve(r *http.Request, tokens TokenStore) (*Identity, bool, error) {
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return nil, false, nil
	}
	if err := checkCSRF(r); err != nil {
		return nil, true, err
	}
	token, ok := s.use(c.Value)
	if !ok {
		return nil, true, ErrUnauthorized
	}
	id, err := tokens.Lookup(r.Context(), token)
	if errors.Is(err, ErrUnauthorized) {
		s.end(c.Value)
	}
	return id, true, err
}

func whoAmIOf(id *Identity) WhoAmI {
	out := WhoAmI{Name: id.Name, Scopes: []string{}}
	for _, sc := range AllScopes {
		if id.Scopes[sc] {
			out.Scopes = append(out.Scopes, string(sc))
		}
	}
	slices.Sort(out.Scopes)
	return out
}

func sessionHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}

// mountSessions adds the sign-in endpoints of the web UI.
func mountSessions(mux *http.ServeMux, tokens TokenStore, s *sessionStore) {
	fail := func(w http.ResponseWriter, err error) {
		if !errors.Is(err, ErrUnauthorized) {
			if _, ok := err.(*APIError); !ok {
				err = newAPIError(http.StatusServiceUnavailable, "authorization", "token store unavailable")
			}
		} else {
			err = newAPIError(http.StatusUnauthorized, "authorization", ErrUnauthorized.Error())
		}
		WriteError(w, err)
	}
	// Sign in with a bearer token and get a session cookie.
	mux.HandleFunc("POST /ui/session", func(w http.ResponseWriter, r *http.Request) {
		sessionHeaders(w)
		token := BearerToken(r)
		id, err := tokens.Lookup(r.Context(), token)
		if err != nil {
			fail(w, err)
			return
		}
		if old, err := r.Cookie(SessionCookie); err == nil {
			s.end(old.Value)
		}
		sid, err := s.create(token, id.Name)
		if err != nil {
			fail(w, newAPIError(http.StatusInternalServerError, "session", "cannot create a session"))
			return
		}
		setSessionCookie(w, r, sid, false)
		writeJSON(w, http.StatusOK, whoAmIOf(id))
	})
	// Tell who the cookie is.
	mux.HandleFunc("GET /ui/session", func(w http.ResponseWriter, r *http.Request) {
		sessionHeaders(w)
		id, found, err := s.resolve(r, tokens)
		if !found {
			err = ErrUnauthorized
		}
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, whoAmIOf(id))
	})
	// Sign out.
	mux.HandleFunc("DELETE /ui/session", func(w http.ResponseWriter, r *http.Request) {
		sessionHeaders(w)
		if c, err := r.Cookie(SessionCookie); err == nil {
			if err := checkCSRF(r); err != nil {
				WriteError(w, err)
				return
			}
			s.end(c.Value)
		}
		setSessionCookie(w, r, "", true)
		w.WriteHeader(http.StatusNoContent)
	})
}
