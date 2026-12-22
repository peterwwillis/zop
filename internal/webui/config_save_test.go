package webui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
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

// ── Agent stream / tool_policy round-trip (ding-7e36f05c) ─────────────

// seedConfigWithStreamAndPolicy writes a config.toml whose default agent sets
// stream = true and a per-agent tool_policy, then returns a logged-in server
// for it.
func seedConfigWithStreamAndPolicy(t *testing.T) (*Server, *http.Cookie) {
	t.Helper()
	srv := newTestServer(t)

	seed := `[agents.default]
provider = "openai"
model = "gpt4o"
stream = true

[agents.default.tool_policy]
allow_tags = ["readonly"]

[[agents.default.tool_policy.allow_list]]
tool = "fs_read"
exact = ["main.go"]

[[agents.default.tool_policy.allow_list]]
tool = "shell"
regex_array = ["^git ", "^ls"]

[providers.openai]
engine = "openai"
`
	require.NoError(t, os.WriteFile(srv.configPath, []byte(seed), 0o600))
	return srv, login(t, srv)
}

// Regression (ding-7e36f05c): the settings editor's payload is built from
// /api/config/full, which used to omit agent stream and tool_policy. Saving
// therefore erased both from config.toml even though the browser posted the
// exact JSON it had just been served.
func TestHandleConfigSavePreservesAgentStreamAndToolPolicy(t *testing.T) {
	srv, cookie := seedConfigWithStreamAndPolicy(t)

	// GET the editor payload and post exactly what the browser would post.
	getRec := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/config/full", nil)
	getReq.AddCookie(cookie)
	srv.ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)

	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal(getRec.Body.Bytes(), &payload))

	agents, ok := payload["agents"].(map[string]interface{})
	require.True(t, ok, "agents section missing from /api/config/full")
	defaultAgent, ok := agents["default"].(map[string]interface{})
	require.True(t, ok, "default agent missing from /api/config/full")
	assert.Equal(t, true, defaultAgent["stream"], "stream must be served by /api/config/full")
	assert.Contains(t, defaultAgent, "tool_policy",
		"per-agent tool_policy must be served by /api/config/full")

	body, err := json.Marshal(payload)
	require.NoError(t, err)
	saveRec := httptest.NewRecorder()
	saveReq := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	saveReq.AddCookie(cookie)
	srv.ServeHTTP(saveRec, saveReq)
	require.Equal(t, http.StatusOK, saveRec.Code, "save failed: %s", saveRec.Body.String())

	cfg, err := config.Load(srv.configPath)
	require.NoError(t, err)
	agent, ok := cfg.Agents["default"]
	require.True(t, ok, "default agent vanished from config after save")
	require.NotNil(t, agent.Stream, "stream was erased by a settings save")
	assert.True(t, *agent.Stream, "stream must still be true after a settings save")
	require.NotNil(t, agent.ToolPolicy, "per-agent tool_policy was erased by a settings save")
	assert.Equal(t, []string{"readonly"}, agent.ToolPolicy.AllowTags)
	require.Len(t, agent.ToolPolicy.AllowList, 2)
	assert.Equal(t, "fs_read", agent.ToolPolicy.AllowList[0].Tool)
	assert.Equal(t, []string{"main.go"}, agent.ToolPolicy.AllowList[0].Exact)
	assert.Equal(t, "shell", agent.ToolPolicy.AllowList[1].Tool)
	assert.Equal(t, []string{"^git ", "^ls"}, agent.ToolPolicy.AllowList[1].RegexArray)
}

// An agent that never set stream must keep it unset: emitting stream = false
// for an unset pointer would silently disable streaming on the next save.
func TestHandleConfigSaveKeepsUnsetStreamUnset(t *testing.T) {
	srv := newTestServer(t)
	seed := "[agents.default]\nprovider = \"openai\"\nmodel = \"gpt4o\"\n\n[providers.openai]\nengine = \"openai\"\n"
	require.NoError(t, os.WriteFile(srv.configPath, []byte(seed), 0o600))
	cookie := login(t, srv)

	getRec := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/api/config/full", nil)
	getReq.AddCookie(cookie)
	srv.ServeHTTP(getRec, getReq)
	require.Equal(t, http.StatusOK, getRec.Code)

	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal(getRec.Body.Bytes(), &payload))
	agents := payload["agents"].(map[string]interface{})
	defaultAgent := agents["default"].(map[string]interface{})
	_, hasStream := defaultAgent["stream"]
	assert.False(t, hasStream, "an unset stream must not be served as false")
	_, hasPolicy := defaultAgent["tool_policy"]
	assert.False(t, hasPolicy, "an unset tool_policy must not be invented")

	body, err := json.Marshal(payload)
	require.NoError(t, err)
	saveRec := httptest.NewRecorder()
	saveReq := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	saveReq.AddCookie(cookie)
	srv.ServeHTTP(saveRec, saveReq)
	require.Equal(t, http.StatusOK, saveRec.Code, "save failed: %s", saveRec.Body.String())

	cfg, err := config.Load(srv.configPath)
	require.NoError(t, err)
	assert.Nil(t, cfg.Agents["default"].Stream, "an unset stream must stay unset (nil)")

	raw, err := config.LoadRaw(srv.configPath)
	require.NoError(t, err)
	rawAgents, ok := raw["agents"].(map[string]interface{})
	require.True(t, ok)
	rawDefault, ok := rawAgents["default"].(map[string]interface{})
	require.True(t, ok)
	_, streamWritten := rawDefault["stream"]
	assert.False(t, streamWritten, "no stream key may be written for an unset stream")
}

// A settings save changes provider settings, so cached model lists must be
// dropped; otherwise /api/providers/{name}/models serves stale results for up
// to the cache TTL.
func TestHandleConfigSaveClearsModelCache(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	srv.modelCacheMu.Lock()
	srv.modelCache["openai"] = modelCacheEntry{
		models: []provider.ModelInfo{{ID: "stale-model"}},
		time:   time.Now(),
	}
	srv.modelCacheMu.Unlock()

	payload := map[string]interface{}{
		"agents": map[string]interface{}{
			"default": map[string]interface{}{"provider": "openai", "model": "gpt4o"},
		},
		"providers": map[string]interface{}{
			"openai": map[string]interface{}{"engine": "openai", "base_url": "http://localhost:1234/v1"},
		},
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config/save", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "save failed: %s", rec.Body.String())

	srv.modelCacheMu.Lock()
	defer srv.modelCacheMu.Unlock()
	assert.Empty(t, srv.modelCache, "provider config change must invalidate cached model lists")
}
