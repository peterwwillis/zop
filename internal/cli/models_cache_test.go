package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/provider"
)

// fakeModelsProvider serves a fixed model list and counts the calls, so the
// cache can prove it avoids the network on a warm run.
type fakeModelsProvider struct {
	calls int
	ids   []string
	fail  bool
}

func (p *fakeModelsProvider) Name() string { return "fake" }
func (p *fakeModelsProvider) Complete(ctx context.Context, _ provider.CompletionRequest) (provider.CompletionResponse, error) {
	return provider.CompletionResponse{}, nil
}
func (p *fakeModelsProvider) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	p.calls++
	if p.fail {
		return nil, os.ErrPermission
	}
	out := make([]provider.ModelInfo, 0, len(p.ids))
	for _, id := range p.ids {
		out = append(out, provider.ModelInfo{ID: id, Name: id})
	}
	return out, nil
}

func TestListModelIDsCachesAcrossInvocations(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	prov := &fakeModelsProvider{ids: []string{"model-a", "model-b"}}

	ids := listModelIDs(t.Context(), prov, "fakeprov")
	assert.Equal(t, []string{"model-a", "model-b"}, ids)
	require.Equal(t, 1, prov.calls, "first call must hit the provider")

	// Second invocation: served from the cache, no network call.
	ids = listModelIDs(t.Context(), prov, "fakeprov")
	assert.Equal(t, []string{"model-a", "model-b"}, ids)
	require.Equal(t, 1, prov.calls, "a warm cache must not call the provider again")

	// A different provider has its own cache entry.
	prov2 := &fakeModelsProvider{ids: []string{"other-model"}}
	ids = listModelIDs(t.Context(), prov2, "otherprov")
	assert.Equal(t, []string{"other-model"}, ids)
	require.Equal(t, 1, prov2.calls)
}

func TestListModelIDsCacheExpiryAndCorruption(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	prov := &fakeModelsProvider{ids: []string{"model-a"}}

	// A stale entry is a miss.
	path := modelsCachePath("fakeprov")
	require.NotEmpty(t, path)
	stale, err := os.ReadFile(writeCacheForTest(t, "fakeprov", time.Now().Add(-25*time.Hour)))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, stale, 0o600))
	ids := listModelIDs(t.Context(), prov, "fakeprov")
	assert.Equal(t, []string{"model-a"}, ids)
	require.Equal(t, 1, prov.calls, "an expired cache must refresh from the provider")

	// The refresh repopulated the cache: no further provider call.
	ids = listModelIDs(t.Context(), prov, "fakeprov")
	assert.Equal(t, []string{"model-a"}, ids)
	require.Equal(t, 1, prov.calls)

	// A corrupt entry is a miss.
	require.NoError(t, os.WriteFile(path, []byte("not json"), 0o600))
	prov2 := &fakeModelsProvider{ids: []string{"model-b"}}
	ids = listModelIDs(t.Context(), prov2, "fakeprov")
	assert.Equal(t, []string{"model-b"}, ids)

	// A provider failure with no cache yields nil, like the old error path.
	prov3 := &fakeModelsProvider{fail: true}
	ids = listModelIDs(t.Context(), prov3, "failprov")
	assert.Nil(t, ids)
}

// writeCacheForTest persists an entry via the real writer and returns the path.
func writeCacheForTest(t *testing.T, providerName string, fetchedAt time.Time) string {
	t.Helper()
	path := modelsCachePath(providerName)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	entry := modelsCacheEntry{FetchedAt: fetchedAt, IDs: []string{"stale-model"}}
	data, err := json.Marshal(entry)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}
