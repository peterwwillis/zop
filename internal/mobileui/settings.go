//go:build fyne || android

package mobileui

import (
	"fmt"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/config"
)

// persistToolsToggle stores the global tool switch in the config file as the
// top-level disable_tools scalar, the field the controller derives toolsEnabled
// from on the next start. Without it the toggle only changed the running
// controller, so a rebuild of the UI reverted it.
//
// The load-mutate-save cycle runs inside config.UpdateRaw, i.e. under the
// process-level config write lock, so it cannot interleave with another config
// writer (the config editor window, a concurrent web user on the same file).
// This mirrors webui.persistToolsToggle, which does the same for the web UI.
func persistToolsToggle(configPath string, enabled bool) error {
	return config.UpdateRaw(configPath, func(raw config.RawConfig) error {
		raw["disable_tools"] = !enabled
		return nil
	})
}

// applyToolsToggle applies a tools toggle change to the running controller and
// persists it. It returns a warning message for the UI when the write failed,
// and "" when the setting was saved.
//
// The toggle is applied first and on purpose: the switch works for the rest of
// the session even when the config file cannot be written, so a failed write is
// reported as a warning instead of blocking or undoing the user's choice.
func applyToolsToggle(controller *zopapp.Controller, enabled bool) string {
	controller.SetToolsEnabled(enabled)
	if err := persistToolsToggle(controller.ConfigPath(), enabled); err != nil {
		return fmt.Sprintf("tools setting not saved: %v", err)
	}
	return ""
}
