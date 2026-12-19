package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// truncateForDisplay must operate on runes so multi-byte content is never
// split mid-sequence (CODE_REVIEW L: UTF-8 unsafe truncation in chat show).
func TestTruncateForDisplay(t *testing.T) {
	// Short strings pass through untouched.
	assert.Equal(t, "hi", truncateForDisplay("hi", 77))

	// ASCII longer than max is truncated with an ellipsis.
	got := truncateForDisplay(strings.Repeat("a", 100), 77)
	assert.Len(t, got, 80)
	assert.True(t, strings.HasSuffix(got, "..."))

	// Multi-byte runes are never split: output stays valid UTF-8 within the
	// rune budget.
	multi := strings.Repeat("héllo→", 30) // 180 runes, >80 bytes
	got = truncateForDisplay(multi, 77)
	require.True(t, utf8.ValidString(got), "truncated output must be valid UTF-8")
	assert.Len(t, []rune(got), 80)
}

// An explicit `--tts-speed 0` must be honored (resetting the configured
// speed) instead of being swallowed by a truthiness check.
func TestApplyTTSTimingOverrides(t *testing.T) {
	newCmd := func() *cobra.Command {
		c := &cobra.Command{}
		c.Flags().Float32("tts-speed", 0, "")
		c.Flags().Int("tts-delay", 0, "")
		return c
	}

	t.Run("unchanged flags leave config alone", func(t *testing.T) {
		cfg := &config.Config{TTS: config.TTSConfig{Speed: 1.5, SafetyDelayMS: 250}}
		applyTTSTimingOverrides(cfg, newCmd().Flags(), 0, 0)
		assert.Equal(t, float32(1.5), cfg.TTS.Speed)
		assert.Equal(t, 250, cfg.TTS.SafetyDelayMS)
	})

	t.Run("explicit --tts-speed 0 resets speed", func(t *testing.T) {
		cmd := newCmd()
		require.NoError(t, cmd.Flags().Set("tts-speed", "0"))
		cfg := &config.Config{TTS: config.TTSConfig{Speed: 1.5}}
		applyTTSTimingOverrides(cfg, cmd.Flags(), 0, 0)
		assert.Equal(t, float32(0), cfg.TTS.Speed)
	})

	t.Run("nonzero speed and delay apply", func(t *testing.T) {
		cmd := newCmd()
		require.NoError(t, cmd.Flags().Set("tts-speed", "1.2"))
		require.NoError(t, cmd.Flags().Set("tts-delay", "50"))
		cfg := &config.Config{}
		applyTTSTimingOverrides(cfg, cmd.Flags(), 1.2, 50)
		assert.InDelta(t, 1.2, cfg.TTS.Speed, 1e-6)
		assert.Equal(t, 50, cfg.TTS.SafetyDelayMS)
	})
}

// cliConfigFixture is a complete, valid config used by the config
// set/unset/remove tests. Every section is populated so a mutation can be
// checked for collateral damage: the raw write path used to load, mutate and
// save in three unlocked steps, and unrelated sections were the first thing a
// concurrent writer (or a sloppy save) destroyed.
const cliConfigFixture = `
[agents.default]
provider = "openai"
model = "gpt4o"

[providers.openai]
api_key_env = "OPENAI_API_KEY"

[providers.local]
engine = "openai"
base_url = "http://localhost:8080/v1"

[models.gpt4o]
model_id = "gpt-4o"
max_tokens = 4096

[models.other]
model_id = "other-model"

[mcp_servers.everything]
command = "npx"

[tool_policy]
allow_tags = ["read"]
`

// writeCLIConfig writes content to a temp config file and returns its path.
func writeCLIConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return path
}

// runConfigSub runs a config subcommand pointing at path and returns the
// combined output together with the error.
func runConfigSub(t *testing.T, path string, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	cmd.SetArgs(args)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, args)
	return buf.String(), err
}

func configSet(t *testing.T, path string, args ...string) error {
	t.Helper()
	_, err := runConfigSub(t, path, newConfigSetCmd(&globalFlags{configFile: path}), args...)
	return err
}

func configUnset(t *testing.T, path string, args ...string) error {
	t.Helper()
	_, err := runConfigSub(t, path, newConfigUnsetCmd(&globalFlags{configFile: path}), args...)
	return err
}

func configRemove(t *testing.T, path string, args ...string) error {
	t.Helper()
	_, err := runConfigSub(t, path, newConfigRemoveCmd(&globalFlags{configFile: path}), args...)
	return err
}

// loadRawForTest reads the raw config so tests can assert on what is on disk.
func loadRawForTest(t *testing.T, path string) config.RawConfig {
	t.Helper()
	raw, err := config.LoadRaw(path)
	require.NoError(t, err)
	return raw
}

// A valid `config set` must write the value and leave every other section
// intact (the lost-update regression).
func TestConfigSetKeepsOtherSections(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)

	require.NoError(t, configSet(t, path, "models.gpt4o.max_tokens", "2048"))

	raw := loadRawForTest(t, path)
	models, ok := raw.SectionTable("models")
	require.True(t, ok)
	assert.EqualValues(t, 2048, models["gpt4o"]["max_tokens"])
	assert.Equal(t, "gpt-4o", models["gpt4o"]["model_id"], "untouched field must survive")
	assert.Equal(t, "other-model", models["other"]["model_id"], "unrelated entry must survive")

	agents, ok := raw.SectionTable("agents")
	require.True(t, ok)
	assert.Equal(t, "openai", agents["default"]["provider"])
	providers, ok := raw.SectionTable("providers")
	require.True(t, ok)
	assert.Equal(t, "http://localhost:8080/v1", providers["local"]["base_url"])
	mcp, ok := raw.SectionTable("mcp_servers")
	require.True(t, ok)
	assert.Equal(t, "npx", mcp["everything"]["command"])

	// And the file still loads and validates through the normal path.
	_, err := config.Load(path)
	require.NoError(t, err)
}

// config set on a path that does not exist yet creates the default config and
// then applies the change (validating the default config along the way).
func TestConfigSetOnDefaultConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")

	require.NoError(t, configSet(t, path, "models.gpt4o.max_tokens", "1234"))

	raw := loadRawForTest(t, path)
	models, ok := raw.SectionTable("models")
	require.True(t, ok)
	assert.EqualValues(t, 1234, models["gpt4o"]["max_tokens"])
}

// An invalid mutation must abort the write with the validation message and
// leave the file byte-identical.
func TestConfigSetRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name string
		path string
		val  string
		want string
	}{
		{
			name: "agent references missing provider",
			path: "agents.default.provider",
			val:  "nope",
			want: `agent "default" references undefined provider "nope"`,
		},
		{
			name: "unknown engine",
			path: "providers.local.engine",
			val:  "bogus",
			want: `provider "local" has unknown engine "bogus"`,
		},
		{
			name: "mcp server without url or command",
			path: "mcp_servers.broken.transport",
			val:  "stdio",
			want: `mcp server "broken" has neither url nor command`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeCLIConfig(t, cliConfigFixture)
			before, err := os.ReadFile(path)
			require.NoError(t, err)

			err = configSet(t, path, tc.path, tc.val)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "nothing written")

			after, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "invalid set must not modify the file")
		})
	}
}

// Many in-process config setters running at once must not lose each other's
// updates: load-mutate-save happens under the shared write lock.
func TestConfigSetConcurrentUpdatesAreNotLost(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)

	const writers = 16
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("model%d", i)
			errs <- configSet(t, path, "models."+name+".model_id", name)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	models, ok := loadRawForTest(t, path).SectionTable("models")
	require.True(t, ok)
	for i := 0; i < writers; i++ {
		name := fmt.Sprintf("model%d", i)
		require.Contains(t, models, name, "concurrent set lost %s", name)
		assert.Equal(t, name, models[name]["model_id"])
	}
	assert.Equal(t, "gpt-4o", models["gpt4o"]["model_id"], "pre-existing entry must survive")
}

// config unset removes an optional field and keeps the rest of the file.
func TestConfigUnsetRemovesField(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	require.NoError(t, configSet(t, path, "models.gpt4o.system_prompt", "be terse"))

	require.NoError(t, configUnset(t, path, "models.gpt4o.system_prompt"))
	require.NoError(t, configUnset(t, path, "models.gpt4o.max_tokens"))

	models, ok := loadRawForTest(t, path).SectionTable("models")
	require.True(t, ok)
	assert.NotContains(t, models["gpt4o"], "system_prompt")
	assert.NotContains(t, models["gpt4o"], "max_tokens")
	assert.Equal(t, "gpt-4o", models["gpt4o"]["model_id"])
	assert.Equal(t, "other-model", models["other"]["model_id"], "sibling entry must survive")
}

// Unsetting a missing entry or field is a clear error and writes nothing.
func TestConfigUnsetMissingKeyWritesNothing(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	err = configUnset(t, path, "models.ghost.model_id")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "models.ghost not found")

	err = configUnset(t, path, "models.gpt4o.nope")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "models.gpt4o.nope not found")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// Unsetting a field the config requires must be refused (the file would no
// longer load) rather than written.
func TestConfigUnsetRequiredFieldRejected(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	err = configUnset(t, path, "agents.default.model")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `agent "default" has no model`)

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// config remove deletes the whole entry and leaves sibling entries alone.
func TestConfigRemoveDeletesEntry(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)

	require.NoError(t, configRemove(t, path, "models.gpt4o"))

	raw := loadRawForTest(t, path)
	models, ok := raw.SectionTable("models")
	require.True(t, ok)
	assert.NotContains(t, models, "gpt4o")
	assert.Contains(t, models, "other")

	_, err := runConfigSub(t, path, newConfigGetCmd(&globalFlags{configFile: path}), "models.gpt4o")
	require.Error(t, err, "removed entry must be gone from the file")
}

// Removing a missing entry is a clear error and writes nothing.
func TestConfigRemoveMissingEntryWritesNothing(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	err = configRemove(t, path, "models.ghost")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "models.ghost not found")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// Removing something another section depends on is refused with the
// referencing entry named.
func TestConfigRemoveRejectsInvalidResult(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	err = configRemove(t, path, "providers.openai")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `agent "default" references undefined provider "openai"`)

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

// A config that only overrides some sections must stay valid after a CLI edit:
// the edit must not leave empty sections behind that would clear the built-in
// defaults those agents point at.
func TestConfigSetOnMinimalConfigKeepsDefaults(t *testing.T) {
	path := writeCLIConfig(t, `
[agents.default]
provider = "openai"
model = "gpt4o"
`)

	require.NoError(t, configSet(t, path, "agents.default.model", "gpt4o-mini"))

	_, err := config.Load(path)
	require.NoError(t, err, "edited config must still load")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "[providers]", "empty section must not be written")
	assert.NotContains(t, string(data), "[models]", "empty section must not be written")

	raw := loadRawForTest(t, path)
	agents, ok := raw.SectionTable("agents")
	require.True(t, ok)
	assert.Equal(t, "gpt4o-mini", agents["default"]["model"])
	assert.Equal(t, "openai", agents["default"]["provider"])

	cfg, err := config.Load(path)
	require.NoError(t, err)
	_, err = cfg.GetProvider("openai")
	assert.NoError(t, err, "built-in provider must still be inherited")
}

// configList runs the list subcommand against path and returns its output.
func configList(t *testing.T, path string, args ...string) (string, error) {
	t.Helper()
	return runConfigSub(t, path, newConfigListCmd(&globalFlags{configFile: path}), args...)
}

// TestConfigListOnDefaultConfig is the regression for `zop config list`
// exiting 1 on a valid default config. The default config has no entries under
// [mcp_servers] or [tool_policy]; the walk used to abort on the first empty
// section after printing all the others, so the command reported a failure for
// a config nothing was wrong with.
func TestConfigListOnDefaultConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	_, err := config.EnsureConfigFile(path)
	require.NoError(t, err)

	out, err := configList(t, path)

	require.NoError(t, err, "config list must succeed on a default config")
	assert.Contains(t, out, "agents.default")
	assert.Contains(t, out, "providers.openai")
	assert.NotContains(t, out, "mcp_servers.", "an empty section must print nothing")
	assert.NotContains(t, out, "tool_policy.", "an empty section must print nothing")
}

// TestConfigListEmptySection covers the per-section form: listing a section
// that exists but has no entries prints nothing and succeeds.
func TestConfigListEmptySection(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	// An empty section is what a config gets when the last entry of a section
	// is removed, so it must be a normal, listable state.
	raw := loadRawForTest(t, path)
	delete(raw["mcp_servers"].(map[string]interface{}), "everything")
	require.NoError(t, config.WriteRaw(path, raw))

	for _, section := range []string{"mcp_servers", "tool_policy"} {
		out, err := configList(t, path, section)
		require.NoError(t, err, "config list %s must succeed on an empty section", section)
		assert.Empty(t, strings.TrimSpace(out), "config list %s prints nothing", section)
	}
}

// TestConfigListUnknownSection keeps the typo guard: a name that is not a
// config section at all is still an error.
func TestConfigListUnknownSection(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)

	_, err := configList(t, path, "not_a_section")

	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown config section "not_a_section"`)
}

// TestConfigSetCreatesEntryInEmptySection covers the mutation commands on an
// empty section: adding the first entry must work instead of failing with
// "has no named entries".
func TestConfigSetCreatesEntryInEmptySection(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	raw := loadRawForTest(t, path)
	delete(raw["mcp_servers"].(map[string]interface{}), "everything")
	require.NoError(t, config.WriteRaw(path, raw))

	require.NoError(t, configSet(t, path, "mcp_servers.first.command", "npx"))

	raw = loadRawForTest(t, path)
	mcp, ok := raw.SectionTable("mcp_servers")
	require.True(t, ok)
	assert.Equal(t, "npx", mcp["first"]["command"])
}

// config set writes lists with TOML syntax, so fields that only ever hold a
// list (mcp_servers.*.args) no longer need a hand edit.
func TestConfigSetWritesListValue(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)

	require.NoError(t, configSet(t, path, "mcp_servers.everything.args",
		`["-y", "@modelcontextprotocol/server-everything"]`))

	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"-y", "@modelcontextprotocol/server-everything"},
		cfg.MCPServers["everything"].Args)
	assert.Equal(t, "npx", cfg.MCPServers["everything"].Command, "other fields must survive")
}

// config set writes tool_policy.allow_list as a list of inline tables. The
// path is section.field because tool_policy holds fields, not named entries.
func TestConfigSetWritesToolPolicyAllowList(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)

	require.NoError(t, configSet(t, path, "tool_policy.allow_list",
		`[{tool = "run_command", exact = ["ls", "-la"]}, {tool = "everything.list_files"}]`))

	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.Len(t, cfg.ToolPolicy.AllowList, 2)
	assert.Equal(t, "run_command", cfg.ToolPolicy.AllowList[0].Tool)
	assert.Equal(t, []string{"ls", "-la"}, cfg.ToolPolicy.AllowList[0].Exact)
	assert.Equal(t, "everything.list_files", cfg.ToolPolicy.AllowList[1].Tool)
	assert.Equal(t, []string{"read"}, cfg.ToolPolicy.AllowTags, "sibling field must survive")
}

// A flat-section field can be read back and unset like any other field.
func TestConfigFlatSectionGetAndUnset(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	require.NoError(t, configSet(t, path, "tool_policy.allow_list", `[{tool = "run_command"}]`))

	out, err := runConfigSub(t, path, newConfigGetCmd(&globalFlags{configFile: path}), "tool_policy.allow_list")
	require.NoError(t, err)
	assert.Contains(t, out, "run_command")

	require.NoError(t, configUnset(t, path, "tool_policy.allow_list"))

	raw := loadRawForTest(t, path)
	sec, ok := raw["tool_policy"].(map[string]interface{})
	require.True(t, ok)
	assert.NotContains(t, sec, "allow_list")
	assert.Contains(t, sec, "allow_tags", "sibling field must survive")
}

// Malformed list or table syntax is a usage error and writes nothing.
func TestConfigSetRejectsMalformedListValue(t *testing.T) {
	path := writeCLIConfig(t, cliConfigFixture)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	err = configSet(t, path, "mcp_servers.everything.args", `["-y", `)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid TOML value")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "malformed value must not modify the file")
}
