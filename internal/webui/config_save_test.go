package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression: the settings Save endpoint used to write whatever the browser
// posted without validating, producing a config.toml whose agents referenced
// providers that had just been deleted. Every later request then failed with
// "creating controller: invalid config ..." until the file was repaired by
// hand.
func TestHandleConfigSaveRejectsInvalidConfig(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	before, err := os.ReadFile(srv.configPath)
	require.NoError(t, err)

	// Delete the provider an agent still references.
	payload := map[string]interface{}{
		"agents": map[string]interface{}{
			"default": map[string]interface{}{"provider": "openai", "model": "gpt4o"},
			"ollama":  map[string]interface{}{"provider": "ollama", "model": "llama3"},
		},
		"providers": map[string]interface{}{
			"ollama": map[string]interface{}{"engine": "openai"},
		},
	}
	body, _ := json.Marshal(payload)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var resp map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Contains(t, resp["error"], `references undefined provider`)

	// The on-disk config must be untouched (still valid).
	data, err := os.ReadFile(srv.configPath)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(data), "invalid config must not be written to disk")
}

// Saving must not require a working controller: when the config on disk is
// already broken, Settings is the only way to fix it from the web UI.
func TestHandleConfigSaveWorksWithBrokenConfig(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	broken := "[agents.default]\nprovider = \"ghost\"\nmodel = \"x\"\n\n[providers.ollama]\nengine = \"openai\"\n"
	require.NoError(t, os.WriteFile(srv.configPath, []byte(broken), 0o600))

	good := map[string]interface{}{
		"agents": map[string]interface{}{
			"ollama": map[string]interface{}{"provider": "ollama", "model": "llama3"},
		},
		"providers": map[string]interface{}{
			"ollama": map[string]interface{}{"engine": "openai", "base_url": "http://localhost:11434/v1"},
		},
	}
	body, _ := json.Marshal(good)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	fixed, err := os.ReadFile(srv.configPath)
	require.NoError(t, err)
	assert.NotContains(t, string(fixed), "ghost")
}

func TestHandleConfigFullWorksWithBrokenConfig(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	broken := "[agents.default]\nprovider = \"ghost\"\n\n[providers.ollama]\nengine = \"openai\"\n"
	require.NoError(t, os.WriteFile(srv.configPath, []byte(broken), 0o600))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config/full", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	agents, ok := resp["agents"].(map[string]interface{})
	require.True(t, ok)
	assert.Contains(t, agents, "default", "raw file contents must round-trip so the user can repair them")
}
