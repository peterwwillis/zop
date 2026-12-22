package webui

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/provider"
)

// /api/config/full serves a combined all_models list for the Models page:
// every manually configured [models.*] entry plus every model in the
// persisted provider model store, each with provider mapping and metadata.
func TestConfigFullAllModelsManualAndDetected(t *testing.T) {
	cfgTOML := `
[agents.default]
provider = "mock"
model = "manual"

[providers.mock]
engine = "openai"

[providers.other]
engine = "openai"

[models.manual]
model_id = "manual-model"
max_tokens = 2048
temperature = 0.5
top_p = 0.75
top_k = 40
repeat_penalty = 1.1
match_mode = "glob"
provider = "mock"

[models.shared]
model_id = "shared-model"
`
	srv := newTestServerWithConfig(t, cfgTOML)
	store, err := NewProviderModelsStore(filepath.Join(t.TempDir(), "provider_models.json"))
	require.NoError(t, err)
	store.Set("mock", []provider.ModelInfo{
		{
			ID:          "detected-model",
			Name:        "Detected Model",
			Description: "llama 3 8B Q4",
			OwnedBy:     "llamacpp",
			Created:     1700000000,
			Provider:    "mock",
		},
		{ID: "detected-model", Name: "duplicate-must-not-appear"},
	})
	// A stored entry without an explicit Provider field still maps to the
	// store key it was persisted under.
	store.Set("other", []provider.ModelInfo{{ID: "other-detected", Description: "other model"}})
	srv.providerModelsStore = store
	cookie := login(t, srv)

	rec := getAPI(t, srv, cookie, "/api/config/full")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var full struct {
		AllModels []ModelListEntry `json:"all_models"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &full))
	require.NotEmpty(t, full.AllModels)

	byKey := make(map[string]ModelListEntry, len(full.AllModels))
	for _, m := range full.AllModels {
		key := m.Source + ":" + m.ModelID
		_, exists := byKey[key]
		assert.False(t, exists, "duplicate combined entry %s", key)
		byKey[key] = m
	}

	manual, ok := byKey["manual:manual-model"]
	require.True(t, ok, "manual model missing from all_models: %+v", full.AllModels)
	assert.Equal(t, "manual", manual.Name)
	assert.Equal(t, "mock", manual.Provider)
	assert.Equal(t, []string{"mock"}, manual.Providers)
	assert.Equal(t, 2048, manual.MaxTokens)
	assert.InDelta(t, 0.5, manual.Temperature, 0.0001)
	assert.InDelta(t, 0.75, manual.TopP, 0.0001)
	assert.Equal(t, 40, manual.TopK)
	assert.InDelta(t, 1.1, manual.RepeatPenalty, 0.0001)
	assert.Equal(t, "glob", manual.MatchMode)

	// An untagged manual model is global: it maps to every configured provider.
	shared, ok := byKey["manual:shared-model"]
	require.True(t, ok, "untagged manual model missing from all_models")
	assert.Empty(t, shared.Provider)
	assert.Equal(t, []string{"mock", "other"}, shared.Providers)

	detected, ok := byKey["detected:detected-model"]
	require.True(t, ok, "detected model missing from all_models: %+v", full.AllModels)
	assert.Equal(t, "Detected Model", detected.Name)
	assert.Equal(t, "mock", detected.Provider)
	assert.Equal(t, []string{"mock"}, detected.Providers)
	assert.Equal(t, "llama 3 8B Q4", detected.Description)
	assert.Equal(t, "llamacpp", detected.OwnedBy)
	assert.Equal(t, int64(1700000000), detected.Created)

	otherDetected, ok := byKey["detected:other-detected"]
	require.True(t, ok, "stored entry without Provider field missing")
	assert.Equal(t, "other", otherDetected.Provider)
	assert.Equal(t, []string{"other"}, otherDetected.Providers)
	assert.Equal(t, "other model", otherDetected.Description)
}

// Even when the config on disk is invalid (raw fallback path), all_models
// still carries the manual entries from the raw file plus any detected store
// entries so the user can repair the config from Settings.
func TestConfigFullAllModelsRawConfigFallback(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	store, err := NewProviderModelsStore(filepath.Join(t.TempDir(), "provider_models.json"))
	require.NoError(t, err)
	store.Set("mock", []provider.ModelInfo{{ID: "detected-raw", OwnedBy: "mock-owner", Provider: "mock"}})
	srv.providerModelsStore = store

	broken := `[agents.default]
provider = "ghost"

[models.manual-raw]
model_id = "manual-raw-id"
max_tokens = 1024
`
	require.NoError(t, os.WriteFile(srv.configPath, []byte(broken), 0o600))

	rec := getAPI(t, srv, cookie, "/api/config/full")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var full struct {
		AllModels []ModelListEntry `json:"all_models"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &full))

	var sawManual, sawDetected bool
	for _, m := range full.AllModels {
		if m.Source == "manual" && m.ModelID == "manual-raw-id" {
			sawManual = true
			assert.Equal(t, 1024, m.MaxTokens)
		}
		if m.Source == "detected" && m.ModelID == "detected-raw" {
			sawDetected = true
			assert.Equal(t, "mock", m.Provider)
			assert.Equal(t, []string{"mock"}, m.Providers)
			assert.Equal(t, "mock-owner", m.OwnedBy)
		}
	}
	assert.True(t, sawManual, "raw manual model missing: %+v", full.AllModels)
	assert.True(t, sawDetected, "detected model missing on raw fallback: %+v", full.AllModels)
}
