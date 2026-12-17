package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	cookieName  = "lab_session"
	sessionTTL  = 12 * time.Hour
	maxFailures = 5
	failWindow  = 10 * time.Minute
)

// signToken returns "<expiry>.<nonce>.<mac>". It carries no identity: there is
// one admin, so a valid signature means "logged in".
func signToken(secret []byte, exp time.Time) string {
	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	payload := strconv.FormatInt(exp.Unix(), 10) + "." + base64.RawURLEncoding.EncodeToString(nonce)
	return payload + "." + mac(secret, payload)
}

func verifyToken(secret []byte, tok string, now time.Time) bool {
	i := strings.LastIndex(tok, ".")
	if i < 0 {
		return false
	}
	payload, sig := tok[:i], tok[i+1:]
	if !hmac.Equal([]byte(sig), []byte(mac(secret, payload))) {
		return false
	}
	expStr, _, _ := strings.Cut(payload, ".")
	exp, err := strconv.ParseInt(expStr, 10, 64)
	return err == nil && now.Unix() < exp
}

func mac(secret []byte, s string) string {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(s))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// limiter counts failed logins per client for a rolling window.
type limiter struct {
	mu   sync.Mutex
	fail map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{fail: map[string][]time.Time{}} }

func (l *limiter) blocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(key, now)) >= maxFailures
}

func (l *limiter) add(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail[key] = append(l.recent(key, now), now)
}

func (l *limiter) recent(key string, now time.Time) []time.Time {
	var keep []time.Time
	for _, t := range l.fail[key] {
		if now.Sub(t) < failWindow {
			keep = append(keep, t)
		}
	}
	return keep
}

// clientIP trusts Cloudflare's header only because the server listens on
// loopback behind the tunnel; never expose the port directly.
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("Cf-Connecting-Ip"); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) loggedIn(r *http.Request) bool {
	if s.access != nil {
		return s.access.verify(r.Header.Get("Cf-Access-Jwt-Assertion"), time.Now())
	}
	c, err := r.Cookie(cookieName)
	return err == nil && verifyToken(s.cfg.Secret, c.Value, time.Now())
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.loggedIn(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in required"})
			return
		}
		next(w, r)
	}
}

// sameOrigin rejects cross-site requests. Browsers always send Origin on
// WebSocket handshakes and on POST/DELETE, so a missing header is refused.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.access != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "sign-in is handled by Cloudflare Access"})
		return
	}
	ip := clientIP(r)
	if s.limit.blocked(ip, time.Now()) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many attempts, wait a few minutes"})
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(s.cfg.AdminHash), []byte(in.Password)) != nil {
		s.limit.add(ip, time.Now())
		time.Sleep(600 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "wrong password"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: signToken(s.cfg.Secret, time.Now().Add(sessionTTL)),
		Path: "/", MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
