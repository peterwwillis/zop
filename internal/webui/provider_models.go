package webui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/peterwwillis/zop/internal/fsutil"
	"github.com/peterwwillis/zop/internal/provider"
)

// ProviderModelsStore persists models discovered from provider APIs,
// keyed by provider name.
type ProviderModelsStore struct {
	mu      sync.RWMutex
	path    string
	models  map[string][]provider.ModelInfo // provider name -> models
	changed bool
}

// NewProviderModelsStore loads or creates a provider models store. A file
// that exists but cannot be parsed is reported as an error rather than
// silently ignored: the cache is a convenience, but a nil or partial map
// would panic on the first Set (discovery).
func NewProviderModelsStore(path string) (*ProviderModelsStore, error) {
	if path == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			configDir = "."
		}
		path = filepath.Join(configDir, "zop", "provider_models.json")
	}

	s := &ProviderModelsStore{
		path:   path,
		models: make(map[string][]provider.ModelInfo),
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("reading provider models store: %w", err)
	}
	if err := json.Unmarshal(data, &s.models); err != nil {
		return nil, fmt.Errorf("parsing provider models store: %w", err)
	}
	// A file containing literal "null" unmarshals to a NIL map (and Marshal
	// itself writes "null" for an empty/nil map), which would make the next
	// Set() panic with "assignment to entry in nil map".
	if s.models == nil {
		s.models = make(map[string][]provider.ModelInfo)
	}
	return s, nil
}

// Get returns discovered models for a provider.
func (s *ProviderModelsStore) Get(provider string) []provider.ModelInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.models[provider]
}

// All returns a snapshot of every provider's discovered models, keyed by
// provider name. The map and the slices are copies, so callers (and JSON
// marshalling on another goroutine) cannot observe later Set calls.
func (s *ProviderModelsStore) All() map[string][]provider.ModelInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]provider.ModelInfo, len(s.models))
	for name, models := range s.models {
		out[name] = append([]provider.ModelInfo(nil), models...)
	}
	return out
}

// Set stores discovered models for a provider.
func (s *ProviderModelsStore) Set(provider string, models []provider.ModelInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models[provider] = models
	s.changed = true
}

// Save persists the store to disk.
func (s *ProviderModelsStore) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.changed {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return fmt.Errorf("creating provider models directory: %w", err)
	}
	data, err := json.MarshalIndent(s.models, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(s.path, data, 0600); err != nil {
		return err
	}
	s.changed = false
	return nil
}
