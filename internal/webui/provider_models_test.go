package webui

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

	"github.com/peterwwillis/zop/internal/provider"
)

// ── ProviderModelsStore ────────────────────────────────────────────────

func TestProviderModelsStore(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "provider_models.json")

	s, err := NewProviderModelsStore(path)
	require.NoError(t, err)
	assert.Empty(t, s.Get("openai"))

	models := []provider.ModelInfo{{ID: "gpt-4o"}, {ID: "gpt-4o-mini"}}
	s.Set("openai", models)
	assert.Equal(t, models, s.Get("openai"))

	require.NoError(t, s.Save())

	// Persistence: a fresh store reads back what was saved.
	s2, err := NewProviderModelsStore(path)
	require.NoError(t, err)
	assert.Equal(t, models, s2.Get("openai"))
}

// Save without any discovery is a no-op, so a missing store file is not
// created just because the server started.
func TestProviderModelsStoreSaveWithoutChanges(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "provider_models.json")

	s, err := NewProviderModelsStore(path)
	require.NoError(t, err)
	require.NoError(t, s.Save())

	_, statErr := os.Stat(path)
	assert.True(t, os.IsNotExist(statErr), "unchanged store must not be written")
}

// A file containing literal "null" (which Marshal writes for an empty map)
// must not leave the in-memory map nil, or the first discovery panics with
// "assignment to entry in nil map" (ding-ea99091b).
func TestProviderModelsStoreNullFileDoesNotPanic(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "provider_models.json")
	require.NoError(t, os.WriteFile(path, []byte("null"), 0600))

	s, err := NewProviderModelsStore(path)
	require.NoError(t, err)
	require.NotNil(t, s.models)

	// Must not panic.
	s.Set("openai", []provider.ModelInfo{{ID: "gpt-4o"}})
	assert.Equal(t, []provider.ModelInfo{{ID: "gpt-4o"}}, s.Get("openai"))

	// The rewritten file is valid JSON again and round-trips.
	require.NoError(t, s.Save())
	s2, err := NewProviderModelsStore(path)
	require.NoError(t, err)
	assert.Equal(t, []provider.ModelInfo{{ID: "gpt-4o"}}, s2.Get("openai"))
}

// A corrupt store is reported instead of being swallowed: the caller decides
// whether to fail (NewServer does) rather than panicking later on a nil map.
func TestProviderModelsStoreCorruptFileReturnsError(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "provider_models.json")
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0600))

	s, err := NewProviderModelsStore(path)
	require.Error(t, err)
	assert.Nil(t, s)
	assert.Contains(t, err.Error(), "parsing provider models store")
}

// All returns a provider-keyed snapshot used by /api/config/full, and copies
// both the map and its slices so a caller cannot mutate the live store.
func TestProviderModelsStoreAllSnapshot(t *testing.T) {
	s, err := NewProviderModelsStore(filepath.Join(t.TempDir(), "provider_models.json"))
	require.NoError(t, err)
	assert.NotNil(t, s.All())
	assert.Empty(t, s.All())

	s.Set("provA", []provider.ModelInfo{{ID: "m1", Provider: "provA"}})
	s.Set("provB", []provider.ModelInfo{{ID: "m2", Provider: "provB"}})

	all := s.All()
	assert.Equal(t, map[string][]provider.ModelInfo{
		"provA": {{ID: "m1", Provider: "provA"}},
		"provB": {{ID: "m2", Provider: "provB"}},
	}, all)

	all["provA"][0].ID = "changed"
	all["provC"] = []provider.ModelInfo{{ID: "m3"}}
	assert.Equal(t, "m1", s.Get("provA")[0].ID, "snapshot slices must be copies")
	assert.NotContains(t, s.All(), "provC", "snapshot map must be a copy")
}

// Load models stores the discovered models and every UI-facing view reads the
// same persisted list: the Settings payload (/api/config/full provider_models)
// and the model picker endpoint (/api/providers/{name}/models).
func TestLoadModelsPersistsAndShowsInSettings(t *testing.T) {
	llm := fakeModelsEndpoint(t, "detected-model-a", "detected-model-b")
	cfgTOML := fmt.Sprintf(`
[agents.default]
provider = "mock"
model = "detected-model-a"

[providers.mock]
engine = "openai"
base_url = "%s"

[models.detected-model-a]
model_id = "detected-model-a"
`, llm.URL)

	srv := newTestServerWithConfig(t, cfgTOML)
	storePath := filepath.Join(t.TempDir(), "provider_models.json")
	store, err := NewProviderModelsStore(storePath)
	require.NoError(t, err)
	srv.providerModelsStore = store
	cookie := login(t, srv)

	// Click "Load models": POST /api/providers/mock/models.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/providers/mock/models", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var discovered struct {
		Models     []provider.ModelInfo `json:"models"`
		Discovered int                  `json:"discovered"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &discovered))
	require.Equal(t, 2, discovered.Discovered)
	ids := make([]string, 0, len(discovered.Models))
	for _, m := range discovered.Models {
		assert.Equal(t, "mock", m.Provider, "detected model must carry its provider mapping")
		ids = append(ids, m.ID)
	}
	assert.Equal(t, []string{"detected-model-a", "detected-model-b"}, ids)

	// The list is persisted to disk and reloads unchanged in a fresh store.
	assert.Equal(t, discovered.Models, store.Get("mock"))
	reopened, err := NewProviderModelsStore(storePath)
	require.NoError(t, err)
	require.Equal(t, discovered.Models, reopened.Get("mock"))

	// /api/config/full carries the persisted provider_models map that Settings
	// renders nested under the provider.
	rec = getAPI(t, srv, cookie, "/api/config/full")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var full struct {
		ProviderModels map[string][]provider.ModelInfo `json:"provider_models"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &full))
	require.Contains(t, full.ProviderModels, "mock")
	assert.Equal(t, discovered.Models, full.ProviderModels["mock"])

	// The model-selection endpoint returns the same stored list.
	rec = getAPI(t, srv, cookie, "/api/providers/mock/models")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list struct {
		Models []provider.ModelInfo `json:"models"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Equal(t, discovered.Models, list.Models)
}
