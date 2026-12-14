//go:build fyne

package mobileui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	zopapp "github.com/peterwwillis/zop/internal/app"
)

// toggleConfigTOML is the smallest config where tool calling can be on: a
// non-empty allow list and no disable_tools. Without a tool policy the
// controller reports tools off whatever the toggle says, so the persisted value
// could not be observed. No TTS is configured, so no voice model is loaded.
const toggleConfigTOML = `
[agents.default]
provider = "local"
model = "llama3"

[[tool_policy.allow_list]]
tool = "run_command"
regex = "^ls\\b"

[providers.local]
engine = "openai"
base_url = "http://127.0.0.1:1/v1"
`

// newToggleController builds a controller on a fresh copy of toggleConfigTOML.
func newToggleController(t *testing.T) *zopapp.Controller {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(toggleConfigTOML), 0600))

	controller, err := zopapp.NewController(path, "mobile", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = controller.Close() })
	require.True(t, controller.ToolsEnabled(), "this config must start with tool calling enabled")
	return controller
}

// TestApplyToolsTogglePersistsDisableTools is the regression for the mobile
// tools toggle that only changed the running controller: the choice has to
// reach the config file, or a rebuilt UI reverts it.
func TestApplyToolsTogglePersistsDisableTools(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		want    string
	}{
		{name: "turning tools off writes disable_tools = true", enabled: false, want: "disable_tools = true"},
		{name: "turning tools on writes disable_tools = false", enabled: true, want: "disable_tools = false"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := newToggleController(t)
			// Move to the opposite value first, so the write under test has to
			// change what is on disk.
			require.Empty(t, applyToolsToggle(controller, !tc.enabled))
			require.Equal(t, !tc.enabled, controller.ToolsEnabled())

			warning := applyToolsToggle(controller, tc.enabled)
			assert.Empty(t, warning, "a writable config must not warn")

			assert.Equal(t, tc.enabled, controller.ToolsEnabled())

			data, err := os.ReadFile(controller.ConfigPath())
			require.NoError(t, err)
			assert.Contains(t, string(data), tc.want, "the toggle must be written to the config file")

			// A rebuild reads the persisted value back, which is what the UI does
			// when it recreates the controller.
			reloaded, err := zopapp.NewController(controller.ConfigPath(), "mobile", "")
			require.NoError(t, err)
			t.Cleanup(func() { _ = reloaded.Close() })
			assert.Equal(t, tc.enabled, reloaded.ToolsEnabled(), "the toggle must survive a controller rebuild")
		})
	}
}

// TestApplyToolsToggleWarnsWhenPersistFails covers the guard: a config file
// that cannot be written warns the user and leaves the toggle working instead
// of blocking the UI or undoing the change.
func TestApplyToolsToggleWarnsWhenPersistFails(t *testing.T) {
	controller := newToggleController(t)
	wantEnabled := !controller.ToolsEnabled()

	// A directory in place of the config file makes the write fail.
	require.NoError(t, os.Remove(controller.ConfigPath()))
	require.NoError(t, os.Mkdir(controller.ConfigPath(), 0o755))

	warning := applyToolsToggle(controller, wantEnabled)

	assert.Contains(t, warning, "not saved")
	assert.Equal(t, wantEnabled, controller.ToolsEnabled(), "the switch must still apply for this session")
}
