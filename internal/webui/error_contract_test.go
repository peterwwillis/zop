package webui

// Regression tests for ding-163c8db8: the API had several error contracts.
// Every 4xx/5xx must be application/json carrying {"error": msg}; a provider
// failure is a real status code (502) everywhere; an over-cap save is 413; an
// empty list is [] not null; and a 500 never echoes internal error text.
//
// Also covers ding-6da3ccf2: /api/config must report the current model's
// config KEY, because the selector lists keys while the controller tracks the
// resolved model ID.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestServerWithConfig builds a server whose config file is configTOML.
// TTS is made inert (see disableTTSDownloads) so no test here reaches the
// network for a voice model.
func newTestServerWithConfig(t *testing.T, configTOML string) *Server {
	t.Helper()
	disableTTSDownloads(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	configPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte(configTOML), 0600))

	ctrl, err := zopapp.NewController(configPath, "test", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })

	srv, err := NewServer(":0", ctrl, nil)
	require.NoError(t, err)

	// Isolate every store: the defaults are shared program-wide and would make
	// the empty-list assertions depend on test order.
	userStore, err := NewUserStore(filepath.Join(t.TempDir(), "users.json"))
	require.NoError(t, err)
	srv.userStore = userStore
	folderStore, err := newFolderStore(filepath.Join(t.TempDir(), "folders.json"))
	require.NoError(t, err)
	srv.folderStore = folderStore
	return srv
}

// getAPI performs an authenticated GET and returns the recorder.
func getAPI(t *testing.T, srv *Server, cookie *http.Cookie, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	srv.ServeHTTP(rec, req)
	return rec
}

// decodeError asserts the recorder carries the JSON error envelope and
// returns the message.
func decodeError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"),
		"error responses must be JSON, body: %s", rec.Body.String())
	var resp map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp), "body: %s", rec.Body.String())
	msg, ok := resp["error"]
	require.True(t, ok, "body must carry the {error} envelope: %s", rec.Body.String())
	return msg
}

// ── (a) writeError sets Content-Type BEFORE WriteHeader ────────────────

func TestWriteErrorJSONContentTypeAndStatus(t *testing.T) {
	cases := []struct {
		status int
		msg    string
	}{
		{http.StatusBadRequest, "bad request"},
		{http.StatusUnauthorized, "unauthorized"},
		{http.StatusMethodNotAllowed, "method not allowed"},
		{http.StatusRequestEntityTooLarge, "request body too large"},
		{http.StatusTooManyRequests, "too many failed logins; try again later"},
		{http.StatusInternalServerError, "internal error"},
		{http.StatusBadGateway, "provider failed"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		writeError(rec, tc.status, tc.msg)
		assert.Equal(t, tc.status, rec.Code, "status for %q", tc.msg)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"),
			"status %d shipped as %q", tc.status, rec.Header().Get("Content-Type"))
		var resp map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, tc.msg, resp["error"])
	}
}

// The method-not-allowed paths used http.Error (text/plain); they must speak
// JSON like every other error.
func TestMethodNotAllowedIsJSON(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	cases := []struct {
		method string
		path   string
		auth   bool
	}{
		{http.MethodPost, "/api/health", false},
		{http.MethodGet, "/api/login", false},
		{http.MethodGet, "/api/password", true},
		{http.MethodPost, "/api/models", true},
		{http.MethodPost, "/api/config", true},
		{http.MethodGet, "/api/config/save", true},
		{http.MethodPut, "/api/sessions", true},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.auth {
			req.AddCookie(cookie)
		}
		srv.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "%s %s", tc.method, tc.path)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"), "%s %s", tc.method, tc.path)
	}
}

// ── (b) one contract for provider failures: 502 everywhere ─────────────

// failingModelsProvider fails ListModels, which is what a provider without a
// key, network, or a running daemon does.
type failingModelsProvider struct{ err error }

func (p *failingModelsProvider) Name() string { return "failing" }
func (p *failingModelsProvider) Complete(ctx context.Context, _ provider.CompletionRequest) (provider.CompletionResponse, error) {
	return provider.CompletionResponse{}, p.err
}
func (p *failingModelsProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return nil, p.err
}

func TestModelsFailureReturns502JSON(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := controllerForCookie(t, srv, cookie)
	ctrl.SetProvider(&failingModelsProvider{err: errors.New("provider refused: no api key")})

	rec := getAPI(t, srv, cookie, "/api/models")
	require.Equal(t, http.StatusBadGateway, rec.Code,
		"a provider failure must be 502, not 200 with an error field: %s", rec.Body.String())

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.NotContains(t, resp, "models", "a failed list must not pretend to carry a model list")
	assert.Contains(t, resp, "error")
	assert.Contains(t, resp["error"], "provider refused")
}

// A provider failure must not be reported as 200 with an error field, and the
// same call must not start answering 200 on a later attempt.
func TestModelsFailureStays502(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := controllerForCookie(t, srv, cookie)
	ctrl.SetProvider(&failingModelsProvider{err: errors.New("upstream down")})

	for attempt := 1; attempt <= 2; attempt++ {
		rec := getAPI(t, srv, cookie, "/api/models")
		require.Equal(t, http.StatusBadGateway, rec.Code, "attempt %d: %s", attempt, rec.Body.String())
		assert.Contains(t, decodeError(t, rec), "upstream down")
	}
}

// ── (c) over-cap config save is 413 ────────────────────────────────────

func TestConfigSaveOverCapReturns413(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	before, err := os.ReadFile(srv.configPath)
	require.NoError(t, err)

	// A syntactically valid body larger than the config-save cap.
	body := []byte(`{"mcp_servers":{"big":{"command":"echo ` +
		strings.Repeat("x", int(maxConfigSaveBodyBytes)+1) + `"}}}`)
	require.Greater(t, len(body), int(maxConfigSaveBodyBytes))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code,
		"over-cap save must be 413, body: %s", rec.Body.String())
	assert.Equal(t, "request body too large", decodeError(t, rec))

	after, err := os.ReadFile(srv.configPath)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "a rejected save must not touch the config")
}

// A malformed (but small) body stays a 400 with the same JSON envelope.
func TestConfigSaveInvalidJSONReturns400JSON(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", strings.NewReader("not json"))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "invalid JSON", decodeError(t, rec))
}

// ── (d) empty lists are [], never null ─────────────────────────────────

// minimalConfigTOML is a valid config with a single agent, provider and model.
// Tests that only need a working controller use it so the helper's isolated
// stores apply (the shipped default config's folder store is shared, which made
// "is the list empty?" depend on which tests ran first).
const minimalConfigTOML = `
[agents.default]
provider = "openai"
model = "gpt-4o-mini"

[providers.openai]
engine = "openai"
`

func TestSessionListEmptyIsArrays(t *testing.T) {
	srv := newTestServerWithConfig(t, minimalConfigTOML)
	cookie := login(t, srv)

	rec := getAPI(t, srv, cookie, "/api/sessions")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	raw := rec.Body.String()
	assert.NotContains(t, raw, "null", "empty lists must marshal as [], got: %s", raw)

	var resp struct {
		Sessions []string `json:"sessions"`
		Folders  []struct {
			Name     string   `json:"name"`
			Sessions []string `json:"sessions"`
		} `json:"folders"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.NotNil(t, resp.Sessions, "sessions must be [] when empty")
	assert.NotNil(t, resp.Folders, "folders must be [] when empty")
	assert.Empty(t, resp.Sessions)
	assert.Empty(t, resp.Folders)
}

// ── (e) 500 bodies never echo internal error text ──────────────────────

// internalErrRequest builds a request for the direct-call error tests.
func internalErrRequest(t *testing.T) *http.Request {
	t.Helper()
	return httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
}

func TestWriteUserErrHidesInternalError(t *testing.T) {
	const secret = "/home/alice/.config/zop/config.toml: permission denied"
	rec := httptest.NewRecorder()
	writeUserErr(rec, internalErrRequest(t), fmt.Errorf("list sessions: %w", errors.New(secret)))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.Equal(t, "internal error", decodeError(t, rec))
	assert.NotContains(t, rec.Body.String(), "permission denied")
	assert.NotContains(t, rec.Body.String(), "/home/alice", "the body must not leak paths")
}

// writeSessionErr's default branch (unknown controller error) is the other
// place that used to echo err.Error() with a 500.
func TestWriteSessionErrHidesInternalError(t *testing.T) {
	const secret = "disk full: /var/lib/zop/sessions/x.json"
	rec := httptest.NewRecorder()
	writeSessionErr(rec, errors.New(secret))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "internal error", decodeError(t, rec))
	assert.NotContains(t, rec.Body.String(), "disk full")
}

// writeInternalError must still be a JSON 500 for the direct call sites.
func TestWriteInternalErrorIsGenericJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	writeInternalError(rec, "save config", errors.New("open /etc/zop/config.toml: read-only file system"))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "internal error", decodeError(t, rec))
	assert.NotContains(t, rec.Body.String(), "read-only file system")
}

// ── ding-6da3ccf2: current model KEY, not resolved model ID ────────────

const keyedConfigTOML = `
[agents.default]
provider = "openai"
model = "fast"

[providers.openai]
engine = "openai"

[models.fast]
model_id = "gpt-4o-mini"
max_tokens = 2048

[models.smart]
model_id = "gpt-4o"
max_tokens = 4096
`

func TestConfigReportsCurrentModelKey(t *testing.T) {
	srv := newTestServerWithConfig(t, keyedConfigTOML)
	cookie := login(t, srv)

	rec := getAPI(t, srv, cookie, "/api/config")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp struct {
		Models          []string `json:"models"`
		CurrentModel    string   `json:"current_model"`
		CurrentModelKey string   `json:"current_model_key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	assert.ElementsMatch(t, []string{"fast", "smart"}, resp.Models)
	assert.Contains(t, resp.Models, resp.CurrentModelKey,
		"the reported key must be one of the listed options, or the selector cannot select it")
	assert.Equal(t, "fast", resp.CurrentModelKey)
	assert.Equal(t, "gpt-4o-mini", resp.CurrentModel)
	assert.NotEqual(t, resp.CurrentModel, resp.CurrentModelKey,
		"this config only exercises the bug when key and model_id differ")
}

// Without a [models] entry the name IS the ID; the key must fall back to it.
func TestConfigReportsCurrentModelKeyFallback(t *testing.T) {
	srv := newTestServerWithConfig(t, minimalConfigTOML)
	cookie := login(t, srv)

	rec := getAPI(t, srv, cookie, "/api/config")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp struct {
		Models          []string `json:"models"`
		CurrentModel    string   `json:"current_model"`
		CurrentModelKey string   `json:"current_model_key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "gpt-4o-mini", resp.CurrentModel)
	assert.Equal(t, "gpt-4o-mini", resp.CurrentModelKey)
}
