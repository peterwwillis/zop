package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateRawAcceptsValidConfig(t *testing.T) {
	raw := RawConfig{
		"agents": map[string]interface{}{
			"default": map[string]interface{}{"provider": "ollama", "model": "llama3"},
		},
		"providers": map[string]interface{}{
			"ollama": map[string]interface{}{"engine": "openai", "base_url": "http://localhost:11434/v1"},
		},
	}
	assert.NoError(t, ValidateRaw(raw))
}

// ValidateRaw must reject exactly the kind of broken config that used to be
// savable from the web UI: an agent pointing at a provider that is not in
// the saved file.
func TestValidateRawRejectsAgentWithUndefinedProvider(t *testing.T) {
	raw := RawConfig{
		"agents": map[string]interface{}{
			"default": map[string]interface{}{"provider": "openai", "model": "gpt4o"},
			"ollama":  map[string]interface{}{"provider": "ollama", "model": "llama3"},
		},
		"providers": map[string]interface{}{
			"ollama": map[string]interface{}{"engine": "openai"},
		},
	}
	err := ValidateRaw(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `agent "default" references undefined provider "openai"`)
}

// Absent sections fall back to the built-in defaults, matching Load()
// semantics: a file with only [agents] still resolves providers from the
// default config.
func TestValidateRawMergesDefaults(t *testing.T) {
	raw := RawConfig{
		"agents": map[string]interface{}{
			"default": map[string]interface{}{"provider": "openai", "model": "gpt4o"},
		},
	}
	assert.NoError(t, ValidateRaw(raw))
}

func TestValidateRawRejectsUnknownEngine(t *testing.T) {
	raw := RawConfig{
		"providers": map[string]interface{}{
			"bogus": map[string]interface{}{"engine": "not-an-engine"},
		},
	}
	require.Error(t, ValidateRaw(raw))
}

func TestTTSConfigSanitizeMarkdownDefaultsTrue(t *testing.T) {
	// Unset means enabled: raw markdown should never be read aloud.
	assert.True(t, TTSConfig{}.SanitizeMarkdownEnabled())

	disabled := false
	assert.False(t, TTSConfig{SanitizeMarkdown: &disabled}.SanitizeMarkdownEnabled())

	enabled := true
	assert.True(t, TTSConfig{SanitizeMarkdown: &enabled}.SanitizeMarkdownEnabled())
}

func TestDefaultTTSConfigValues(t *testing.T) {
	cfg, err := decodeConfigWithDefaults([]byte(""))
	require.NoError(t, err)
	assert.Equal(t, float32(1.0), cfg.TTS.Speed, "default TTS speed must be 1.0 (not fast/high-pitched)")
	assert.True(t, cfg.TTS.SanitizeMarkdownEnabled())
}
