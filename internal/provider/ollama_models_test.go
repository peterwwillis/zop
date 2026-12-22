package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ollama providers are commonly configured with the OpenAI-compatible
// base URL "http://host:11434/v1"; native /api/tags discovery must strip
// that suffix instead of requesting /v1/api/tags (which 404s and made the
// web UI report "0 models loaded").
func TestOllamaBaseURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"http://localhost:11434/v1", "http://localhost:11434"},
		{"http://localhost:11434/v1/", "http://localhost:11434"},
		{"http://localhost:11434/", "http://localhost:11434"},
		{"http://localhost:11434", "http://localhost:11434"},
		{"https://ollama.example.com/v1", "https://ollama.example.com"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, ollamaBaseURL(tc.in), "input %q", tc.in)
	}
}

func TestListModelsOllamaStripsV1Suffix(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"models": []map[string]interface{}{
				{"name": "llama3:latest", "model": "llama3:latest", "size": 123},
				{"name": "qwen2.5:1.5b", "model": "qwen2.5:1.5b", "size": 456},
			},
		})
	}))
	defer srv.Close()

	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"ollama": {Engine: "openai", BaseURL: srv.URL + "/v1"},
		},
	}
	prov, err := NewProvider("ollama", cfg)
	require.NoError(t, err)

	models, err := prov.ListModels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "/api/tags", gotPath, "must hit the native Ollama endpoint, not /v1/api/tags")
	require.Len(t, models, 2)
	assert.Equal(t, "llama3:latest", models[0].ID)
}
