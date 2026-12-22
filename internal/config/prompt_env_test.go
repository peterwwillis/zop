package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// The shipped default config must not let a prompt template read anything: a
// template is untrusted text, and the environment holds API keys.
func TestDefaultConfigAllowlistsNoEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	shipped, err := os.ReadFile(filepath.Join("configs", "default.toml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, shipped, 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.Empty(t, cfg.PromptTemplates.AllowedEnv, "default.toml must ship an empty allowlist")
	for _, name := range []string{"HOME", "SHELL", "OPENAI_API_KEY"} {
		assert.False(t, cfg.TemplateEnvAllowed(name), "%q must not be readable by default", name)
	}
}

// The allowlist is exact: only the names written in the config pass.
func TestPromptTemplatesAllowedEnvLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
[prompt_templates]
allowed_env = ["HOME", "SHELL"]

[providers.openai]
engine = "openai"
`), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.Equal(t, []string{"HOME", "SHELL"}, cfg.PromptTemplates.AllowedEnv)
	assert.True(t, cfg.TemplateEnvAllowed("HOME"))
	assert.True(t, cfg.TemplateEnvAllowed("SHELL"))
	assert.False(t, cfg.TemplateEnvAllowed("home"), "env names are case-sensitive")
	assert.False(t, cfg.TemplateEnvAllowed("OPENAI_API_KEY"))
	assert.False(t, cfg.TemplateEnvAllowed(""))
}

// A nil config (no config file yet) allows nothing rather than panicking.
func TestNilConfigAllowsNoTemplateEnv(t *testing.T) {
	var cfg *config.Config
	assert.False(t, cfg.TemplateEnvAllowed("HOME"))
}

// An entry that cannot be an environment variable is a typo that would expose
// nothing, so it is rejected at load time instead of failing silently.
func TestPromptTemplatesAllowedEnvValidates(t *testing.T) {
	for _, entry := range []string{"BAD=NAME", "1LEADING_DIGIT", "has space", ""} {
		path := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(path, []byte(`
[prompt_templates]
allowed_env = ["`+entry+`"]

[providers.openai]
engine = "openai"
`), 0600))

		_, err := config.Load(path)
		require.Error(t, err, "entry %q must be rejected", entry)
		assert.Contains(t, err.Error(), "allowed_env")
	}
}

// A user file that mentions [prompt_templates] is authoritative for that
// section, exactly like every other section.
func TestPromptTemplatesSectionReplacesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(`
[prompt_templates]
allowed_env = ["HOME"]

[providers.openai]
engine = "openai"
`), 0600))

	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"HOME"}, cfg.PromptTemplates.AllowedEnv)
}
