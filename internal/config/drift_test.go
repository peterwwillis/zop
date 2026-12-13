package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDefaultConfigRoundTripNoLoss guards against LoadRaw/WriteRaw drift:
// every key in the shipped default.toml must survive a full
// load -> write -> load cycle unchanged. A missing key here means saving
// settings through the web UI silently deletes that setting from users'
// config files (the M19 class of bug).
func TestDefaultConfigRoundTripNoLoss(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(defaultConfigTOML), 0600))

	first, err := LoadRaw(path)
	require.NoError(t, err)

	require.NoError(t, WriteRaw(path, first))

	second, err := LoadRaw(path)
	require.NoError(t, err)

	assert.Equal(t, first, second,
		"config keys lost or altered by a LoadRaw/WriteRaw round trip")

	// The canonical sections must all be present in the default config.
	for _, section := range []string{"agents", "providers", "models", "templates", "mcp_servers", "tool_policy"} {
		assert.Contains(t, first, section, "default.toml is missing the %q section", section)
	}
}

// TestDefaultConfigTypedLoad verifies the embedded default also loads through
// the typed loader without error, so validation changes stay in sync with the
// shipped file.
func TestDefaultConfigTypedLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(defaultConfigTOML), 0600))

	cfg, err := Load(path)
	require.NoError(t, err)
	if cfg == nil {
		t.Fatal("typed load returned nil config")
	}
}

// commentedBlock returns the commented TOML block that starts at the first
// line containing startMarker, with the "# " prefix removed. Prose before the
// block is ignored; the block ends at the first line that is not a comment.
func commentedBlock(doc, startMarker string) string {
	lines := strings.Split(doc, "\n")
	start := -1
	for i, line := range lines {
		if strings.Contains(line, startMarker) {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var b strings.Builder
	for _, line := range lines[start:] {
		if !strings.HasPrefix(line, "#") {
			break
		}
		b.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "#"), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// The commented Azure example in default.toml is copy-paste documentation, so
// it must be a config that actually works: engine "azure" with the resource
// endpoint as base_url and a deployment name as the model. Pairing that URL
// with engine = "openai" silently talked plain OpenAI to the Azure host and
// failed at request time (ding-02abe172).
func TestDefaultConfigAzureExampleIsUsable(t *testing.T) {
	example := commentedBlock(defaultConfigTOML, "# [providers.azure]")
	require.NotEmpty(t, example, "default.toml has no commented azure example")

	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(example), 0600))

	cfg, err := Load(path)
	require.NoError(t, err, "the documented azure example must load; example was:\n%s", example)
	require.NoError(t, cfg.Validate())

	prov, err := cfg.GetProvider("azure")
	require.NoError(t, err)
	assert.Equal(t, EngineAzure, prov.EffectiveEngine("azure"),
		"the azure example must use the azure engine")
	assert.Equal(t, "https://my-resource.openai.azure.com", prov.BaseURL,
		"base_url must be the bare resource endpoint")
	assert.Equal(t, "2024-02-01", prov.APIVersion)

	agent, err := cfg.GetAgent("azure")
	require.NoError(t, err)
	assert.Equal(t, "azure", agent.Provider)
	assert.NotEmpty(t, agent.Model)
}

// The providers doc comment in default.toml must name every engine the config
// accepts: it used to list only openai/anthropic/google, so users of
// openrouter/ollama/azure were told their config was invalid
// (ding-02abe172).
func TestDefaultConfigEngineDocsListEveryEngine(t *testing.T) {
	doc := commentedBlock(defaultConfigTOML, "# The \"engine\" field")
	require.NotEmpty(t, doc, "default.toml no longer documents the engine field")

	for _, engine := range ValidEngines() {
		assert.Contains(t, doc, engine,
			"default.toml's engine doc must list %q; doc was:\n%s", engine, doc)
	}
}
