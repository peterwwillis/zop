package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/peterwwillis/zop/internal/provider"
)

// modelsCacheTTL bounds how long a cached model list is trusted. A stale list
// only affects regex-style model resolution; a literal model id always wins
// over the cache, so an expired entry can never select the wrong model.
const modelsCacheTTL = 24 * time.Hour

// modelsCacheEntry is the on-disk shape of one provider's model list.
type modelsCacheEntry struct {
	FetchedAt time.Time `json:"fetched_at"`
	IDs       []string  `json:"ids"`
}

// listModelIDs returns the provider's model IDs, backed by a 24h on-disk
// cache. Every CLI invocation used to make a ListModels network round trip,
// which made even `zop chat show` pay a remote call. The cache lives under
// the user cache dir; on any cache or network failure the list is simply
// empty, exactly like the old error path (ding-fc914732).
func listModelIDs(ctx context.Context, prov provider.Provider, providerName string) []string {
	path := modelsCachePath(providerName)
	if path != "" {
		if ids, ok := readModelsCache(path); ok {
			return ids
		}
	}

	models, err := prov.ListModels(ctx)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}

	if path != "" {
		if err := writeModelsCache(path, ids); err != nil {
			fmt.Fprintf(os.Stderr, "[zop] warning: caching model list: %v\n", err)
		}
	}
	return ids
}

// modelsCachePath returns the cache file for a provider, or "" when the user
// cache directory is unavailable (the caller then skips caching entirely).
func modelsCachePath(providerName string) string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "zop", "models", providerName+".json")
}

// readModelsCache returns the cached IDs when the file decodes and is younger
// than the TTL. Any problem (missing, corrupt, expired) is a miss.
func readModelsCache(path string) ([]string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entry modelsCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false
	}
	if time.Since(entry.FetchedAt) > modelsCacheTTL || len(entry.IDs) == 0 {
		return nil, false
	}
	return entry.IDs, true
}

// writeModelsCache persists the list; a failure is non-fatal by contract.
func writeModelsCache(path string, ids []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(modelsCacheEntry{FetchedAt: time.Now(), IDs: ids})
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
