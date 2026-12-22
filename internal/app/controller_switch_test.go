package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeModelListServer is an OpenAI-compatible /models endpoint serving exactly
// the given model IDs, so provider/model resolution can be exercised without
// touching the network.
func fakeModelListServer(t *testing.T, models ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		type mdl struct {
			ID string `json:"id"`
		}
		type list struct {
			Object string `json:"object"`
			Data   []mdl  `json:"data"`
		}
		data := make([]mdl, len(models))
		for i, m := range models {
			data[i] = mdl{ID: m}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(list{Object: "list", Data: data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// switchTestController builds a controller over two providers with different
// model lists and two model keys, so a provider or model switch is observable.
func switchTestController(t *testing.T) *Controller {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	srvA := fakeModelListServer(t, "model-a")
	srvB := fakeModelListServer(t, "model-b", "slow-id")

	configPath := filepath.Join(t.TempDir(), "config.toml")
	content := fmt.Sprintf(`
[agents.default]
provider = "provA"
model = "fast"
system_prompt = "active model is {{.Model.ModelID}}"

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
	require.NoError(t, os.WriteFile(configPath, []byte(content), 0600))

	ctrl, err := NewController(configPath, "mobile", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ctrl.Close() })
	return ctrl
}

// Regression (ding-51daebc7): SetProviderByName updated the provider client but
// left the agent's provider inside the controller's config snapshot at the old
// value. CurrentProviderName (and therefore GET /api/config) kept reporting the
// previous provider, and the next full reload snapped the switch back.
func TestSetProviderByNameUpdatesLiveProviderState(t *testing.T) {
	ctrl := switchTestController(t)

	require.Equal(t, "provA", ctrl.CurrentProviderName())
	require.Equal(t, "model-a", ctrl.CurrentModelName())
	require.Equal(t, "fast", ctrl.CurrentModelKey())

	require.NoError(t, ctrl.SetProviderByName("provB"))

	assert.Equal(t, "provB", ctrl.CurrentProviderName(),
		"the provider name must follow the switch, not report the previous provider")
	assert.Equal(t, "model-b", ctrl.CurrentModelName(),
		"the model must be re-resolved against the new provider")
	assert.Equal(t, "fast", ctrl.CurrentModelKey(),
		"the model key must stay the config key of the active model")
	assert.Equal(t, "provB", ctrl.Config().Agents["default"].Provider,
		"the in-memory config snapshot must record the new provider")
}

// Regression (ding-51daebc7): SetModel updated the resolved model but left the
// agent's model inside the config snapshot (and the resolved system prompt) at
// the previous model, so a later reload or session change reverted the switch.
func TestSetModelUpdatesLiveModelState(t *testing.T) {
	ctrl := switchTestController(t)

	require.NoError(t, ctrl.SetModel("slow"))

	assert.Equal(t, "slow", ctrl.CurrentModelKey(), "the model key must move to the selected model")
	assert.Equal(t, "slow-id", ctrl.CurrentModelName(), "the model ID must be the selected model's ID")
	assert.Equal(t, "slow", ctrl.Config().Agents["default"].Model,
		"the in-memory config snapshot must record the new model key")
}

// A system prompt template can read .Model, so switching model must re-render
// it. Otherwise the transcript keeps the previous model's prompt until the
// process restarts.
func TestSetModelRefreshesSystemPrompt(t *testing.T) {
	ctrl := switchTestController(t)

	require.NoError(t, ctrl.ResetSession())
	require.NotEmpty(t, ctrl.Messages())
	assert.Contains(t, ctrl.Messages()[0].Content, "active model is model-a")

	require.NoError(t, ctrl.SetModel("slow"))

	require.NoError(t, ctrl.ResetSession())
	require.NotEmpty(t, ctrl.Messages())
	assert.Contains(t, ctrl.Messages()[0].Content, "active model is slow-id",
		"switching model must re-render the system prompt")
}
