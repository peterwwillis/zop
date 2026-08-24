package config

import (
	"os"
	"path/filepath"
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
