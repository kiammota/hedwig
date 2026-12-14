package gateway

import (
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	consoleSessionCookieName = "hedwig_session"
	consoleSessionTTL        = 12 * time.Hour
	consoleLoginWindow       = 5 * time.Minute
	consoleLoginMaxFailures  = 10
)

type consoleSession struct {
	username  string
	expiresAt time.Time
}

type loginAttemptBucket struct {
	failures int
	resetAt  time.Time
}

type consoleSessionManager struct {
	username string
	password string
	now      func() time.Time

	mu       sync.Mutex
	sessions map[string]consoleSession
	attempts map[string]loginAttemptBucket
}

func newConsoleSessionManager(username, password string, now func() time.Time) *consoleSessionManager {
	if now == nil {
		now = time.Now
	}
	return &consoleSessionManager{
		username: username,
		password: password,
		now:      now,
		sessions: make(map[string]consoleSession),
		attempts: make(map[string]loginAttemptBucket),
	}
}

func (m *consoleSessionManager) enabled() bool {
	return m != nil && m.username != "" && m.password != ""
}

func (m *consoleSessionManager) authenticate(ip, username, password string) (token string, expiresAt time.Time, retryAfter time.Duration, status int) {
	if !m.enabled() {
		return "", time.Time{}, 0, http.StatusServiceUnavailable
	}
	now := m.now()

	m.mu.Lock()
	if b, ok := m.attempts[ip]; ok {
		if now.Before(b.resetAt) && b.failures >= consoleLoginMaxFailures {
			wait := b.resetAt.Sub(now)
			m.mu.Unlock()
			return "", time.Time{}, wait, http.StatusTooManyRequests
		}
		if !now.Before(b.resetAt) {
			delete(m.attempts, ip)
		}
	}
	m.mu.Unlock()

	userOK := secureEqual(username, m.username)
	passOK := secureEqual(password, m.password)
	if !userOK || !passOK {
		m.mu.Lock()
		b := m.attempts[ip]
		if !now.Before(b.resetAt) {
			b = loginAttemptBucket{resetAt: now.Add(consoleLoginWindow)}
		}
		b.failures++
		m.attempts[ip] = b
		m.mu.Unlock()
		return "", time.Time{}, 0, http.StatusUnauthorized
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", time.Time{}, 0, http.StatusInternalServerError
	}
	tok := base64.RawURLEncoding.EncodeToString(buf)
	exp := now.Add(consoleSessionTTL)

	m.mu.Lock()
	delete(m.attempts, ip)
	for k, s := range m.sessions {
		if !now.Before(s.expiresAt) {
			delete(m.sessions, k)
		}
	}
	m.sessions[tok] = consoleSession{username: m.username, expiresAt: exp}
	m.mu.Unlock()

	return tok, exp, 0, http.StatusOK
}

func (m *consoleSessionManager) validate(token string) (string, bool) {
	if !m.enabled() || token == "" {
		return "", false
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[token]
	if !ok {
		return "", false
	}
	if !now.Before(s.expiresAt) {
		delete(m.sessions, token)
		return "", false
	}
	return s.username, true
}

func (m *consoleSessionManager) revoke(token string) {
	if m == nil || token == "" {
		return
	}
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if first, _, ok := strings.Cut(xff, ","); ok {
			return strings.TrimSpace(first)
		}
		return xff
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     consoleSessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(consoleSessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     consoleSessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
	})
}
