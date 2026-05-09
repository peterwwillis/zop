package provider

import (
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
