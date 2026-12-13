package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ── helpers ───────────────────────────────────────────────────────────

// newAuthOnlyServer builds a server with a fresh user store and no controller.
// Every endpoint used here (login, logout, password, auth/check) works without
// one, which keeps these tests fast.
func newAuthOnlyServer(t *testing.T) (*Server, *UserStore) {
	t.Helper()
	store, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	require.NoError(t, err)
	srv := &Server{
		addr:         "127.0.0.1:0",
		userStore:    store,
		controllers:  make(map[string]*userController),
		pendingCtrls: make(map[string]*controllerBuild),
		modelCache:   make(map[string]modelCacheEntry),
	}
	srv.setupRoutes()
	return srv, store
}

// loginCookie logs in with password and returns the session cookie. Unlike the
// login helper in server_test.go it leaves MustChangePassword alone, so tests
// can exercise the forced-change flow.
func loginCookie(t *testing.T, srv *Server, password string) *http.Cookie {
	t.Helper()
	body, err := json.Marshal(map[string]string{"username": "admin", "password": password})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "login failed: %s", rec.Body.String())
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	return cookies[0]
}

// clearMustChange drops the forced-change flag the way a completed first-login
// password change would, without rotating the password.
func clearMustChange(srv *Server) {
	srv.userStore.mu.Lock()
	defer srv.userStore.mu.Unlock()
	if u, ok := srv.userStore.users["admin"]; ok {
		u.MustChangePassword = false
	}
}

// padBody yields prefix followed by pad 'a' bytes. Tests use it so a body over
// the cap is produced on demand instead of being allocated in the test, which
// is exactly what a real oversized upload looks like to the handler.
type padBody struct {
	prefix    string
	pad       int64
	delivered int64
}

func (b *padBody) Read(p []byte) (int, error) {
	if b.delivered == 0 && b.prefix != "" {
		n := copy(p, b.prefix)
		b.delivered += int64(n)
		return n, nil
	}
	remaining := b.pad - (b.delivered - int64(len(b.prefix)))
	if remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	for i := range p {
		p[i] = 'a'
	}
	b.delivered += int64(len(p))
	return len(p), nil
}

// ── (a) request body caps ─────────────────────────────────────────────

func TestAPIBodyLimitTable(t *testing.T) {
	// Every JSON endpoint is capped...
	limit, ok := apiBodyLimit("/api/login")
	require.True(t, ok)
	require.EqualValues(t, maxAPIBodyBytes, limit)
	limit, ok = apiBodyLimit("/api/chat/send")
	require.True(t, ok)
	require.EqualValues(t, maxAPIBodyBytes, limit)

	// ...config save gets a bigger one (a whole config file)...
	limit, ok = apiBodyLimit("/api/config/save")
	require.True(t, ok)
	require.EqualValues(t, maxConfigSaveBodyBytes, limit)
	require.Greater(t, maxConfigSaveBodyBytes, maxAPIBodyBytes)

	// ...and transcribe keeps its own cap, which must not be stacked.
	_, ok = apiBodyLimit("/api/transcribe")
	require.False(t, ok, "transcribe sets its own 20 MiB cap in the handler")
}

// A pre-auth POST /api/login with a multi-GB body used to be buffered in
// memory (OOM). The middleware cap must reject it fast, and a normal login must
// still work.
func TestLoginOversizedBodyRejected(t *testing.T) {
	srv, store := newAuthOnlyServer(t)
	password, _ := store.GeneratedDefaultPassword()

	// 64 MiB > 1 MiB cap, produced lazily.
	req := httptest.NewRequest(http.MethodPost, "/api/login",
		&padBody{prefix: `{"username":"admin","password":"`, pad: 64 << 20})
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.1.2.3:4444"
	rec := httptest.NewRecorder()

	start := time.Now()
	done := make(chan struct{})
	go func() {
		srv.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("oversized login body was not rejected: the handler buffered the whole body")
	}
	elapsed := time.Since(start)

	require.Contains(t, []int{http.StatusRequestEntityTooLarge, http.StatusBadRequest}, rec.Code,
		"oversized body: got %d (%s)", rec.Code, rec.Body.String())
	if rec.Code == http.StatusRequestEntityTooLarge {
		require.Contains(t, rec.Body.String(), "request body too large")
	}
	require.Less(t, elapsed, 10*time.Second, "rejection must not wait for the whole body")

	// The cap must not break normal logins.
	body, err := json.Marshal(map[string]string{"username": "admin", "password": password})
	require.NoError(t, err)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	req.RemoteAddr = "10.1.2.3:4444"
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "normal login: %s", rec.Body.String())
}

// A valid config larger than the 1 MiB default cap must save: config save has
// its own 4 MiB cap. Past that cap the body is rejected, not buffered.
func TestConfigSaveBodyCap(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// A valid config carrying a 2 MiB MCP command string.
	buildPayload := func(padding int) []byte {
		payload := map[string]interface{}{
			"agents": map[string]interface{}{
				"ollama": map[string]interface{}{"provider": "ollama", "model": "llama3"},
			},
			"providers": map[string]interface{}{
				"ollama": map[string]interface{}{
					"engine":   "openai",
					"base_url": "http://localhost:11434/v1",
				},
			},
			"mcp_servers": map[string]interface{}{
				"big": map[string]interface{}{"command": "echo " + strings.Repeat("x", padding)},
			},
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		return body
	}

	big := buildPayload(2 << 20)
	require.Greater(t, len(big), maxAPIBodyBytes, "test payload must exceed the default cap")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(big))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code,
		"a 2 MiB valid config must save under the 4 MiB cap: %s", rec.Body.String())

	before, err := os.ReadFile(srv.configPath)
	require.NoError(t, err)

	// Over its own cap: rejected, and nothing is written.
	huge := buildPayload(int(maxConfigSaveBodyBytes) + 1)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(huge))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Contains(t, []int{http.StatusRequestEntityTooLarge, http.StatusBadRequest}, rec.Code,
		"over-cap config save: got %d", rec.Code)
	after, err := os.ReadFile(srv.configPath)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "a rejected save must not touch the config")
}

// ── (b) lockout key honesty ───────────────────────────────────────────

// Rotating X-Forwarded-For values must not buy a fresh lockout bucket: the key
// is the TCP peer address unless ZOP_TRUST_PROXY opts in.
func TestLoginLockoutIgnoresSpoofedForwardedFor(t *testing.T) {
	srv, store := newAuthOnlyServer(t)
	password, _ := store.GeneratedDefaultPassword()
	const peer = "203.0.113.7:5555"

	bad, err := json.Marshal(map[string]string{"username": "admin", "password": "wrong"})
	require.NoError(t, err)
	for i := 0; i < maxFailedLogins; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(bad))
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code, "attempt %d", i+1)
	}

	// A fresh spoofed header does NOT escape the lockout.
	good, err := json.Marshal(map[string]string{"username": "admin", "password": password})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(good))
	req.RemoteAddr = peer
	req.Header.Set("X-Forwarded-For", "198.51.100.200")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusTooManyRequests, rec.Code,
		"spoofed X-Forwarded-For must not reset the lockout")

	// A genuinely different peer is unaffected by this peer's lockout.
	req = httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(good))
	req.RemoteAddr = "203.0.113.8:5555"
	req.Header.Set("X-Forwarded-For", "198.51.100.201")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "a different peer must still be able to log in")
}

func TestClientKeyTrustProxy(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.1")

	// Default: header ignored, TCP peer used.
	require.Equal(t, "10.0.0.5", (&Server{}).clientKey(req))

	// Opt-in: the leftmost forwarded entry is the client.
	require.Equal(t, "203.0.113.9", (&Server{trustProxy: true}).clientKey(req))

	// No header even with the opt-in: fall back to the peer.
	bare := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	bare.RemoteAddr = "10.0.0.5:1234"
	require.Equal(t, "10.0.0.5", (&Server{trustProxy: true}).clientKey(bare))
}

func TestTrustProxyEnvParsing(t *testing.T) {
	for _, val := range []string{"1", "true", "TRUE", "yes", "on"} {
		t.Setenv("ZOP_TRUST_PROXY", val)
		require.True(t, envTruthy("ZOP_TRUST_PROXY"), "%q should be truthy", val)
	}
	for _, val := range []string{"", "0", "false", "no", "off", "maybe"} {
		t.Setenv("ZOP_TRUST_PROXY", val)
		require.False(t, envTruthy("ZOP_TRUST_PROXY"), "%q should be falsy", val)
	}
}

// Expired lockouts must be pruned whatever their count, while the counter of
// the key currently being incremented survives.
func TestLoginFailurePrune(t *testing.T) {
	store, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	require.NoError(t, err)
	now := time.Now()

	store.mu.Lock()
	store.failures["expired-locked"] = &loginAttempt{
		count: 4, lockedUntil: now.Add(-time.Minute), lastFailure: now.Add(-time.Hour),
	}
	store.failures["idle"] = &loginAttempt{count: 2, lastFailure: now.Add(-2 * loginLockoutPeriod)}
	store.failures["current"] = &loginAttempt{count: 2, lastFailure: now}
	store.mu.Unlock()

	store.recordLoginFailure("current")

	store.mu.RLock()
	_, expiredStill := store.failures["expired-locked"]
	_, idleStill := store.failures["idle"]
	current := store.failures["current"]
	store.mu.RUnlock()

	require.False(t, expiredStill, "expired lockout must be pruned regardless of count")
	require.False(t, idleStill, "idle counters must be pruned after a lockout period")
	require.NotNil(t, current)
	require.Equal(t, 3, current.count, "the current key's counter must survive pruning")
}

// ── (c) bootstrap password must never reach the log ───────────────────

func TestBootstrapPasswordNeverLogged(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "zop.log")
	lm, err := NewLogManager(logPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lm.Close() })

	storePath := filepath.Join(t.TempDir(), "users.json")
	store, err := NewUserStore(storePath)
	require.NoError(t, err)
	password, ok := store.GeneratedDefaultPassword()
	require.True(t, ok)
	require.NotEmpty(t, password)

	// The announcement still happens (operators need the context), without the
	// secret: /api/logs serves this buffer and file to any authenticated user.
	require.Eventually(t, func() bool {
		return strings.Contains(lm.ReadBuffer(), "generated password")
	}, 5*time.Second, 10*time.Millisecond, "bootstrap should still be logged (without the password)")
	require.NotContains(t, lm.ReadBuffer(), password, "log buffer must not contain the password")

	fileContent, err := os.ReadFile(logPath)
	require.NoError(t, err)
	require.NotContains(t, string(fileContent), password, "log file must not contain the password")

	// The one-time operator print goes to the original stderr only.
	var terminal bytes.Buffer
	srv := &Server{userStore: store}
	require.True(t, srv.PrintGeneratedPasswordNotice(&terminal))
	require.Contains(t, terminal.String(), password)

	// An existing store generates nothing, so nothing is printed.
	existing, err := NewUserStore(storePath)
	require.NoError(t, err)
	require.False(t, (&Server{userStore: existing}).PrintGeneratedPasswordNotice(&terminal))

	// The buffer still has no trace of the secret after both prints.
	require.NotContains(t, lm.ReadBuffer(), password)
}

// ── (d) logout ────────────────────────────────────────────────────────

func TestLogoutRequiresPOST(t *testing.T) {
	srv, store := newAuthOnlyServer(t)
	password, _ := store.GeneratedDefaultPassword()
	cookie := loginCookie(t, srv, password)

	// SameSite=Lax sends the cookie on a top-level GET navigation, so a
	// GET-able logout would let any link log the victim out.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/logout", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.NotNil(t, store.GetSession(cookie.Value), "GET /api/logout must not end the session")

	// An in-flight controller build for the token must be forgotten, so a
	// leader build for a dead token is not joined by anyone.
	srv.ctrlMu.Lock()
	srv.pendingCtrls[cookie.Value] = &controllerBuild{done: make(chan struct{})}
	srv.ctrlMu.Unlock()

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Nil(t, store.GetSession(cookie.Value), "POST /api/logout must end the session")

	srv.ctrlMu.Lock()
	_, pending := srv.pendingCtrls[cookie.Value]
	srv.ctrlMu.Unlock()
	require.False(t, pending, "logout must clear pendingCtrls for the token")
}

// ── (e) password change invalidates other sessions ────────────────────

func TestPasswordChangeKillsAllSessions(t *testing.T) {
	srv, store := newAuthOnlyServer(t)
	password, _ := store.GeneratedDefaultPassword()
	cookieA := loginCookie(t, srv, password)
	clearMustChange(srv)
	cookieB := loginCookie(t, srv, password)
	require.NotEqual(t, cookieA.Value, cookieB.Value)

	// Browser A rotates the password.
	body, err := json.Marshal(map[string]string{
		"current_password": password,
		"new_password":     "brandnewpass1",
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/password", bytes.NewReader(body))
	req.AddCookie(cookieA)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "password change: %s", rec.Body.String())

	// Both sessions are dead: a stolen cookie must not survive the rotation.
	for name, cookie := range map[string]*http.Cookie{"rotating": cookieA, "other browser": cookieB} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/auth/check", nil)
		req.AddCookie(cookie)
		srv.ServeHTTP(rec, req)
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%s session must be dead", name)
	}

	// The new password works.
	fresh := loginCookie(t, srv, "brandnewpass1")
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/auth/check", nil)
	req.AddCookie(fresh)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

// ── (g) /api/auth/check while a password change is required ───────────

func TestAuthCheckReachableWhileMustChangePassword(t *testing.T) {
	srv, store := newAuthOnlyServer(t)
	password, _ := store.GeneratedDefaultPassword()
	cookie := loginCookie(t, srv, password)
	require.True(t, store.MustChangePassword("admin"))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/auth/check", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code,
		"/api/auth/check must be reachable while a password change is required: %s", rec.Body.String())

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, true, resp["authenticated"])
	require.Equal(t, true, resp["must_change_password"])
	require.Equal(t, "admin", resp["username"])

	// Everything else stays blocked until the password is changed.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/send", bytes.NewReader([]byte(`{}`)))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
}
