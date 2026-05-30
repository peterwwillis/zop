package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestUserStore(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "users.json")
	store, err := NewUserStore(path)
	if err != nil {
		t.Fatalf("new user store: %v", err)
	}

	// Default user should exist
	if !store.Authenticate("admin", "admin") {
		t.Fatal("default admin should authenticate")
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
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "admin"})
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
