package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// toolsToggleConfigTOML enables tool calling: the controller derives
// toolsEnabled from a non-empty allow list, so the toggle has somewhere to move
// to (an empty allow list denies every tool call). The provider points at a
// dead local port so model listing fails fast instead of touching the network.
const toolsToggleConfigTOML = `
[agents.default]
provider = "local"
model = "llama3"

[[tool_policy.allow_list]]
tool = "run_command"
regex = "^ls\\b"

[providers.local]
engine = "openai"
base_url = "http://127.0.0.1:1/v1"
`

// postToolsToggle flips the tools toggle through the settings API.
func postToolsToggle(t *testing.T, srv *Server, cookie *http.Cookie, enabled bool) bool {
	t.Helper()
	body, err := json.Marshal(map[string]bool{"enabled": enabled})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/tools/toggle", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp struct {
		ToolsEnabled bool `json:"tools_enabled"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp.ToolsEnabled
}

// readToolsEnabled asks the settings API whether tool calling is live.
func readToolsEnabled(t *testing.T, srv *Server, cookie *http.Cookie) bool {
	t.Helper()
	rec := getAPI(t, srv, cookie, "/api/settings")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp struct {
		ToolsEnabled bool `json:"tools_enabled"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp.ToolsEnabled
}

// readConfigFull returns the settings editor payload.
func readConfigFull(t *testing.T, srv *Server, cookie *http.Cookie) map[string]interface{} {
	t.Helper()
	rec := getAPI(t, srv, cookie, "/api/config/full")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	return payload
}

// saveConfigPayload posts a settings editor payload back, which drops every
// cached controller exactly like a user pressing Save.
func saveConfigPayload(t *testing.T, srv *Server, cookie *http.Cookie, payload map[string]interface{}) {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Regression (ding-b23101f9): the settings Tools toggle was applied to the live
// controller only. It never reached config.toml, and the in-memory config
// snapshot kept the old value, so the next settings Save posted the old value
// back and every controller rebuild (save, restart, new session) silently
// flipped the toggle to the config default.
func TestToolsTogglePersistsAcrossConfigSave(t *testing.T) {
	srv := newTestServerWithConfig(t, toolsToggleConfigTOML)
	cookie := login(t, srv)

	require.True(t, readToolsEnabled(t, srv, cookie),
		"a non-empty allow list with tools not disabled must start enabled")

	// Turn tools OFF through the toggle.
	require.False(t, postToolsToggle(t, srv, cookie, false))

	cfg, err := config.Load(srv.configPath)
	require.NoError(t, err)
	assert.True(t, cfg.DisableTools,
		"toggling tools off must write disable_tools to config, or it is lost on reload")

	// The settings editor payload must agree with the live toggle. Otherwise
	// the next Save posts the stale value back and undoes the toggle.
	payload := readConfigFull(t, srv, cookie)
	assert.Equal(t, true, payload["disable_tools"],
		"the settings payload must report the toggled value")

	// A settings Save rebuilds every controller from disk.
	saveConfigPayload(t, srv, cookie, payload)
	assert.False(t, readToolsEnabled(t, srv, cookie),
		"the tools toggle must survive a config save/reload round-trip")

	// And turning tools back ON survives the same round-trip.
	require.True(t, postToolsToggle(t, srv, cookie, true))
	cfg, err = config.Load(srv.configPath)
	require.NoError(t, err)
	assert.False(t, cfg.DisableTools, "toggling tools on must clear disable_tools on disk")

	payload = readConfigFull(t, srv, cookie)
	assert.Equal(t, false, payload["disable_tools"],
		"the settings payload must report the re-enabled value")
	saveConfigPayload(t, srv, cookie, payload)
	assert.True(t, readToolsEnabled(t, srv, cookie),
		"re-enabling tools must survive a config save/reload round-trip")
}
