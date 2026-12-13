package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUserStore(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "users.json")
	store, err := NewUserStore(path)
	if err != nil {
		t.Fatalf("new user store: %v", err)
	}

	// Default admin must NOT use a well-known password
	if store.Authenticate("admin", "admin") {
		t.Fatal("default admin must not authenticate with known default password 'admin'")
	}
	generated, ok := store.GeneratedDefaultPassword()
	if !ok || generated == "" || generated == "admin" {
		t.Fatalf("expected generated non-default password, got %q (ok=%v)", generated, ok)
	}
	if !store.Authenticate("admin", generated) {
		t.Fatal("default admin should authenticate with generated password")
	}
	if !store.MustChangePassword("admin") {
		t.Fatal("default admin should be flagged MustChangePassword")
	}

	// Wrong password should fail
	if store.Authenticate("admin", "wrong") {
		t.Fatal("wrong password should fail")
	}

	// Create new user
	if err := store.CreateUser("alice", "secret"); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if !store.Authenticate("alice", "secret") {
		t.Fatal("new user should authenticate")
	}

	// Duplicate user should fail
	if err := store.CreateUser("alice", "other"); err == nil {
		t.Fatal("duplicate user should fail")
	}

	// SetPassword updates the hash and clears the MustChangePassword flag.
	if err := store.SetPassword("alice", "newsecret"); err != nil {
		t.Fatalf("set password: %v", err)
	}
	if store.Authenticate("alice", "secret") {
		t.Fatal("old password should no longer authenticate after SetPassword")
	}
	if !store.Authenticate("alice", "newsecret") {
		t.Fatal("new password should authenticate after SetPassword")
	}
	if store.MustChangePassword("alice") {
		t.Fatal("SetPassword should clear MustChangePassword flag")
	}
}

func TestUserStoreLockout(t *testing.T) {
	store, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatalf("new user store: %v", err)
	}
	password, _ := store.GeneratedDefaultPassword()
	const key = "admin|127.0.0.1"

	for i := 0; i < maxFailedLogins-1; i++ {
		store.recordLoginFailure(key)
	}
	if store.loginLocked(key) {
		t.Fatal("should not be locked before maxFailedLogins consecutive failures")
	}
	// The correct password still works while merely counting failures.
	if !store.Authenticate("admin", password) {
		t.Fatal("correct password should authenticate before lockout")
	}

	store.recordLoginFailure(key) // reaches maxFailedLogins -> lockout
	if !store.loginLocked(key) {
		t.Fatal("expected lockout after maxFailedLogins consecutive failures")
	}

	// Successful login clears the failure counter.
	store.clearLoginFailures(key)
	if store.loginLocked(key) {
		t.Fatal("lockout should clear after clearLoginFailures")
	}
}

func TestChangePasswordEndpoint(t *testing.T) {
	store, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatalf("new user store: %v", err)
	}
	generated, _ := store.GeneratedDefaultPassword()

	srv := &Server{addr: "127.0.0.1:8080", userStore: store}
	srv.setupRoutes()

	login := func(password string) (*httptest.ResponseRecorder, *http.Cookie) {
		body, _ := json.Marshal(map[string]string{"username": "admin", "password": password})
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body)))
		var cookies []*http.Cookie
		if rec.Code == http.StatusOK {
			cookies = rec.Result().Cookies()
		}
		var cookie *http.Cookie
		if len(cookies) > 0 {
			cookie = cookies[0]
		}
		return rec, cookie
	}

	// Login with the generated password; response must demand a change.
	rec, cookie := login(generated)
	if rec.Code != http.StatusOK {
		t.Fatalf("login with generated password failed: %d %s", rec.Code, rec.Body.String())
	}
	var loginResp struct {
		MustChangePassword bool `json:"must_change_password"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("decoding login response: %v", err)
	}
	if !loginResp.MustChangePassword {
		t.Error("login response should set must_change_password=true for fresh install")
	}

	// While flagged, other API endpoints must be blocked with 403...
	req := httptest.NewRequest(http.MethodPost, "/api/chat/send", bytes.NewReader([]byte(`{}`)))
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("API while MustChangePassword: got %d, want 403", rec.Code)
	}

	// ...but /api/password is reachable.
	changePw := func(current, newPw string) int {
		body, _ := json.Marshal(map[string]string{"current_password": current, "new_password": newPw})
		req := httptest.NewRequest(http.MethodPost, "/api/password", bytes.NewReader(body))
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := changePw("wrong-current", "longenough1"); code != http.StatusForbidden {
		t.Errorf("password change with wrong current password: got %d, want 403", code)
	}
	if code := changePw(generated, "short"); code != http.StatusBadRequest {
		t.Errorf("password change with short password: got %d, want 400", code)
	}
	if code := changePw(generated, "longenough1"); code != http.StatusOK {
		t.Errorf("password change: got %d, want 200 (%s)", code, rec.Body.String())
	}

	// Flag cleared. SetPassword kills EVERY session of the user, including the
	// one that made the change: a cookie stolen before the rotation must not
	// survive it. This browser must log in again with the new password.
	if store.MustChangePassword("admin") {
		t.Error("MustChangePassword should be false after successful change")
	}
	req = httptest.NewRequest(http.MethodGet, "/api/auth/check", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("session used for the change must be dead afterwards: got %d, want 401", rec.Code)
	}

	// The new password logs in, without a forced change.
	rec, newCookie := login("longenough1")
	if rec.Code != http.StatusOK {
		t.Fatalf("login with the new password failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("decoding login response: %v", err)
	}
	if loginResp.MustChangePassword {
		t.Error("login after a real password change must not ask for another change")
	}
	req = httptest.NewRequest(http.MethodGet, "/api/auth/check", nil)
	req.AddCookie(newCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("fresh session should be accepted: got %d", rec.Code)
	}
	if rec2, _ := login(generated); rec2.Code != http.StatusUnauthorized {
		t.Errorf("old generated password should no longer log in, got %d", rec2.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	store, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatalf("new user store: %v", err)
	}
	srv := &Server{addr: "127.0.0.1:8080", userStore: store}
	srv.setupRoutes()

	tryLogin := func(password string) int {
		body, _ := json.Marshal(map[string]string{"username": "admin", "password": password})
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
		req.RemoteAddr = "10.9.9.9:1234"
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}

	// maxFailedLogins-1 wrong attempts return 401...
	for i := 0; i < maxFailedLogins-1; i++ {
		if code := tryLogin("badpass"); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401", i+1, code)
		}
	}
	// ...the final wrong attempt locks the source...
	if code := tryLogin("badpass"); code != http.StatusUnauthorized {
		t.Fatalf("locking attempt: got %d, want 401", code)
	}
	// ...and further attempts get 429 even with the CORRECT password.
	generated, _ := store.GeneratedDefaultPassword()
	if code := tryLogin(generated); code != http.StatusTooManyRequests {
		t.Errorf("post-lockout login with correct password: got %d, want 429", code)
	}
}

func TestAuthMiddleware(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "users.json")
	store, err := NewUserStore(path)
	if err != nil {
		t.Fatalf("new user store: %v", err)
	}

	srv := &Server{addr: ":8080", userStore: store}
	srv.setupRoutes()

	// Health endpoint should be open
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health should be open, got %d", rec.Code)
	}

	// Protected endpoint without auth should fail
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/send", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// Login
	genPass, _ := store.GeneratedDefaultPassword()
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": genPass})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}

	// Extract cookie
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}
	sessionCookie := cookies[0]

	// Protected endpoint with cookie should succeed (but may 404 if not implemented)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/send", nil)
	req.AddCookie(sessionCookie)
	srv.ServeHTTP(rec, req)
	if rec.Code == http.StatusUnauthorized {
		t.Fatal("expected authenticated request to not be 401")
	}
}

// /api/auth/check validates the session cookie WITHOUT building a per-user
// controller, so the SPA can decide between login screen and app instantly.
func TestHandleAuthCheck(t *testing.T) {
	srv := newTestServer(t)

	// No cookie -> 401
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/auth/check", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// Wrong method -> 405
	cookie := login(t, srv)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/auth/check", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	// Valid session -> 200 with username and no forced password change
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/auth/check", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	err := json.NewDecoder(rec.Body).Decode(&resp)
	require.NoError(t, err)
	require.Equal(t, true, resp["authenticated"])
	require.Equal(t, "admin", resp["username"])
	require.Equal(t, false, resp["must_change_password"])
}
