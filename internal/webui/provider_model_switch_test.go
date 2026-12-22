package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeModelsEndpoint serves an OpenAI-compatible /models list.
func fakeModelsEndpoint(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		type mdl struct {
			ID string `json:"id"`
		}
		data := make([]mdl, len(models))
		for i, m := range models {
			data[i] = mdl{ID: m}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"object": "list", "data": data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// postSwitch sends the body the UI sends to one of the switch endpoints.
func postSwitch(t *testing.T, srv *Server, cookie *http.Cookie, path string, body map[string]string) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// readConfigState reads the selector state the UI reloads after a switch.
func readConfigState(t *testing.T, srv *Server, cookie *http.Cookie) (provider, model, key string) {
	t.Helper()
	rec := getAPI(t, srv, cookie, "/api/config")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp struct {
		CurrentProvider string `json:"current_provider"`
		CurrentModel    string `json:"current_model"`
		CurrentModelKey string `json:"current_model_key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp.CurrentProvider, resp.CurrentModel, resp.CurrentModelKey
}

// Regression (ding-51daebc7): after /api/provider/switch or /api/model/switch
// the UI reloads /api/config, which used to report the provider (and model key)
// from the controller's stale config snapshot. The selectors therefore snapped
// back to the previous provider/model until the process restarted.
func TestSwitchEndpointsReportNewProviderAndModel(t *testing.T) {
	srvA := fakeModelsEndpoint(t, "model-a")
	srvB := fakeModelsEndpoint(t, "model-b", "slow-id")

	cfgTOML := fmt.Sprintf(`
[agents.default]
provider = "provA"
model = "fast"

[providers.provA]
engine = "openai"
base_url = "%s"

[providers.provB]
engine = "openai"
base_url = "%s"

[models.fast]
model_id = "model-[ab]"
match_mode = "regex"

[models.slow]
model_id = "slow-id"
`, srvA.URL, srvB.URL)

	srv := newTestServerWithConfig(t, cfgTOML)
	cookie := login(t, srv)

	provider, model, key := readConfigState(t, srv, cookie)
	require.Equal(t, "provA", provider)
	require.Equal(t, "model-a", model)
	require.Equal(t, "fast", key)

	postSwitch(t, srv, cookie, "/api/provider/switch", map[string]string{"provider": "provB"})
	provider, model, key = readConfigState(t, srv, cookie)
	assert.Equal(t, "provB", provider, "the provider selector must show the switched provider")
	assert.Equal(t, "model-b", model, "the model must be re-resolved for the new provider")
	assert.Equal(t, "fast", key, "the model key must remain the config key")

	postSwitch(t, srv, cookie, "/api/model/switch", map[string]string{"model": "slow"})
	provider, model, key = readConfigState(t, srv, cookie)
	assert.Equal(t, "provB", provider)
	assert.Equal(t, "slow-id", model, "the model selector must show the switched model")
	assert.Equal(t, "slow", key, "the model key must follow the switch")
}
