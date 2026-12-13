package webui

import (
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
