package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"turanga/nostr"
)

const (
	sessionCookieName    = "turanga_session"
	legacyAuthCookieName = "auth"
	sessionTTL           = 7 * 24 * time.Hour

	authMaxFailures   = 5
	authFailureWindow = 15 * time.Minute

	minPasswordLength = 4
)

// authFailure хранит состояние неудачных попыток входа для одного клиента.
type authFailure struct {
	count       int
	windowStart time.Time
}

type i2pRequestKey struct{}

// MarkI2P помечает запросы, пришедшие через I2P-туннель.
// Это позволяет запретить первичную настройку пароля с внешнего адреса.
func MarkI2P(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), i2pRequestKey{}, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func isI2PRequest(r *http.Request) bool {
	viaI2P, _ := r.Context().Value(i2pRequestKey{}).(bool)
	return viaI2P
}

// SecurityMiddleware добавляет базовые защитные заголовки, ограничивает
// частоту запросов для дорогих/публичных операций и проверяет Origin/Referer
// для изменяющих состояние запросов (CSRF).
func (w *WebInterface) SecurityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		h := wr.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")

		if addr, blocked := w.blockedClientAddress(r); blocked {
			log.Printf("Auth blacklist: отказ в доступе для %s (%s %s)", addr, r.Method, r.URL.Path)
			http.Error(wr, "Forbidden", http.StatusForbidden)
			return
		}

		if remaining, blocked := w.checkRateLimit(r); blocked {
			wr.Header().Set("Retry-After", retryAfterHeader(remaining))
			http.Error(wr, "Too Many Requests", http.StatusTooManyRequests)
			return
		}

		if isUnsafeMethod(r.Method) && !isSameOriginRequest(r) {
			http.Error(wr, "Forbidden", http.StatusForbidden)
			return
		}

		next.ServeHTTP(wr, r)
	})
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// isSameOriginRequest проверяет, что POST/PUT/PATCH/DELETE пришли с того же
// origin. Запросы без Origin/Referer/Sec-Fetch-Site (curl, читалки) разрешены:
// CSRF возможен только из браузера, который эти заголовки отправляет.
func isSameOriginRequest(r *http.Request) bool {
	if site := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); site != "" {
		return site == "same-origin" || site == "none"
	}

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return originHostMatches(origin, r.Host)
	}

	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		return originHostMatches(referer, r.Host)
	}

	return true
}

func originHostMatches(rawURL, host string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

func (w *WebInterface) createSession() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)

	now := time.Now()
	w.sessionsMu.Lock()
	defer w.sessionsMu.Unlock()

	// Попутно удаляем истёкшие сессии.
	for t, expiresAt := range w.sessions {
		if now.After(expiresAt) {
			delete(w.sessions, t)
		}
	}

	w.sessions[token] = now.Add(sessionTTL)
	return token, nil
}

func (w *WebInterface) isSessionValid(token string) bool {
	if token == "" {
		return false
	}

	now := time.Now()
	w.sessionsMu.Lock()
	defer w.sessionsMu.Unlock()

	expiresAt, ok := w.sessions[token]
	if !ok {
		return false
	}
	if now.After(expiresAt) {
		delete(w.sessions, token)
		return false
	}
	return true
}

func (w *WebInterface) destroySession(token string) {
	if token == "" {
		return
	}
	w.sessionsMu.Lock()
	delete(w.sessions, token)
	w.sessionsMu.Unlock()
}

func (w *WebInterface) startSession(wr http.ResponseWriter, r *http.Request) {
	token, err := w.createSession()
	if err != nil {
		http.Error(wr, "Не удалось создать сессию", http.StatusInternalServerError)
		return
	}
	setSessionCookie(wr, token)
	http.Redirect(wr, r, "/", http.StatusSeeOther)
}

func setSessionCookie(wr http.ResponseWriter, token string) {
	http.SetCookie(wr, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(sessionTTL / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	// Удаляем cookie старого формата, где хранился хеш пароля.
	http.SetCookie(wr, &http.Cookie{
		Name:     legacyAuthCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookies(wr http.ResponseWriter) {
	http.SetCookie(wr, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(wr, &http.Cookie{
		Name:     legacyAuthCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func remoteHost(addr string) string {
	host := strings.TrimSpace(addr)
	if h, _, err := net.SplitHostPort(addr); err == nil && h != "" {
		host = h
	}
	return strings.TrimSpace(host)
}

func (w *WebInterface) authClientIdentity(r *http.Request) (key, label string) {
	if isI2PRequest(r) {
		dest := strings.TrimSpace(r.Header.Get("X-I2P-Dest"))
		if dest == "" {
			// SAMConn.RemoteAddr() отдаёт I2P destination; http.Server пишет его в RemoteAddr.
			dest = remoteHost(r.RemoteAddr)
		}
		dest = strings.ToLower(strings.TrimSpace(dest))
		if dest == "" {
			dest = "unknown"
		}
		return "i2p:" + dest, "i2p:" + dest
	}
	ip := ClientIP(r)
	return "ip:" + ip, "ip:" + ip
}

func (w *WebInterface) blacklistForAuth() (*nostr.Blacklist, string) {
	if w == nil {
		return nil, ""
	}
	if w.NostrClient != nil {
		if bl := w.NostrClient.GetBlacklist(); bl != nil {
			return bl, w.NostrClient.GetBlacklistFile()
		}
	}
	// Fallback: Nostr client unavailable, but blacklist file is still configured.
	if w.config != nil && strings.TrimSpace(w.config.BlacklistFile) != "" {
		bl := nostr.NewBlacklist()
		if err := bl.LoadFromFile(w.config.BlacklistFile); err != nil {
			log.Printf("Auth blacklist: не удалось загрузить %s: %v", w.config.BlacklistFile, err)
			return nil, ""
		}
		return bl, w.config.BlacklistFile
	}
	return nil, ""
}

func (w *WebInterface) blockedClientAddress(r *http.Request) (string, bool) {
	bl, _ := w.blacklistForAuth()
	if bl == nil {
		return "", false
	}
	if isI2PRequest(r) {
		dest := strings.TrimSpace(r.Header.Get("X-I2P-Dest"))
		if dest == "" {
			dest = remoteHost(r.RemoteAddr)
		}
		if dest != "" && bl.IsAddressBlocked(dest) {
			return "i2p:" + strings.ToLower(strings.TrimSpace(dest)), true
		}
		return "", false
	}
	ip := ClientIP(r)
	if ip != "" && bl.IsAddressBlocked(ip) {
		return ip, true
	}
	return "", false
}

func (w *WebInterface) blacklistAuthClient(r *http.Request) (string, error) {
	bl, file := w.blacklistForAuth()
	if bl == nil || strings.TrimSpace(file) == "" {
		return "", fmt.Errorf("blacklist unavailable")
	}
	var value string
	if isI2PRequest(r) {
		value = strings.TrimSpace(r.Header.Get("X-I2P-Dest"))
		if value == "" {
			value = remoteHost(r.RemoteAddr)
		}
		value = strings.ToLower(strings.TrimSpace(value))
	} else {
		value = ClientIP(r)
	}
	if !bl.AddAddress(value) {
		return "", fmt.Errorf("invalid address %q", value)
	}
	if err := bl.SaveToFile(file); err != nil {
		return "", err
	}
	// Keep Nostr client's in-memory blacklist in sync when fallback was used.
	if w.NostrClient != nil && w.NostrClient.GetBlacklist() != nil && w.NostrClient.GetBlacklist() != bl {
		w.NostrClient.GetBlacklist().AddAddress(value)
	}
	return value, nil
}

// ClientIP возвращает IP клиента. Для запросов от loopback-прокси (например,
// nginx на той же машине) берётся X-Real-IP / X-Forwarded-For, чтобы в логах и
// rate-limit не оставался 127.0.0.1. Для I2P-туннеля (тоже loopback) заголовки
// не используются: реального IP клиента в I2P нет.
func ClientIP(r *http.Request) string {
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		remoteHost = host
	}
	if remoteHost == "" {
		return "unknown"
	}

	if !isLoopbackHost(remoteHost) || isI2PRequest(r) {
		return remoteHost
	}

	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		return realIP
	}
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		if i := strings.IndexByte(fwd, ','); i >= 0 {
			fwd = fwd[:i]
		}
		if fwd = strings.TrimSpace(fwd); fwd != "" {
			return fwd
		}
	}
	return remoteHost
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func clientKey(r *http.Request) string {
	return ClientIP(r)
}

func (w *WebInterface) recordAuthFailure(r *http.Request) (count int, blacklisted bool, blacklistValue string, blacklistErr error) {
	key, label := w.authClientIdentity(r)
	now := time.Now()

	w.authMu.Lock()
	failure := w.authFailures[key]
	if failure == nil || now.Sub(failure.windowStart) > authFailureWindow {
		failure = &authFailure{windowStart: now}
		w.authFailures[key] = failure
	}
	failure.count++
	count = failure.count
	shouldBlacklist := failure.count >= authMaxFailures
	w.authMu.Unlock()

	if shouldBlacklist {
		blacklistValue, blacklistErr = w.blacklistAuthClient(r)
		if blacklistErr == nil {
			w.authMu.Lock()
			delete(w.authFailures, key)
			w.authMu.Unlock()
			log.Printf("Auth: %s занесён в blacklist после %d неудачных попыток входа за %v (%s)", label, count, authFailureWindow, blacklistValue)
			blacklisted = true
		} else {
			log.Printf("Auth: не удалось занести %s в blacklist после %d неудачных попыток: %v", label, count, blacklistErr)
		}
	}
	return
}

func (w *WebInterface) clearAuthFailures(r *http.Request) {
	key, _ := w.authClientIdentity(r)
	w.authMu.Lock()
	delete(w.authFailures, key)
	w.authMu.Unlock()
}

func retryAfterHeader(d time.Duration) string {
	seconds := int(d / time.Second)
	if seconds < 0 {
		seconds = 0
	}
	return strconv.Itoa(seconds)
}

// rateBucket хранит состояние ограничения частоты запросов для клиента и операции.
type rateBucket struct {
	count        int
	windowStart  time.Time
	blockedUntil time.Time
}

// allowRequestRate проверяет лимит запросов в скользящем окне для заданной
// категории. При превышении лимита клиент временно блокируется.
// Возвращает время до снятия ограничения и признак блокировки.
func (w *WebInterface) allowRequestRate(r *http.Request, bucket string, limit int, window, block time.Duration) (time.Duration, bool) {
	key := bucket + "|" + clientKey(r)
	now := time.Now()

	w.rateMu.Lock()
	defer w.rateMu.Unlock()

	state := w.rateBuckets[key]
	if state == nil {
		state = &rateBucket{windowStart: now}
		w.rateBuckets[key] = state
	}

	if !state.blockedUntil.IsZero() {
		if now.Before(state.blockedUntil) {
			return state.blockedUntil.Sub(now), true
		}
		state.blockedUntil = time.Time{}
		state.count = 0
		state.windowStart = now
	}

	if now.Sub(state.windowStart) > window {
		state.count = 0
		state.windowStart = now
	}

	state.count++
	if state.count > limit {
		state.blockedUntil = now.Add(block)
		state.count = 0
		state.windowStart = now
		log.Printf("Rate limit: блокировка %s на %v (%s)", clientKey(r), block, bucket)
		return block, true
	}

	return 0, false
}

// checkRateLimit применяет rate-limiting к дорогим и публичным операциям:
// поиску, скачиванию, Nostr/I2P-запросам и частому polling-у статуса запросов.
// Возвращает время до снятия ограничения и признак блокировки.
func (w *WebInterface) checkRateLimit(r *http.Request) (time.Duration, bool) {
	path := r.URL.Path

	switch {
	case path == "/request/download-from-i2p":
		return w.allowRequestRate(r, "i2p_download", 10, 10*time.Minute, 10*time.Minute)
	case path == "/request" && r.Method == http.MethodPost, strings.HasPrefix(path, "/request/book/"):
		return w.allowRequestRate(r, "nostr_request", 20, 10*time.Minute, 5*time.Minute)
	case strings.HasPrefix(path, "/request/check-updates"), path == "/request/response-count":
		return w.allowRequestRate(r, "poll", 120, time.Minute, time.Minute)
	case strings.HasPrefix(path, "/download/"), strings.HasPrefix(path, "/opds-download/"):
		return w.allowRequestRate(r, "download", 60, 5*time.Minute, 2*time.Minute)
	case strings.HasPrefix(path, "/opds-search/"), r.URL.Query().Get("q") != "":
		return w.allowRequestRate(r, "search", 60, time.Minute, time.Minute)
	default:
		return 0, false
	}
}
