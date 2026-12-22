package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
)

// ── Exit codes (ding-6611b6ff) ───────────────────────────────────────────
//
// A script has to be able to tell "you called me wrong" (exit 2) from "I ran
// and failed" (exit 1). Everything used to exit 1.

func TestExitCodeClassification(t *testing.T) {
	assert.Equal(t, exitOK, exitCode(nil))
	assert.Equal(t, exitRuntime, exitCode(errors.New("provider refused")))
	assert.Equal(t, exitUsage, exitCode(usageErrorf("bad flag")))

	// Usage errors stay classified through wrapping, so callers can add
	// context without losing the status.
	wrapped := fmt.Errorf("running command: %w", usageErrorf("bad flag"))
	assert.Equal(t, exitUsage, exitCode(wrapped))
	assert.Equal(t, exitUsage, exitCode(errors.Join(errors.New("noise"), usageErrorf("bad flag"))))

	// asUsageError must not double-wrap and must keep nil nil.
	assert.NoError(t, asUsageError(nil))
	tagged := asUsageError(errors.New("boom"))
	assert.True(t, isUsageError(tagged))
	assert.True(t, isUsageError(asUsageError(tagged)))
}

// An unknown flag is a usage error, so the process exits 2.
func TestUnknownFlagIsUsageError(t *testing.T) {
	root := newRootCmd()
	root.SetArgs([]string{"--definitely-not-a-flag"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})

	err := root.Execute()

	require.Error(t, err)
	assert.True(t, isUsageError(err), "flag parsing failure must be a usage error, got %v", err)
	assert.Equal(t, exitUsage, exitCode(err))
}

// A wrong argument count is a usage error too, both on the root and on
// subcommands.
func TestWrongArgumentCountIsUsageError(t *testing.T) {
	tests := []struct {
		name string
		cmd  func() *cobra.Command
		args []string
	}{
		{"config get without args", func() *cobra.Command { return newConfigGetCmd(&globalFlags{}) }, nil},
		{"config set with one arg", func() *cobra.Command { return newConfigSetCmd(&globalFlags{}) }, []string{"models.gpt4o.max_tokens"}},
		{"chat show without args", func() *cobra.Command { return newChatShowCmd(&globalFlags{}) }, nil},
		{"chat delete without args", func() *cobra.Command { return newChatDeleteCmd(&globalFlags{}) }, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.cmd()
			cmd.SetArgs(tc.args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})

			err := cmd.Execute()

			require.Error(t, err)
			assert.True(t, isUsageError(err), "want a usage error, got %v", err)
		})
	}
}

// ── TTY detection (ding-6611b6ff) ────────────────────────────────────────

func TestIsTerminal(t *testing.T) {
	// A regular file and an in-memory reader are not terminals: reading them
	// cannot block and no question can be answered on them.
	f, err := os.CreateTemp(t.TempDir(), "not-a-tty")
	require.NoError(t, err)
	defer f.Close()
	assert.False(t, isTerminal(f))
	assert.False(t, isTerminal(strings.NewReader("piped input")))
	assert.False(t, isTerminal(bytes.NewBufferString("piped input")))

	// /dev/null is a character device, not a terminal, but it also never
	// produces input: the safe answer for every caller is "do not wait".
	devNull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer devNull.Close()
	assert.True(t, isTerminal(devNull), "character devices must never be waited on")
}

// Bare `zop` with an empty piped stdin has nothing to answer with: it is a
// usage error (exit 2), not a provider failure (exit 1).
func TestBareZopWithEmptyStdinIsUsageError(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	root := newRootCmd()
	root.SetArgs(nil)
	root.SetIn(strings.NewReader(""))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)

	err := root.Execute()

	require.Error(t, err)
	assert.True(t, isUsageError(err), "want a usage error, got %v", err)
	assert.Contains(t, err.Error(), "no prompt provided")
}

// Interactive mode ends cleanly on end of input (Ctrl-D or the end of a piped
// stdin): it used to report a read error and exit 1, and the session metadata
// was never written because the loop returned instead of breaking out.
func TestInteractiveEOFExitsCleanly(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	srv, _ := recordingStreamServer(t, "the answer")
	cfgPath := newCLIConfig(t, srv, "")

	// The interactive loop reads a terminal, and liner always reads os.Stdin,
	// so the test has to give it one line followed by end of input.
	stdinR, stdinW, err := os.Pipe()
	require.NoError(t, err)
	oldStdin := os.Stdin
	os.Stdin = stdinR
	t.Cleanup(func() { os.Stdin = oldStdin })
	_, err = io.WriteString(stdinW, "hello\n")
	require.NoError(t, err)
	require.NoError(t, stdinW.Close())

	root := newRootCmd()
	root.SetArgs([]string{"--config", cfgPath, "--interactive"})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)

	err = root.Execute()

	require.NoError(t, err, "end of input must be a clean exit, output: %q", out.String())
	assert.Contains(t, out.String(), "the answer")
	assert.Contains(t, out.String(), "To resume this session:",
		"the session must still be persisted on the way out")
}

// ── chat delete / chat show (ding-6611b6ff) ──────────────────────────────

// saveSession writes a one-message session under the temp cache dir.
func saveSession(t *testing.T, name string) *chat.Manager {
	t.Helper()
	mgr, err := chat.NewManager("")
	require.NoError(t, err)
	require.NoError(t, mgr.Save(name, []provider.Message{{Role: "user", Content: "hi"}}))
	return mgr
}

func TestConfirmDeletion(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	tests := []struct {
		name      string
		stdin     string
		wantErr   bool
		wantDel   bool
		wantInOut string
	}{
		{name: "piped yes deletes", stdin: "y\n", wantDel: true},
		{name: "piped no aborts", stdin: "n\n", wantDel: false, wantInOut: "Aborted."},
		{name: "empty input is an error", stdin: "", wantErr: true},
		{name: "yes without newline deletes", stdin: "y", wantDel: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mgr := saveSession(t, "victim")

			cmd := newChatDeleteCmd(&globalFlags{})
			cmd.SetIn(strings.NewReader(tc.stdin))
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"victim"})

			err := cmd.Execute()

			if tc.wantErr {
				require.Error(t, err, "a delete that read nothing must not look successful")
				assert.Contains(t, err.Error(), "nothing was read from stdin")
				assert.Contains(t, err.Error(), "--force")
			} else {
				require.NoError(t, err)
			}
			if tc.wantInOut != "" {
				assert.Contains(t, out.String(), tc.wantInOut)
				// No prompt when stdin is not a terminal: a piped run should
				// not be littered with a question nobody sees.
				assert.NotContains(t, out.String(), "[y/N]")
			}

			exists, xerr := mgr.Exists("victim")
			require.NoError(t, xerr)
			assert.Equal(t, !tc.wantDel, exists, "session must exist unless the delete was confirmed")
		})
	}
}

// Deleting a missing session is still the manager's error, not a silent
// success with --force.
func TestChatDeleteForceMissingSessionFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	cmd := newChatDeleteCmd(&globalFlags{})
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--force", "ghost"})

	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), `session "ghost" does not exist`)
}

// `zop chat show typo` used to print "Session is empty or does not exist" and
// exit 0, so a script could not tell it read nothing.
func TestChatShowMissingSessionFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	cmd := newChatShowCmd(&globalFlags{})
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"ghost"})

	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), `session "ghost" does not exist`)
}

// ── config set seeding + hints (ding-6611b6ff) ───────────────────────────

const minimalCLIConfig = `
[agents.default]
provider = "openai"
model = "gpt4o"
`

// The documented `zop config set models.gpt4o.max_tokens 2048` must work on a
// config that never restated the gpt4o entry: the required model_id is carried
// over from the built-in defaults instead of writing a model that cannot load.
func TestConfigSetSeedsRequiredFieldsFromDefaults(t *testing.T) {
	path := writeCLIConfig(t, minimalCLIConfig)

	require.NoError(t, configSet(t, path, "models.gpt4o.max_tokens", "2048"),
		"setting max_tokens on a default model must not need model_id first")

	models, ok := loadRawForTest(t, path).SectionTable("models")
	require.True(t, ok)
	assert.EqualValues(t, 2048, models["gpt4o"]["max_tokens"])
	assert.Equal(t, "gpt-4o", models["gpt4o"]["model_id"], "model_id must be seeded from the defaults")

	cfg, err := config.Load(path)
	require.NoError(t, err)
	m, err := cfg.GetModel("gpt4o")
	require.NoError(t, err)
	assert.Equal(t, 2048, m.MaxTokens)
	assert.Equal(t, "gpt-4o", m.ModelID)
}

// Seeding must also make a provider entry usable from its default.
func TestConfigSetSeedsProviderEngine(t *testing.T) {
	path := writeCLIConfig(t, minimalCLIConfig)

	require.NoError(t, configSet(t, path, "providers.openai.base_url", "http://localhost:9999/v1"))

	providers, ok := loadRawForTest(t, path).SectionTable("providers")
	require.True(t, ok)
	assert.Equal(t, "openai", providers["openai"]["engine"])
	assert.Equal(t, "http://localhost:9999/v1", providers["openai"]["base_url"])
}

// An entry nobody knows still cannot be created half-formed, and the refusal
// now says how to do it (instead of only naming the missing field).
func TestConfigSetNewEntryExplainsRequiredField(t *testing.T) {
	path := writeCLIConfig(t, minimalCLIConfig)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	err = configSet(t, path, "models.brandnew.max_tokens", "2048")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "has empty model_id")
	assert.Contains(t, err.Error(), "required field first")
	assert.Contains(t, err.Error(), "config set --help")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "refused set must not modify the file")
}

// A new entry is creatable in two steps, exactly as the help says.
func TestConfigSetNewModelInTwoSteps(t *testing.T) {
	path := writeCLIConfig(t, minimalCLIConfig)

	require.NoError(t, configSet(t, path, "models.brandnew.model_id", "gpt-4o-mini"))
	require.NoError(t, configSet(t, path, "models.brandnew.max_tokens", "1024"))

	cfg, err := config.Load(path)
	require.NoError(t, err)
	m, err := cfg.GetModel("brandnew")
	require.NoError(t, err)
	assert.Equal(t, "gpt-4o-mini", m.ModelID)
	assert.Equal(t, 1024, m.MaxTokens)
}

// The help of the mutating commands must state the rules the writer enforces:
// the model-first order and the refusal to unset a required field.
func TestConfigCommandHelpExplainsValidation(t *testing.T) {
	setHelp := newConfigSetCmd(&globalFlags{}).Long
	assert.Contains(t, setHelp, "models.model_id", "help must name the required fields")
	assert.Contains(t, setHelp, "validated before it is written")
	assert.Contains(t, setHelp, "Required fields")

	unsetHelp := newConfigUnsetCmd(&globalFlags{}).Long
	assert.Contains(t, unsetHelp, "is refused", "help must say a required field cannot be unset")

	removeHelp := newConfigRemoveCmd(&globalFlags{}).Long
	assert.Contains(t, removeHelp, "is refused")
}

// ── MCP clients (ding-6611b6ff) ──────────────────────────────────────────

// newSyncProviderURL starts an OpenAI-compatible provider that answers one
// non-streamed completion (`--no-stream`), so a test can run the CLI to the end
// without a real provider, and returns its base URL.
func newSyncProviderURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"the answer"}}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// writeMCPConfig writes a config with a tool-enabled agent and one MCP server
// whose command appends to markerPath and exits.
func writeMCPConfig(t *testing.T, providerURL, markerPath string) string {
	t.Helper()
	content := fmt.Sprintf(`
[agents.default]
provider = "local"
model = "test-model"

[providers.local]
engine = "openai"
base_url = %q

[models.test-model]
model_id = "test-model"

[tool_policy]
allow_list = [{ tool = "run_command", exact = ["ls"] }]

[mcp_servers.marker]
command = "/bin/sh"
args = ["-c", "echo started >> %s"]
`, providerURL, markerPath)
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	return path
}

// A configured MCP server that cannot be started is reported even without
// --verbose: a server that silently contributes no tools looks exactly like one
// that was never configured.
func TestMCPFailureWarnsWithoutVerboseAndIsClosed(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	marker := filepath.Join(t.TempDir(), "mcp.marker")
	cfgPath := writeMCPConfig(t, newSyncProviderURL(t), marker)

	output, err := runCLI(t, "--config", cfgPath, "--no-stream", "--prompt", "hello")
	require.NoError(t, err, "run failed: %q", output)
	assert.Contains(t, output, `mcp server "marker" unavailable`, "the reason must be on stderr without --verbose")

	_, statErr := os.Stat(marker)
	require.NoError(t, statErr, "with tools enabled the MCP server is started")
}

// With tools disabled there is nothing an MCP server could contribute, so it
// must not be spawned at all: the child process used to live for the whole run.
func TestMCPNotSpawnedWhenToolsDisabled(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	marker := filepath.Join(t.TempDir(), "mcp.marker")
	cfgPath := writeMCPConfig(t, newSyncProviderURL(t), marker)

	output, err := runCLI(t, "--config", cfgPath, "--no-tools", "--no-stream", "--prompt", "hello")
	require.NoError(t, err, "run failed: %q", output)
	assert.NotContains(t, output, "mcp server", "a disabled tool set must not connect MCP servers")

	_, statErr := os.Stat(marker)
	assert.True(t, os.IsNotExist(statErr), "--no-tools must not spawn the MCP child process")
}

// ── chat search / chat export (ding-e0a50a95) ─────────────────────────────

func TestChatSearchCommand(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	mgr, err := chat.NewManager("")
	require.NoError(t, err)
	require.NoError(t, mgr.Save("s1", []provider.Message{
		{Role: "user", Content: "find the magic word"},
		{Role: "assistant", Content: "no idea"},
	}))

	cmd := newChatSearchCmd(&globalFlags{})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"MAGIC"})
	require.NoError(t, cmd.Execute())

	assert.Contains(t, out.String(), "SESSION")
	assert.Contains(t, out.String(), "s1")
	assert.Contains(t, out.String(), "magic word")

	out.Reset()
	errOut.Reset()
	cmd = newChatSearchCmd(&globalFlags{})
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"absent"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, errOut.String(), "No matches.")
	assert.Empty(t, out.String())
}

func TestChatExportCommand(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	mgr, err := chat.NewManager("")
	require.NoError(t, err)
	require.NoError(t, mgr.Save("s1", []provider.Message{
		{Role: "user", Content: "question"},
		{Role: "assistant", Content: "answer"},
	}))

	cmd := newChatExportCmd(&globalFlags{})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"s1"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "# s1")
	assert.Contains(t, out.String(), "## Assistant\n\nanswer")

	// -o writes the file instead of stdout.
	dest := filepath.Join(t.TempDir(), "s1.md")
	cmd = newChatExportCmd(&globalFlags{})
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"s1", "-o", dest})
	require.NoError(t, cmd.Execute())
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Contains(t, string(data), "## User\n\nquestion")

	// A missing session fails.
	cmd = newChatExportCmd(&globalFlags{})
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"nope"})
	require.Error(t, cmd.Execute())
}
