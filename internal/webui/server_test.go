package webui

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// disableTTSDownloads points ZOP_TTS_MODEL at a regular file, so the TTS
// engine's model check fails at once ("not a directory") instead of
// downloading a voice model from github.com.
//
// A test cannot simply build a controller with TTS off: the web UI builds a
// per-user controller with zopapp.WithTTS(true) (see buildControllerAsLeader),
// so the model path is the only lever a test has. Without this, every
// controller build waited ~12s for a download the test network cannot make,
// which starved the suite under memory pressure and made it flaky.
//
// The tts package logs "TTS model not found ... downloading from ..." *before*
// it tries to create the directory, so that line still appears; the following
// mkdir fails at once, no HTTP request is made, and the controller carries on
// without a speaker (see the "TTS initialization failed" line in the log).
func disableTTSDownloads(t *testing.T) {
	t.Helper()
	modelPath := filepath.Join(t.TempDir(), "tts-model-path-is-not-a-directory")
	require.NoError(t, os.WriteFile(modelPath, nil, 0o600))
	t.Setenv("ZOP_TTS_MODEL", modelPath)
}

// newTestServer creates a Server backed by a temporary config.
func newTestServer(t *testing.T) *Server {
	t.Helper()
	disableTTSDownloads(t)
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.toml")
	_, err := config.EnsureConfigFile(configPath)
	require.NoError(t, err)

	ctrl, err := zopapp.NewController(configPath, "test", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })

	// Isolate the user store per test: a shared default path would only
	// generate the admin password on first creation and later tests would
	// have no way to know it.
	userStore, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	require.NoError(t, err)

	srv, err := NewServer(":0", ctrl, nil)
	require.NoError(t, err)
	srv.userStore = userStore
	return srv
}

func login(t *testing.T, srv *Server) *http.Cookie {
	t.Helper()
	password, _ := srv.userStore.GeneratedDefaultPassword()
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": password})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "login failed: %s", rec.Body.String())
	// Simulate a completed first-login password change so tests exercise the
	// normal API surface; the forced-change flow itself is covered by
	// TestChangePasswordEndpoint.
	srv.userStore.mu.Lock()
	if u, ok := srv.userStore.users["admin"]; ok {
		u.MustChangePassword = false
	}
	srv.userStore.mu.Unlock()
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	return cookies[0]
}

// ── Auth ──────────────────────────────────────────────────────────────

func TestHandleLogin(t *testing.T) {
	srv := newTestServer(t)

	// Valid login
	password, _ := srv.userStore.GeneratedDefaultPassword()
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": password})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	require.NotEmpty(t, cookies[0].Value)

	// Invalid credentials
	body, _ = json.Marshal(map[string]string{"username": "admin", "password": "wrong"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// Wrong method
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/login", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	// Invalid JSON
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader("not json"))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestHandleLogout(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Cookie should be cleared
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	require.Empty(t, cookies[0].Value)
}

// ── Health ────────────────────────────────────────────────────────────

func TestHandleHealth(t *testing.T) {
	srv := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "ok", resp["status"])

	// Wrong method
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/health", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// ── Config ────────────────────────────────────────────────────────────

func TestHandleConfig(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Contains(t, resp, "agents")
	require.Contains(t, resp, "active_agent")
	require.Contains(t, resp, "providers")
	require.Contains(t, resp, "current_provider")

	agents, ok := resp["agents"].([]interface{})
	require.True(t, ok)
	require.NotEmpty(t, agents)

	providers, ok := resp["providers"].([]interface{})
	require.True(t, ok)
	require.NotEmpty(t, providers)
}

func TestHandleConfigUnauthorized(t *testing.T) {
	srv := newTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleConfigFull(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config/full", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Contains(t, resp, "agents")
	require.Contains(t, resp, "providers")
	require.Contains(t, resp, "models")
	require.Contains(t, resp, "templates")
	require.Contains(t, resp, "tts")
}

func TestHandleConfigSave(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	payload := map[string]interface{}{
		"agents": map[string]interface{}{
			"test-agent": map[string]interface{}{
				"provider": "openai",
				"model":    "gpt4o",
			},
		},
		"providers": map[string]interface{}{
			"openai": map[string]interface{}{
				"engine": "openai",
			},
		},
	}
	body, _ := json.Marshal(payload)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "ok", resp["status"])
}

// ── Chat ──────────────────────────────────────────────────────────────

func TestHandleChatMessages(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/chat/messages", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Contains(t, resp, "messages")
}

func TestHandleChatClear(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/clear", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestHandleChatSendErrors(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Empty prompt
	body, _ := json.Marshal(map[string]string{"prompt": "  "})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/send", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Invalid JSON
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader("bad"))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Wrong method
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/chat/send", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// ── Agent ─────────────────────────────────────────────────────────────

func TestHandleAgentSwitch(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Switch to valid agent
	body, _ := json.Marshal(map[string]string{"agent": "claude"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/agent/switch", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "ok", resp["status"])
	require.Equal(t, "claude", resp["agent"])

	// Switch to invalid agent
	body, _ = json.Marshal(map[string]string{"agent": "nonexistent"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/agent/switch", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// ── Models ────────────────────────────────────────────────────────────

func TestHandleModels(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/models", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	// May return 200 with empty list or error depending on provider. A provider
	// failure is a 502 (see error_contract_test.go), never a 200 + error field.
	require.Contains(t, []int{http.StatusOK, http.StatusBadGateway}, rec.Code)
}

// ── Sessions ──────────────────────────────────────────────────────────

func TestHandleSessionCreateAndList(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Create a session
	body, _ := json.Marshal(map[string]string{"name": "test-session", "folder": "test-folder"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// List sessions
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Contains(t, resp, "folders")
	require.Contains(t, resp, "current")
}

func TestHandleSessionSwitch(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"name": "switched-session"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/switched-session/switch", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestHandleSessionDelete(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Create then delete
	body, _ := json.Marshal(map[string]string{"name": "to-delete"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/sessions/to-delete", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestHandleSessionRename(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Create a session
	body, _ := json.Marshal(map[string]string{"name": "old-name"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Rename it
	body, _ = json.Marshal(map[string]string{"new_name": "new-name"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions/old-name/rename", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

// ── Folders ───────────────────────────────────────────────────────────

func TestHandleFolders(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// GET folders
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/folders", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Contains(t, resp, "folders")

	// POST folder (creates no-op response)
	body, _ := json.Marshal(map[string]string{"name": "my-folder"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/folders", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// DELETE folder
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/folders/my-folder", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

// ── Settings ──────────────────────────────────────────────────────────

func TestHandleSettings(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Contains(t, resp, "tools_enabled")
	require.Contains(t, resp, "agent")
}

func TestHandleToolsToggle(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]bool{"enabled": false})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tools/toggle", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "ok", resp["status"])
	require.Equal(t, false, resp["tools_enabled"])

	// Toggle back on
	body, _ = json.Marshal(map[string]bool{"enabled": true})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/tools/toggle", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

// ── Static files ──────────────────────────────────────────────────────

func TestStaticFiles(t *testing.T) {
	srv := newTestServer(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "<!DOCTYPE html>")

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/app.css", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "text/css")

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/app.js", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "javascript")
}

// ── SSE writer ────────────────────────────────────────────────────────

func TestSSEWriter(t *testing.T) {
	rec := httptest.NewRecorder()
	sse, err := newSSEWriter(rec)
	require.NoError(t, err)
	require.NotNil(t, sse)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))

	err = sse.WriteEvent("chunk", "hello")
	require.NoError(t, err)
	require.Contains(t, rec.Body.String(), "event: chunk")
	require.Contains(t, rec.Body.String(), "data: hello")

	err = sse.WriteEvent("done", "")
	require.NoError(t, err)
	require.Contains(t, rec.Body.String(), "event: done")
}

// ── Logs ───────────────────────────────────────────────────────────────

func TestHandleLogs(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, rec.Code)
}

func TestHandleLogsUnauthorized(t *testing.T) {
	srv := newTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

// ── Transcribe ─────────────────────────────────────────────────────────

func TestHandleTranscribeUnauthorized(t *testing.T) {
	srv := newTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", strings.NewReader("audio data"))
	req.Header.Set("Content-Type", "audio/wav")
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleTranscribeWrongMethod(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/transcribe", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestHandleTranscribeEmptyBody(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// ── Provider Switch ────────────────────────────────────────────────────

func TestHandleProviderSwitch(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"provider": "openai"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/provider/switch", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "ok", resp["status"])
	require.Equal(t, "openai", resp["provider"])
}

func TestHandleProviderSwitchInvalid(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"provider": "nonexistent"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/provider/switch", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// ── Model Switch ───────────────────────────────────────────────────────

func TestHandleModelSwitch(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"model": "gpt-4o-mini"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/model/switch", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Contains(t, []int{http.StatusOK, http.StatusBadRequest}, rec.Code)
}

// ── Provider Models ────────────────────────────────────────────────────

func TestHandleProviderModelsGet(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/providers/openai/models", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	// 200 with a model list on success; without network access ListModels
	// fails and must surface a real error status (not "0 models").
	require.Contains(t, []int{http.StatusOK, http.StatusBadGateway}, rec.Code)
	if rec.Code == http.StatusOK {
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Contains(t, resp, "models")
	}
}

func TestHandleProviderModelsUnknown(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/providers/nonexistent/models", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	// Unknown providers are a client error now (not a silent empty list).
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestHandleProviderModelsDiscover(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"mode": "discover"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/providers/openai/models", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Contains(t, []int{http.StatusOK, http.StatusInternalServerError, http.StatusBadRequest, http.StatusServiceUnavailable, http.StatusBadGateway}, rec.Code)
}

// ── Session Move ───────────────────────────────────────────────────────

func TestHandleSessionMove(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Create a session
	body, _ := json.Marshal(map[string]string{"name": "movable", "folder": "source"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Move session
	body, _ = json.Marshal(map[string]string{"new_folder": "dest"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions/movable/move", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
}

// ── LastSessionStore ───────────────────────────────────────────────────

func TestLastSessionStore(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "last_session.json")

	ls, err := newLastSessionStore(path)
	require.NoError(t, err)
	require.Empty(t, ls.Get("user1"))

	// Set and get
	require.NoError(t, ls.Set("user1", "session-a"))
	require.Equal(t, "session-a", ls.Get("user1"))
	require.Empty(t, ls.Get("user2"))

	// Overwrite
	require.NoError(t, ls.Set("user1", "session-b"))
	require.Equal(t, "session-b", ls.Get("user1"))

	// Clear
	require.NoError(t, ls.Set("user1", ""))
	require.Empty(t, ls.Get("user1"))

	// Persistence
	require.NoError(t, ls.Set("user1", "session-c"))
	ls2, err := newLastSessionStore(path)
	require.NoError(t, err)
	require.Equal(t, "session-c", ls2.Get("user1"))
}

func TestLastSessionStoreLoadErrors(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "bad.json")
	require.NoError(t, os.WriteFile(path, []byte("not json"), 0600))
	_, err := newLastSessionStore(path)
	require.Error(t, err)
}

// A file containing literal "null" (which Marshal writes for an empty map)
// must not leave the in-memory map nil, or the next Set panics with
// "assignment to entry in nil map".
func TestLastSessionStoreNullFileDoesNotPanic(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "last_session.json")
	require.NoError(t, os.WriteFile(path, []byte("null"), 0600))

	ls, err := newLastSessionStore(path)
	require.NoError(t, err)
	require.Empty(t, ls.Get("user1"))
	require.NotNil(t, ls.sessions)

	// Must not panic.
	require.NoError(t, ls.Set("user1", "session-a"))
	require.Equal(t, "session-a", ls.Get("user1"))

	// Roundtrip: the rewritten file is valid JSON again.
	ls2, err := newLastSessionStore(path)
	require.NoError(t, err)
	require.Equal(t, "session-a", ls2.Get("user1"))
}

// recoverMiddleware must convert a panicking handler into a 500 (not crash
// the server) and log the panic value together with the stack.
func TestRecoverMiddlewareReturns500AndLogsStack(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	handler := recoverMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom: assignment to entry in nil map")
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/boom", nil))
	require.Equal(t, http.StatusInternalServerError, rec.Code)

	out := buf.String()
	require.Contains(t, out, "boom")
	require.Contains(t, out, "GET /api/boom")
	// Stack trace present so the origin handler is identifiable.
	require.Contains(t, out, "goroutine")
}

// ── Session Persistence ────────────────────────────────────────────────

func TestSessionSwitchPersistsLastSession(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Switch to a named session
	body, _ := json.Marshal(map[string]string{"name": "persisted-session"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/persisted-session/switch", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Verify last session was stored in its stored (agent-suffixed) form
	require.Equal(t, "persisted-session-"+sessionController(t, srv, cookie).ActiveAgent(),
		srv.lastSessionStore.Get("admin"))
}

func TestSessionCreatePersistsLastSession(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"name": "created-session"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Stored form: create records the agent-suffixed name, not the raw request.
	require.Equal(t, "created-session-"+sessionController(t, srv, cookie).ActiveAgent(),
		srv.lastSessionStore.Get("admin"))
}

func TestChatClearDoesNotLoseSession(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Create a named session
	body, _ := json.Marshal(map[string]string{"name": "my-session"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Clear chat (should not lose the session file)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/clear", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// Verify the session still exists in the list
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	sessions, ok := resp["sessions"].([]interface{})
	require.True(t, ok)
	// Session names include the agent suffix (e.g. "my-session-default")
	found := false
	for _, s := range sessions {
		if sStr, ok := s.(string); ok && strings.Contains(sStr, "my-session") {
			found = true
			break
		}
	}
	require.True(t, found, "session 'my-session' should still exist after clear")
}

// ── Login edge cases ───────────────────────────────────────────────────

func TestHandleLoginMissingUsername(t *testing.T) {
	srv := newTestServer(t)

	body, _ := json.Marshal(map[string]string{"password": "admin"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHandleLoginMissingPassword(t *testing.T) {
	srv := newTestServer(t)

	body, _ := json.Marshal(map[string]string{"username": "admin"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

// ── Lifecycle (H8) ────────────────────────────────────────────────────

// Concurrent first requests for the same session token must produce exactly
// ONE controller: each duplicate build loads a full TTS engine, and the SPA
// boot fires five parallel initial loads (OOM on memory-constrained hosts).
func TestGetUserControllerSingleFlight(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	const n = 6
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
			req.AddCookie(cookie)
			uc, err := srv.getUserController(req)
			if err == nil && (uc == nil || uc.ctrl == nil) {
				err = fmt.Errorf("got nil controller without error")
			}
			results <- err
		}()
	}
	for i := 0; i < n; i++ {
		require.NoError(t, <-results)
	}

	srv.ctrlMu.Lock()
	defer srv.ctrlMu.Unlock()
	require.Len(t, srv.controllers, 1, "exactly one controller should exist")
	require.Empty(t, srv.pendingCtrls, "no builds should remain pending")
}

// A Server built as a struct literal — which is how several tests construct a
// cheap, controller-less server (see auth_test.go, auth_middleware_test.go) —
// has nil controller maps. A request that reached getUserController used to die
// on the pendingCtrls write with "assignment to entry in nil map", recovered by
// recoverMiddleware as a bare 500 with a panic in the log (ding-9adcd13a).
//
// The handler must initialise the maps itself, exactly as it already does for
// modelCache, so a partially built Server degrades into a normal error instead
// of a recovered panic.
func TestGetUserControllerOnServerLiteralDoesNotPanicOnNilMaps(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	store, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	require.NoError(t, err)
	password, _ := store.GeneratedDefaultPassword()

	// Unparseable config: the build must fail fast instead of loading a real
	// TTS engine. This test is about map initialisation, not the build.
	configPath := filepath.Join(t.TempDir(), "broken.toml")
	require.NoError(t, os.WriteFile(configPath, []byte("this is not [[[ valid toml"), 0600))

	srv := &Server{addr: "127.0.0.1:0", userStore: store, configPath: configPath}
	srv.setupRoutes()

	body, err := json.Marshal(map[string]string{"username": "admin", "password": password})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body)))
	require.Equal(t, http.StatusOK, rec.Code, "login failed: %s", rec.Body.String())
	cookie := rec.Result().Cookies()[0]

	// Drop the forced first-login password change so /api/chat/send is reachable.
	store.mu.Lock()
	store.users["admin"].MustChangePassword = false
	store.mu.Unlock()

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/send", strings.NewReader(`{"prompt":"hi"}`))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)

	require.NotContains(t, buf.String(), "assignment to entry in nil map",
		"getUserController must initialise nil controller maps: %s", buf.String())
	require.NotContains(t, buf.String(), "panic serving",
		"no handler panic is acceptable on a struct-literal Server: %s", buf.String())
	// The build failure surfaces as a normal 500 under the JSON error
	// contract: a generic body to the client, the cause in the server log.
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Contains(t, rec.Body.String(), "internal error",
		"the 500 body must use the generic error contract: %s", rec.Body.String())
	require.Contains(t, buf.String(), "creating controller",
		"the real build error must be logged server-side: %s", buf.String())

	srv.ctrlMu.Lock()
	defer srv.ctrlMu.Unlock()
	require.NotNil(t, srv.controllers, "controllers map must be initialised by the handler")
	require.NotNil(t, srv.pendingCtrls, "pendingCtrls map must be initialised by the handler")
	require.Empty(t, srv.pendingCtrls, "a failed build must not stay pending")
}

func TestExpiredSessionEvictsController(t *testing.T) {
	srv := newTestServer(t)

	// Session A stays valid; session B expires while holding a controller.
	cookieA := login(t, srv)
	reqA := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	reqA.AddCookie(cookieA)
	_, err := srv.getUserController(reqA)
	require.NoError(t, err)

	cookieB := login(t, srv)
	reqB := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	reqB.AddCookie(cookieB)
	_, err = srv.getUserController(reqB)
	require.NoError(t, err)
	srv.ctrlMu.Lock()
	require.Len(t, srv.controllers, 2)
	srv.ctrlMu.Unlock()

	// Expire session B behind the store's back to simulate timeout.
	srv.userStore.mu.Lock()
	if sess, ok := srv.userStore.sessions[cookieB.Value]; ok {
		sess.ExpiresAt = time.Now().Add(-time.Minute)
	}
	srv.userStore.mu.Unlock()

	// The next valid request reaps B's abandoned controller.
	_, err = srv.getUserController(reqA)
	require.NoError(t, err)

	srv.ctrlMu.Lock()
	defer srv.ctrlMu.Unlock()
	require.Len(t, srv.controllers, 1)
	_, stillThere := srv.controllers[cookieB.Value]
	require.False(t, stillThere, "expired session's controller should be evicted")
}

func TestShutdownClosesControllers(t *testing.T) {
	srv := newTestServer(t)

	cookie := login(t, srv)
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.AddCookie(cookie)
	_, err := srv.getUserController(req)
	require.NoError(t, err)
	srv.ctrlMu.Lock()
	require.Len(t, srv.controllers, 1)
	srv.ctrlMu.Unlock()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	// Wait until the http.Server is installed before shutting down.
	require.Eventually(t, func() bool {
		srv.ctrlMu.Lock()
		defer srv.ctrlMu.Unlock()
		return srv.httpSrv != nil
	}, 5*time.Second, 10*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, srv.Shutdown(ctx))

	// ListenAndServe must report shutdown as a clean stop, not an error.
	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("ListenAndServe did not return after Shutdown")
	}

	// All per-session controllers are released.
	srv.ctrlMu.Lock()
	defer srv.ctrlMu.Unlock()
	require.Empty(t, srv.controllers)
}

// ── Abandoned / failed controller builds (ding-790fba9a) ─

// breakServerConfig points the server at an unparseable config file so the
// next controller build fails fast, then returns a function that restores the
// good config. Only call it while no controller build is in flight: the field
// is read by the build leader.
func breakServerConfig(t *testing.T, srv *Server) (restore func()) {
	t.Helper()
	good := srv.configPath
	broken := filepath.Join(t.TempDir(), "broken.toml")
	require.NoError(t, os.WriteFile(broken, []byte("this is not [[[ valid toml"), 0600))
	srv.configPath = broken
	return func() { srv.configPath = good }
}

// A leader whose client disconnects mid-build must release the pending build:
// otherwise the stale pendingCtrls entry turns every later request for the
// still-valid token into a follower that waits on a build nobody will finish,
// bricking that session until restart.
func TestAbandonedControllerBuildDoesNotBrickSession(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Fail the build fast so the leader parks in its retry backoff — the window
	// where it notices a disconnected client and returns early.
	restoreConfig := breakServerConfig(t, srv)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leaderReq := httptest.NewRequest(http.MethodGet, "/api/config", nil).WithContext(ctx)
	leaderReq.AddCookie(cookie)

	leaderDone := make(chan error, 1)
	go func() {
		_, err := srv.getUserController(leaderReq)
		leaderDone <- err
	}()

	// Wait for the leader to register its build, remember it, then abandon it.
	var abandoned *controllerBuild
	require.Eventually(t, func() bool {
		srv.ctrlMu.Lock()
		defer srv.ctrlMu.Unlock()
		for _, b := range srv.pendingCtrls {
			abandoned = b
		}
		return abandoned != nil
	}, 10*time.Second, time.Millisecond)
	cancel()

	select {
	case err := <-leaderDone:
		require.Error(t, err, "an abandoned leader should report the disconnect")
	case <-time.After(10 * time.Second):
		t.Fatal("leader did not return after its client disconnected")
	}

	// The abandoned build must be finished for anyone waiting on it: done is
	// closed exactly once and carries an error, never a bare abandoned entry.
	select {
	case <-abandoned.done:
	default:
		t.Fatal("abandoned build left build.done unclosed (followers would block forever)")
	}
	require.Error(t, abandoned.err, "followers of an abandoned build must get an error, not a hang")

	srv.ctrlMu.Lock()
	pending := len(srv.pendingCtrls)
	srv.ctrlMu.Unlock()
	require.Zero(t, pending, "abandoned build must be cleared from pendingCtrls")

	restoreConfig()

	// The token is still valid, so the next request must build a controller.
	// A bounded context makes a regression fail fast instead of hanging.
	useCtx, useCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer useCancel()
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil).WithContext(useCtx)
	req.AddCookie(cookie)
	uc, err := srv.getUserController(req)
	require.NoError(t, err, "session token bricked by the abandoned build")
	require.NotNil(t, uc)
	require.NotNil(t, uc.ctrl)
}

// A build that fails outright must publish its error to the followers waiting
// on it, and must not leave a pending entry or a published controller behind.
func TestControllerBuildFailureReachesFollowers(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	restoreConfig := breakServerConfig(t, srv)
	defer restoreConfig()

	const n = 3
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "/api/config", nil).WithContext(ctx)
			req.AddCookie(cookie)
			_, err := srv.getUserController(req)
			errs <- err
		}()
	}

	for i := 0; i < n; i++ {
		select {
		case err := <-errs:
			require.Error(t, err, "a failed build must surface an error, not a nil controller")
			require.ErrorContains(t, err, "creating controller",
				"followers should see the leader's build error")
		case <-time.After(20 * time.Second):
			t.Fatal("a follower hung on a failed build")
		}
	}

	srv.ctrlMu.Lock()
	pending := len(srv.pendingCtrls)
	controllers := len(srv.controllers)
	srv.ctrlMu.Unlock()
	require.Zero(t, pending, "no build may stay pending after a failure")
	require.Zero(t, controllers, "a failed build must not publish a controller")
}

// ── Per-user session isolation (H4) ───────────────────────────────────

// createUserAndLogin registers a new user and returns a session cookie.
func createUserAndLogin(t *testing.T, srv *Server, username, password string) *http.Cookie {
	t.Helper()
	require.NoError(t, srv.userStore.CreateUser(username, password))
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "login failed: %s", rec.Body.String())
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	return cookies[0]
}

func listSessionsViaAPI(t *testing.T, srv *Server, cookie *http.Cookie) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Sessions []string `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp.Sessions
}

func TestPerUserSessionIsolation(t *testing.T) {
	srv := newTestServer(t)
	configDir := filepath.Dir(srv.configPath)

	cookieA := login(t, srv) // admin
	cookieB := createUserAndLogin(t, srv, "bob", "bobpassword1")

	// Each user creates and persists a distinctly named session.
	for _, tc := range []struct {
		cookie *http.Cookie
		name   string
	}{{cookieA, "admin-private"}, {cookieB, "bob-private"}} {
		body, _ := json.Marshal(map[string]string{"name": tc.name})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body))
		req.AddCookie(tc.cookie)
		srv.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)

		// Persist the session so it appears in listings.
		getReq := httptest.NewRequest(http.MethodGet, "/api/config", nil)
		getReq.AddCookie(tc.cookie)
		uc, err := srv.getUserController(getReq)
		require.NoError(t, err)
		require.NoError(t, uc.ctrl.SaveCurrentSession())
	}

	// Sessions are stored in per-user directories under the config dir.
	for _, user := range []string{"admin", "bob"} {
		info, err := os.Stat(filepath.Join(configDir, "sessions", user))
		require.NoError(t, err, "missing per-user session dir for %s", user)
		require.True(t, info.IsDir())
	}

	sessionsA := listSessionsViaAPI(t, srv, cookieA)
	sessionsB := listSessionsViaAPI(t, srv, cookieB)

	// Session names may carry an "-<agent>" suffix; match on the base name.
	hasNamed := func(list []string, base string) bool {
		for _, s := range list {
			if s == base || strings.HasPrefix(s, base+"-") {
				return true
			}
		}
		return false
	}
	require.True(t, hasNamed(sessionsA, "admin-private"))
	require.False(t, hasNamed(sessionsA, "bob-private"), "admin must not see bob's sessions")
	require.True(t, hasNamed(sessionsB, "bob-private"))
	require.False(t, hasNamed(sessionsB, "admin-private"), "bob must not see admin's sessions")

	// Admin cannot delete bob's session: the delete is scoped to admin's
	// own session directory and must leave bob's session intact.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/sessions/bob-private", nil)
	req.AddCookie(cookieA)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, hasNamed(listSessionsViaAPI(t, srv, cookieB), "bob-private"),
		"admin deleted a session it does not own")

	// Folder assignments are namespaced too: bob moves his session into a
	// folder; admin's folder list stays empty.
	body, _ := json.Marshal(map[string]string{"folder": "bob-folder"})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/sessions/bob-private/move", bytes.NewReader(body))
	req.AddCookie(cookieB)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/folders", nil)
	req.AddCookie(cookieA)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var foldersResp struct {
		Folders []string `json:"folders"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &foldersResp))
	require.NotContains(t, foldersResp.Folders, "bob-folder", "admin sees bob's folders")
}

func TestCreateUserRejectsUnsafeUsername(t *testing.T) {
	srv := newTestServer(t)
	for _, name := range []string{"", "../evil", "has space", "slash/name", "dot.name", strings.Repeat("x", 66)} {
		err := srv.userStore.CreateUser(name, "password123")
		require.Error(t, err, "username %q should be rejected", name)
	}
	require.NoError(t, srv.userStore.CreateUser("ok_name-1", "password123"))
}

func TestHandleTranscribeBodyTooLarge(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// A body over maxTranscribeUpload must be rejected outright by the
	// MaxBytesReader rather than spilling to unbounded disk temp files.
	big := make([]byte, maxTranscribeUpload+1)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", bytes.NewReader(big))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// ── L-sweep behaviors ─────────────────────────────────────────────────

// Missing or invalid session cookies must yield 401 (not 500) across the
// authenticated API surface.
func TestAuthErrorsReturn401(t *testing.T) {
	srv := newTestServer(t)

	paths := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/messages"},
		{http.MethodGet, "/api/config/full"},
		{http.MethodGet, "/api/sessions"},
		{http.MethodGet, "/api/models"},
	}
	for _, p := range paths {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(p.method, p.path, nil)
		srv.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code,
			"missing cookie on %s %s must be 401", p.method, p.path)
	}

	// Invalid token is also 401.
	cookie := login(t, srv)
	bad := *cookie
	bad.Value = "forged-token"
	for _, p := range paths {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(p.method, p.path, nil)
		req.AddCookie(&bad)
		srv.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code,
			"invalid cookie on %s %s must be 401", p.method, p.path)
	}
}

// GET /api/config/full is read-only: non-GET methods are rejected.
func TestHandleConfigFullRejectsNonGet(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/full", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// Empty tool-policy lists in /api/config/full must marshal as [] not null.
func TestHandleConfigFullEmptyListsAreArrays(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config/full", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	policy, ok := raw["tool_policy"]
	require.True(t, ok, "tool_policy key missing")
	assert.NotContains(t, string(policy), ": null",
		"empty policy lists must serialize as [] not null: %s", policy)

	// Check each policy list serializes as a JSON array (empty -> [], not null).
	var lists map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw["tool_policy"], &lists))
	for _, key := range []string{"allow_list", "deny_list", "allow_tags", "deny_tags"} {
		v, ok := lists[key]
		require.True(t, ok, "%s missing from tool_policy", key)
		assert.Equal(t, "[]", string(v), "%s must serialize as [] not null", key)
	}
}

// requestIsTLS must treat X-Forwarded-Proto: https as TLS so the session
// cookie gets the Secure attribute behind a TLS-terminating proxy.
func TestRequestIsTLS(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	assert.False(t, requestIsTLS(r), "plain request is not TLS")

	tlsReq := r.Clone(context.Background())
	tlsReq.TLS = &tls.ConnectionState{}
	assert.True(t, requestIsTLS(tlsReq))

	proxied := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	proxied.Header.Set("X-Forwarded-Proto", "https")
	assert.True(t, requestIsTLS(proxied), "X-Forwarded-Proto https counts as TLS")
}

// ── Session lifecycle (ding-6443c6a2) ────────────────────────────────────
//
// Handler-level coverage: "New chat" must not resurrect the cleared session on
// the next controller rebuild, deleting the current session must not resurrect
// it on the next save, deletes/renames must resolve the agent suffix, rename
// collisions are 409s, invalid names are 400s, and every last-session write
// stores the stored (agent-suffixed) name.

// sessionController returns the per-user controller, building it with a cheap
// authenticated request if necessary.
func sessionController(t *testing.T, srv *Server, cookie *http.Cookie) *zopapp.Controller {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	srv.ctrlMu.Lock()
	defer srv.ctrlMu.Unlock()
	uc := srv.controllers[cookie.Value]
	require.NotNil(t, uc, "no controller was built for the session cookie")
	return uc.ctrl
}

// forgetController drops and closes the cached controller for a cookie, so the
// next authenticated request rebuilds it from disk — the same path a reload,
// config save, restart, or relogin takes.
func forgetController(t *testing.T, srv *Server, cookie *http.Cookie) {
	t.Helper()
	srv.ctrlMu.Lock()
	uc := srv.controllers[cookie.Value]
	delete(srv.controllers, cookie.Value)
	srv.ctrlMu.Unlock()
	if uc != nil && uc.ctrl != nil {
		require.NoError(t, uc.ctrl.Close())
	}
}

// userSessionDir returns the directory where a web user's sessions live.
func userSessionDir(srv *Server, user string) string {
	return filepath.Join(filepath.Dir(srv.configPath), "sessions", user)
}

// sessionFilePath returns the transcript path for a STORED session name.
func sessionFilePath(srv *Server, user, stored string) string {
	return filepath.Join(userSessionDir(srv, user), stored+".json")
}

// sessionRequest performs an authenticated request with an optional JSON body.
func sessionRequest(t *testing.T, srv *Server, cookie *http.Cookie, method, path string, payload interface{}) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		require.NoError(t, err)
		body = bytes.NewReader(data)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, body)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	return rec
}

// blockingProvider parks inside Complete until release is closed, so tests can
// exercise handlers while a turn is still streaming.
type blockingProvider struct {
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockingProvider() *blockingProvider {
	return &blockingProvider{reached: make(chan struct{}), release: make(chan struct{})}
}

func (m *blockingProvider) Complete(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
	m.once.Do(func() { close(m.reached) })
	<-m.release
	return provider.CompletionResponse{Content: "late reply"}, nil
}

func (m *blockingProvider) Name() string { return "blocking" }

func (m *blockingProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}

// createSession creates (and switches to) a session through the API.
func createSession(t *testing.T, srv *Server, cookie *http.Cookie, name string) {
	t.Helper()
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions", map[string]string{"name": name})
	require.Equal(t, http.StatusOK, rec.Code, "create %q failed: %s", name, rec.Body.String())
}

// "New chat" clears the conversation, so the session remembered for a rebuild
// must be the fresh one — otherwise a reload/restart/config save restores the
// session that was just cleared and its conversation comes back.
func TestChatClearDoesNotRestoreClearedSession(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	ctrl.SetProvider(&streamingMockProvider{content: "old answer"})
	createSession(t, srv, cookie, "clear-me")
	cleared := ctrl.CurrentSession()
	require.Equal(t, "clear-me-"+agent, cleared)

	_, err := ctrl.SendPrompt(context.Background(), "secret question", nil)
	require.NoError(t, err)
	require.FileExists(t, sessionFilePath(srv, "admin", cleared))

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/chat/clear", nil)
	require.Equal(t, http.StatusOK, rec.Code)

	fresh := ctrl.CurrentSession()
	require.NotEqual(t, cleared, fresh, "clearing must move to a fresh session")
	require.Equal(t, fresh, srv.lastSessionStore.Get("admin"),
		"the last-session store still points at the cleared session")

	// A rebuild must restore the fresh session, not the cleared one.
	forgetController(t, srv, cookie)
	rebuilt := sessionController(t, srv, cookie)
	require.Equal(t, fresh, rebuilt.CurrentSession())
	for _, m := range rebuilt.Messages() {
		require.NotContains(t, m.Content, "secret question",
			"the cleared conversation came back after a controller rebuild")
	}
}

// Deleting the CURRENT session must also move the controller off it, or the
// next commit re-creates the file the user just deleted.
func TestSessionDeleteCurrentDoesNotResurrect(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	ctrl.SetProvider(&streamingMockProvider{content: "answer"})
	createSession(t, srv, cookie, "delete-me")
	stored := ctrl.CurrentSession()
	require.Equal(t, "delete-me-"+agent, stored)
	_, err := ctrl.SendPrompt(context.Background(), "hello there", nil)
	require.NoError(t, err)

	path := sessionFilePath(srv, "admin", stored)
	require.FileExists(t, path)

	rec := sessionRequest(t, srv, cookie, http.MethodDelete, "/api/sessions/delete-me", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoFileExists(t, path, "the deleted transcript is still on disk")

	require.NotEqual(t, stored, ctrl.CurrentSession(),
		"the controller still points at the deleted session")
	require.NotEqual(t, stored, srv.lastSessionStore.Get("admin"),
		"the last-session store still points at the deleted session")

	// The next save writes the fresh session and must not resurrect the file.
	require.NoError(t, ctrl.SaveCurrentSession())
	require.NoFileExists(t, path, "a save after deleting the current session resurrected it")

	// Nor does a rebuild.
	forgetController(t, srv, cookie)
	rebuilt := sessionController(t, srv, cookie)
	require.NotEqual(t, stored, rebuilt.CurrentSession())
	require.NoFileExists(t, path)
}

// A delete issued with the base name must delete the agent-suffixed file. It
// used to target a nonexistent file, swallow ErrNotExist and answer ok while
// the session survived.
func TestSessionDeleteByBaseNameRemovesSuffixedFile(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	ctrl.SetProvider(&streamingMockProvider{content: "answer"})
	createSession(t, srv, cookie, "keeper")
	keeperStored := ctrl.CurrentSession()
	_, err := ctrl.SendPrompt(context.Background(), "keeper chat", nil)
	require.NoError(t, err)

	createSession(t, srv, cookie, "victim")
	victimStored := ctrl.CurrentSession()
	require.Equal(t, "victim-"+agent, victimStored)
	_, err = ctrl.SendPrompt(context.Background(), "victim chat", nil)
	require.NoError(t, err)

	// Back to "keeper" so the delete targets a NON-current session.
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/keeper/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, keeperStored, ctrl.CurrentSession())

	victimPath := sessionFilePath(srv, "admin", victimStored)
	require.FileExists(t, victimPath)

	rec = sessionRequest(t, srv, cookie, http.MethodDelete, "/api/sessions/victim", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoFileExists(t, victimPath,
		"deleting by base name left the suffixed session file behind")
	require.FileExists(t, sessionFilePath(srv, "admin", keeperStored),
		"deleting another session removed the wrong transcript")
}

// Renaming onto an existing session must be refused with 409 and leave both
// transcripts intact.
func TestSessionRenameOntoExistingReturns409(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	ctrl.SetProvider(&streamingMockProvider{content: "answer"})
	createSession(t, srv, cookie, "rename-src")
	srcStored := ctrl.CurrentSession()
	_, err := ctrl.SendPrompt(context.Background(), "source chat", nil)
	require.NoError(t, err)

	createSession(t, srv, cookie, "rename-dst")
	dstStored := ctrl.CurrentSession()
	_, err = ctrl.SendPrompt(context.Background(), "target chat", nil)
	require.NoError(t, err)

	// Rename the current session onto the existing one.
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/rename-src/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/rename-src/rename",
		map[string]string{"new_name": "rename-dst"})
	require.Equal(t, http.StatusConflict, rec.Code,
		"renaming onto an existing session must be 409, got %s", rec.Body.String())
	require.Contains(t, rec.Body.String(), "already exists")

	require.FileExists(t, sessionFilePath(srv, "admin", srcStored), "source transcript lost")
	require.FileExists(t, sessionFilePath(srv, "admin", dstStored), "target transcript overwritten")
	require.Equal(t, "rename-src-"+agent, ctrl.CurrentSession(),
		"a refused rename moved the active session")
}

// An invalid new name must be a 400 and must not touch the default
// "mobile-<agent>" session that the silent fallback resolved to.
func TestSessionRenameRejectsInvalidName(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	ctrl.SetProvider(&streamingMockProvider{content: "answer"})
	createSession(t, srv, cookie, "good-src")
	srcStored := ctrl.CurrentSession()
	_, err := ctrl.SendPrompt(context.Background(), "keep me", nil)
	require.NoError(t, err)

	defaultPath := sessionFilePath(srv, "admin", "mobile-"+agent)

	for _, bad := range []string{"../evil", ".hidden", "bad/name", "trailing ", strings.Repeat("x", 101)} {
		rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/good-src/rename",
			map[string]string{"new_name": bad})
		require.Equal(t, http.StatusBadRequest, rec.Code,
			"renaming to %q must be 400, got %s", bad, rec.Body.String())
		require.Contains(t, rec.Body.String(), "session name")
		require.NoFileExists(t, defaultPath,
			"renaming to %q overwrote the default session", bad)
	}

	// An empty new name is a client error too, not a fallback rename.
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/good-src/rename",
		map[string]string{"new_name": ""})
	require.Equal(t, http.StatusBadRequest, rec.Code)

	require.Equal(t, srcStored, ctrl.CurrentSession())
	require.FileExists(t, sessionFilePath(srv, "admin", srcStored))
	require.NoFileExists(t, defaultPath)
}

// Create, switch and move must reject invalid names with 400 instead of
// letting them reach the controller.
func TestSessionHandlersRejectInvalidNames(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	cases := []struct {
		what    string
		method  string
		path    string
		payload interface{}
	}{
		{"create dot name", http.MethodPost, "/api/sessions", map[string]string{"name": ".hidden"}},
		{"create path name", http.MethodPost, "/api/sessions", map[string]string{"name": "bad/name"}},
		{"switch dot name", http.MethodPost, "/api/sessions/.hidden/switch", nil},
		{"switch path name", http.MethodPost, "/api/sessions/bad%2Fname/switch", nil},
		{"move dot name", http.MethodPost, "/api/sessions/.hidden/move", map[string]string{"folder": "f"}},
	}
	for _, tc := range cases {
		rec := sessionRequest(t, srv, cookie, tc.method, tc.path, tc.payload)
		require.Equal(t, http.StatusBadRequest, rec.Code,
			"%s must be 400, got %s", tc.what, rec.Body.String())
	}
}

// The switch handler must use the path name: the body is not a second source
// of truth.
func TestSessionSwitchUsesPathValue(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/path-name/switch",
		map[string]string{"name": "body-name"})
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, "path-name-"+agent, ctrl.CurrentSession(),
		"the switch used the body name instead of the path name")
	require.Equal(t, "path-name-"+agent, srv.lastSessionStore.Get("admin"))

	// A switch with only the path (no body) works too.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/path-only/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "path-only-"+agent, ctrl.CurrentSession())
}

// Every last-session write stores the stored (agent-suffixed) form, so the
// rebuild and rename matchers never have to guess between two spellings.
func TestLastSessionStoreRecordsStoredName(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	// create
	createSession(t, srv, cookie, "store-create")
	require.Equal(t, "store-create-"+agent, srv.lastSessionStore.Get("admin"))

	// switch
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/store-switch/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "store-switch-"+agent, srv.lastSessionStore.Get("admin"))

	// chat send
	ctrl.SetProvider(&streamingMockProvider{content: "ok"})
	rec = postChatSend(t, srv, cookie, "hi")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, ctrl.CurrentSession(), srv.lastSessionStore.Get("admin"))
	assert.True(t, strings.HasSuffix(srv.lastSessionStore.Get("admin"), "-"+agent))

	// rename of the remembered session keeps the suffixed form
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/store-switch/rename",
		map[string]string{"new_name": "store-renamed"})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "store-renamed-"+agent, srv.lastSessionStore.Get("admin"))
}

// Session mutations that are refused mid-send are a 409, not a 500.
func TestSessionMutationsDuringSendReturn409(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)

	createSession(t, srv, cookie, "streaming")
	stored := ctrl.CurrentSession()

	prov := newBlockingProvider()
	ctrl.SetProvider(prov)

	done := make(chan error, 1)
	go func() {
		_, err := ctrl.SendPrompt(context.Background(), "slow question", nil)
		done <- err
	}()
	select {
	case <-prov.reached:
	case <-time.After(10 * time.Second):
		t.Fatal("send never reached the provider")
	}

	for _, tc := range []struct {
		what   string
		method string
		path   string
	}{
		{"clear", http.MethodPost, "/api/chat/clear"},
		{"delete current", http.MethodDelete, "/api/sessions/streaming"},
		{"switch", http.MethodPost, "/api/sessions/elsewhere/switch"},
	} {
		rec := sessionRequest(t, srv, cookie, tc.method, tc.path, nil)
		require.Equal(t, http.StatusConflict, rec.Code,
			"%s during a send must be 409, got %s", tc.what, rec.Body.String())
		require.Contains(t, rec.Body.String(), "still streaming")
	}
	require.Equal(t, stored, ctrl.CurrentSession(), "a refused mutation moved the session")

	close(prov.release)
	require.NoError(t, <-done)

	// Once the turn is finished the same mutations succeed again.
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/elsewhere/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code)
}

// ── Transcript hygiene (ding-3739bb9e) ───────────────────────────────────
//
// The chat view is user-facing: system prompts (agent prompt, ZOP.md, tools
// notice) and tool traffic must never reach it, and a tool round must arrive
// as its own SSE event instead of being streamed into the assistant text.

func TestChatMessagesReturnsOnlyConversationRoles(t *testing.T) {
	srv := newTestServer(t)

	// Give the agent a system prompt BEFORE the per-user controller is built,
	// so the live transcript really carries a system prefix (the default
	// config has none and tools are off).
	require.NoError(t, config.UpdateRaw(srv.configPath, func(raw config.RawConfig) error {
		agents := raw.EnsureSection("agents")
		acfg, ok := agents["default"].(map[string]interface{})
		if !ok {
			acfg = make(map[string]interface{})
		}
		acfg["system_prompt"] = "PRIVATE INSTRUCTIONS"
		agents["default"] = acfg
		return nil
	}))

	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	stored := ctrl.CurrentSession()

	require.NoError(t, os.MkdirAll(userSessionDir(srv, "admin"), 0700))
	legacy := `{"role":"system","content":"PRIVATE INSTRUCTIONS"}` + "\n" +
		`{"role":"user","content":"hello"}` + "\n" +
		`{"role":"assistant","content":"hi"}` + "\n" +
		`{"role":"tool","content":"tool output","tool_id":"call_1"}` + "\n"
	require.NoError(t, os.WriteFile(sessionFilePath(srv, "admin", stored), []byte(legacy), 0600))
	require.NoError(t, ctrl.SwitchSession(stored))

	// The in-memory transcript carries the system prefix and the tool traffic,
	// so the handler filter — not just the file — has to keep them out of the
	// view.
	var sawSystem, sawTool bool
	for _, m := range ctrl.Messages() {
		switch m.Role {
		case "system":
			sawSystem = true
		case "tool":
			sawTool = true
		}
	}
	require.True(t, sawSystem, "test setup: transcript has no system prefix")
	require.True(t, sawTool, "test setup: transcript has no tool message")

	rec := sessionRequest(t, srv, cookie, http.MethodGet, "/api/chat/messages", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp struct {
		Messages []provider.Message `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Messages)
	for _, m := range resp.Messages {
		assert.Contains(t, []string{"user", "assistant"}, m.Role,
			"role %q must never be shown in the chat view", m.Role)
		assert.NotContains(t, m.Content, "PRIVATE INSTRUCTIONS")
		assert.NotContains(t, m.Content, "tool output")
	}
}

// toolRoundMockProvider asks for one (unknown) tool, then answers.
type toolRoundMockProvider struct {
	calls int
}

func (m *toolRoundMockProvider) Complete(ctx context.Context, req provider.CompletionRequest) (provider.CompletionResponse, error) {
	m.calls++
	if m.calls == 1 {
		return provider.CompletionResponse{
			ToolCalls: []provider.ToolCall{{ID: "call_1", Name: "fake_tool", Arguments: `{}`}},
		}, nil
	}
	if req.Stream && req.StreamFunc != nil {
		req.StreamFunc("final answer")
	}
	return provider.CompletionResponse{Content: "final answer"}, nil
}

func (m *toolRoundMockProvider) Name() string { return "toolround" }

func (m *toolRoundMockProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}

func TestChatSendToolRoundEmitsStatusEvent(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	ctrl.SetProvider(&toolRoundMockProvider{})

	rec := postChatSend(t, srv, cookie, "use a tool")
	require.Equal(t, http.StatusOK, rec.Code)

	events := parseSSE(t, rec.Body.String())

	var chunks []string
	statuses := 0
	sawDone := false
	for _, ev := range events {
		switch ev.name {
		case "chunk":
			chunks = append(chunks, ev.data)
		case "status":
			statuses++
			assert.NotEmpty(t, ev.data, "status events must carry a message")
		case "done":
			sawDone = true
		case "error":
			t.Fatalf("unexpected error event: %s", ev.data)
		default:
			t.Fatalf("unknown SSE event name %q", ev.name)
		}
	}

	assert.Equal(t, 1, statuses, "a tool round must produce exactly one status event")
	assert.True(t, sawDone, "stream must end with a done event")

	streamed := strings.Join(chunks, "")
	assert.Equal(t, "final answer", streamed,
		"the streamed assistant text must be the reply only")
	assert.NotContains(t, streamed, "[tool calling...]",
		"the tool-round marker must not be streamed as assistant text")

	stored := ctrl.CurrentSession()
	raw, err := os.ReadFile(sessionFilePath(srv, "admin", stored))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "[tool calling...]",
		"the tool-round marker was persisted into the session file")
	assert.NotContains(t, string(raw), `"role":"system"`,
		"the session file persisted a system-role message")
}
