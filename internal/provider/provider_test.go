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

func TestNewProvider(t *testing.T) {
	t.Run("unknown engine returns error", func(t *testing.T) {
		cfg := &config.Config{
			Providers: map[string]config.ProviderConfig{
				"bad": {Engine: "unknown-engine"},
			},
		}
		_, err := NewProvider("bad", cfg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown provider engine")
	})

	t.Run("missing provider returns error", func(t *testing.T) {
		cfg := &config.Config{Providers: map[string]config.ProviderConfig{}}
		_, err := NewProvider("missing", cfg)
		require.Error(t, err)
	})

	t.Run("openai engine creates openai provider", func(t *testing.T) {
		mock := newMockServer()
		defer mock.Close()

		cfg := &config.Config{
			Providers: map[string]config.ProviderConfig{
				"openai": newMockProviderConfig("openai", mock.baseURL),
			},
		}
		prov, err := NewProvider("openai", cfg)
		require.NoError(t, err)
		assert.Equal(t, "openai", prov.Name())
	})

	t.Run("anthropic engine creates anthropic provider", func(t *testing.T) {
		mock := newMockServer()
		defer mock.Close()

		cfg := &config.Config{
			Providers: map[string]config.ProviderConfig{
				"anthropic": newMockProviderConfig("anthropic", mock.baseURL),
			},
		}
		prov, err := NewProvider("anthropic", cfg)
		require.NoError(t, err)
		assert.Equal(t, "anthropic", prov.Name())
	})

	t.Run("google engine creates google provider", func(t *testing.T) {
		mock := newMockServer()
		defer mock.Close()

		cfg := &config.Config{
			Providers: map[string]config.ProviderConfig{
				"google": newMockProviderConfig("google", mock.baseURL),
			},
		}
		prov, err := NewProvider("google", cfg)
		require.NoError(t, err)
		assert.Equal(t, "google", prov.Name())
	})

	t.Run("engine falls back to provider name", func(t *testing.T) {
		mock := newMockServer()
		defer mock.Close()

		cfg := &config.Config{
			Providers: map[string]config.ProviderConfig{
				"openrouter": newMockProviderConfig("openrouter", mock.baseURL),
			},
		}
		prov, err := NewProvider("openrouter", cfg)
		require.NoError(t, err)
		assert.Equal(t, "openrouter", prov.Name())
	})

	t.Run("engine is case and space insensitive", func(t *testing.T) {
		mock := newMockServer()
		defer mock.Close()

		cfg := &config.Config{
			Providers: map[string]config.ProviderConfig{
				"p": newMockProviderConfigWithEngine("p", " OpenAI ", mock.baseURL),
			},
		}
		prov, err := NewProvider("p", cfg)
		require.NoError(t, err)
		assert.Equal(t, "p", prov.Name())
	})
}

// TestEngineTableMatchesConfig is the drift guard: config.Validate and provider
// dispatch must accept exactly the same engine names, so the settings editor
// can never reject a config the CLI runs (or accept one it cannot build).
func TestEngineTableMatchesConfig(t *testing.T) {
	engines := config.ValidEngines()
	assert.Len(t, engineConstructors, len(engines),
		"dispatch table and config engine set must have the same size")
	for _, engine := range engines {
		_, ok := engineConstructors[engine]
		assert.True(t, ok, "engine %q is accepted by config.Validate but has no constructor", engine)
	}
	for engine := range engineConstructors {
		assert.True(t, config.IsValidEngine(engine),
			"engine %q has a constructor but config.Validate rejects it", engine)
	}
}

// TestNewProviderAcceptsEveryValidEngine builds a provider for every engine the
// config accepts, proving validation and dispatch cannot disagree.
func TestNewProviderAcceptsEveryValidEngine(t *testing.T) {
	mock := newMockServer()
	defer mock.Close()

	for _, engine := range config.ValidEngines() {
		t.Run(engine, func(t *testing.T) {
			cfg := &config.Config{
				Providers: map[string]config.ProviderConfig{
					"prov": newMockProviderConfigWithEngine("prov", engine, mock.baseURL),
				},
			}
			require.NoError(t, cfg.Validate(), "config.Validate must accept engine %q", engine)

			prov, err := NewProvider("prov", cfg)
			require.NoError(t, err, "dispatch must build engine %q", engine)
			require.NotNil(t, prov)
		})
	}
}

func TestNew(t *testing.T) {
	t.Run("creates provider for agent", func(t *testing.T) {
		mock := newMockServer()
		defer mock.Close()

		cfg := &config.Config{
			Agents: map[string]config.AgentConfig{
				"default": {Provider: "openai", Model: "gpt-4o"},
			},
			Providers: map[string]config.ProviderConfig{
				"openai": newMockProviderConfig("openai", mock.baseURL),
			},
		}
		prov, err := New("default", cfg)
		require.NoError(t, err)
		assert.Equal(t, "openai", prov.Name())
	})

	t.Run("missing agent returns error", func(t *testing.T) {
		cfg := &config.Config{Agents: map[string]config.AgentConfig{}}
		_, err := New("missing", cfg)
		require.Error(t, err)
	})

	t.Run("missing provider for agent returns error", func(t *testing.T) {
		cfg := &config.Config{
			Agents:    map[string]config.AgentConfig{"default": {Provider: "missing"}},
			Providers: map[string]config.ProviderConfig{},
		}
		_, err := New("default", cfg)
		require.Error(t, err)
	})
}

// azureRecordingServer records what an Azure OpenAI request actually looks
// like and answers with a minimal chat completion.
type azureRecordingServer struct {
	path      string
	apiVer    string
	apiKey    string
	bodyModel string
}

func newAzureRecordingServer(t *testing.T) (*azureRecordingServer, string) {
	t.Helper()
	rec := &azureRecordingServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.path = r.URL.Path
		rec.apiVer = r.URL.Query().Get("api-version")
		rec.apiKey = r.Header.Get("api-key")
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rec.bodyModel = body.Model

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	return rec, srv.URL
}

// TestNewProviderAzureUsesDeploymentURL is the ticket regression: engine
// "azure" used to be routed to the plain OpenAI-compatible client, which
// ignores deployment paths and the api-version query, so every Azure request
// 401/404'd.
func TestNewProviderAzureUsesDeploymentURL(t *testing.T) {
	rec, baseURL := newAzureRecordingServer(t)
	t.Setenv("ZOP_TEST_AZURE_KEY", "azure-secret")

	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"az": {
				Engine:     config.EngineAzure,
				BaseURL:    baseURL + "/v1/",
				APIVersion: "2024-06-01",
				APIKeyEnv:  "ZOP_TEST_AZURE_KEY",
			},
		},
	}
	require.NoError(t, cfg.Validate())
	prov, err := NewProvider("az", cfg)
	require.NoError(t, err)

	resp, err := prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Model:    config.ModelConfig{ModelID: "my-deployment", MaxTokens: 16},
	})
	require.NoError(t, err)
	assert.Equal(t, "ok", resp.Content)

	assert.Equal(t, "/openai/deployments/my-deployment/chat/completions", rec.path)
	assert.Equal(t, "2024-06-01", rec.apiVer)
	assert.Equal(t, "azure-secret", rec.apiKey, "Azure authenticates with the api-key header")
	assert.Equal(t, "my-deployment", rec.bodyModel, "model id must be the deployment name verbatim")
}

func TestNewProviderAzureRequiresBaseURL(t *testing.T) {
	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"az": {Engine: config.EngineAzure},
		},
	}
	_, err := NewProvider("az", cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requires base_url")
}

// Azure has no public list-models API; say so instead of returning a confusing
// 404 from /openai/models.
func TestNewProviderAzureListModelsUnsupported(t *testing.T) {
	cfg := &config.Config{
		Providers: map[string]config.ProviderConfig{
			"az": {Engine: config.EngineAzure, BaseURL: "https://resource.openai.azure.com"},
		},
	}
	prov, err := NewProvider("az", cfg)
	require.NoError(t, err)

	_, err = prov.ListModels(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deployment name")
	assert.Equal(t, "az", prov.Name())
}

func TestNormalizeAzureBaseURL(t *testing.T) {
	cases := map[string]string{
		"":                                                "",
		"https://r.openai.azure.com":                      "https://r.openai.azure.com",
		"https://r.openai.azure.com/":                     "https://r.openai.azure.com",
		"https://r.openai.azure.com/openai":               "https://r.openai.azure.com",
		"https://r.openai.azure.com/openai/v1":            "https://r.openai.azure.com",
		"https://r.openai.azure.com/v1/":                  "https://r.openai.azure.com",
		" https://r.openai.azure.com/openai/deployments ": "https://r.openai.azure.com",
	}
	for in, want := range cases {
		assert.Equal(t, want, normalizeAzureBaseURL(in), "base_url %q", in)
	}
}
