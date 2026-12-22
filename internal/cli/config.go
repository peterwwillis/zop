package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
)

func newConfigCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Manage the zop configuration file",
	}
	cmd.AddCommand(newConfigShowCmd(gf))
	cmd.AddCommand(newConfigListCmd(gf))
	cmd.AddCommand(newConfigGetCmd(gf))
	cmd.AddCommand(newConfigSetCmd(gf))
	cmd.AddCommand(newConfigUnsetCmd(gf))
	cmd.AddCommand(newConfigRemoveCmd(gf))
	cmd.AddCommand(newConfigEditCmd(gf))
	cmd.AddCommand(newConfigPathCmd())
	cmd.AddCommand(newConfigModelsCmd(gf))
	cmd.AddCommand(newConfigProvidersCmd(gf))
	return cmd
}

func newConfigShowCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Print the resolved configuration (includes built-in defaults)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(gf.configFile)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintln(w, "=== Agents ===")
			for _, name := range sortedKeys(cfg.Agents) {
				a := cfg.Agents[name]
				fmt.Fprintf(w, "  %-20s provider=%-12s model=%s", name, a.Provider, a.Model)
				if a.DisableTools {
					fmt.Fprintf(w, " disable_tools=true")
				}
				if a.Stream != nil {
					fmt.Fprintf(w, " stream=%t", *a.Stream)
				}
				if a.SystemPrompt != "" {
					fmt.Fprintf(w, " system_prompt=%q", a.SystemPrompt)
				}
				if a.PromptTemplate != "" {
					fmt.Fprintf(w, " prompt_template=%q", a.PromptTemplate)
				}
				if a.ToolPolicy != nil {
					fmt.Fprintf(w, " has_tool_policy=true")
				}
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, "=== Providers ===")
			for _, name := range sortedKeys(cfg.Providers) {
				p := cfg.Providers[name]
				fmt.Fprintf(w, "  %-20s", name)
				if p.Engine != "" {
					fmt.Fprintf(w, " engine=%s", p.Engine)
				}
				if p.APIKeyEnv != "" {
					fmt.Fprintf(w, " api_key_env=%s", p.APIKeyEnv)
				}
				if p.BaseURL != "" {
					fmt.Fprintf(w, " base_url=%s", p.BaseURL)
				}
				if p.APIVersion != "" {
					fmt.Fprintf(w, " api_version=%s", p.APIVersion)
				}
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, "=== Models ===")
			for _, name := range sortedKeys(cfg.Models) {
				m := cfg.Models[name]
				fmt.Fprintf(w, "  %-20s id=%-30s max_tokens=%d temp=%.2f top_p=%.2f",
					name, m.ModelID, m.MaxTokens, m.Temperature, m.TopP)
				if m.TopK != 0 {
					fmt.Fprintf(w, " top_k=%d", m.TopK)
				}
				if m.RepeatPenalty != 0 {
					fmt.Fprintf(w, " repeat_penalty=%.2f", m.RepeatPenalty)
				}
				if m.SystemPrompt != "" {
					fmt.Fprintf(w, " system_prompt=%q", m.SystemPrompt)
				}
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, "=== Templates ===")
			for _, name := range sortedKeys(cfg.Templates) {
				t := cfg.Templates[name]
				fmt.Fprintf(w, "  %-20s", name)
				if len(t.Aliases) > 0 {
					fmt.Fprintf(w, " aliases=%v", t.Aliases)
				}
				if t.SystemPrompt != "" {
					fmt.Fprintf(w, " system_prompt=%q", t.SystemPrompt)
				}
				if t.Prompt != "" {
					fmt.Fprintf(w, " prompt=%q", t.Prompt)
				}
				fmt.Fprintln(w)
			}
			fmt.Fprintln(w, "=== MCP Servers ===")
			for _, name := range sortedKeys(cfg.MCPServers) {
				s := cfg.MCPServers[name]
				if s.URL != "" {
					fmt.Fprintf(w, "  %-20s url=%s\n", name, s.URL)
				} else {
					fmt.Fprintf(w, "  %-20s command=%s args=%v\n", name, s.Command, s.Args)
				}
			}
			fmt.Fprintln(w, "=== Global Tool Policy ===")
			fmt.Fprintf(w, "  allow_list: %d entries\n", len(cfg.ToolPolicy.AllowList))
			fmt.Fprintf(w, "  deny_list:  %d entries\n", len(cfg.ToolPolicy.DenyList))
			fmt.Fprintf(w, "  allow_tags: %v\n", cfg.ToolPolicy.AllowTags)
			fmt.Fprintf(w, "  deny_tags:  %v\n", cfg.ToolPolicy.DenyTags)

			return nil
		},
	}
}

func newConfigListCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list [section]",
		Short: "List configuration entries",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := config.LoadRaw(gf.configFile)
			if err != nil {
				return err
			}

			w := cmd.OutOrStdout()
			if len(args) == 1 {
				_, entries, err := sectionEntries(raw, args[0])
				if err != nil {
					return err
				}
				if len(entries) == 0 {
					return nil
				}
				for _, name := range entries {
					fmt.Fprintln(w, name)
				}
				return nil
			}

			for _, section := range configSections() {
				_, entries, err := sectionEntries(raw, section)
				if err != nil {
					return err
				}
				for _, name := range entries {
					fmt.Fprintf(w, "%s.%s\n", section, name)
				}
			}
			return nil
		},
	}
}

func newConfigGetCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "get <section.name[.field]>",
		Short: "Get a configuration value or section",
		Long: `Get one field or all fields of a config entry.

Values are read from the config file only, so an entry that comes from the
built-in defaults is not listed here; use "zop config show" for the resolved
configuration including defaults.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := parseConfigTarget(args[0])
			if err != nil {
				return err
			}
			raw, err := config.LoadRaw(gf.configFile)
			if err != nil {
				return err
			}

			w := cmd.OutOrStdout()
			if target.flat {
				sec, ok := raw[target.section].(map[string]interface{})
				if !ok {
					return fmt.Errorf("%s.%s not found", target.section, target.field)
				}
				value, ok := sec[target.field]
				if !ok {
					return fmt.Errorf("%s.%s not found", target.section, target.field)
				}
				fmt.Fprintln(w, value)
				return nil
			}

			sectionMap, err := configSection(raw, target.section)
			if err != nil {
				return err
			}
			entry, ok := sectionMap[target.name]
			if !ok {
				return fmt.Errorf("%s.%s not found", target.section, target.name)
			}

			if target.field == "" {
				keys := sortedFieldKeys(entry)
				for _, key := range keys {
					fmt.Fprintf(w, "%s=%v\n", key, entry[key])
				}
				return nil
			}
			value, ok := entry[target.field]
			if !ok {
				return fmt.Errorf("%s.%s.%s not found", target.section, target.name, target.field)
			}
			fmt.Fprintln(w, value)
			return nil
		},
	}
}

func newConfigSetCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "set <section.name.field> <value>",
		Short: "Set a configuration value",
		Long: `Set one field of a config entry, for example:

  zop config set models.gpt4o.max_tokens 2048

The whole config is validated before it is written: a change that would make
the file unloadable is refused and nothing is written.

Creating a new entry needs its required field first, because an entry that
would not load is refused:

  zop config set models.mymodel.model_id gpt-4o-mini
  zop config set models.mymodel.max_tokens 2048

Required fields: agents.model, models.model_id, providers.engine,
mcp_servers.url (or mcp_servers.command).

Values are scalars (strings, integers, floats and true/false), lists or
inline tables written in TOML syntax, for example:

  zop config set mcp_servers.everything.args '["-y", "@modelcontextprotocol/server-everything"]'
  zop config set tool_policy.allow_list '[{tool = "run_command", exact = ["ls", "-la"]}]'

Fields of a flat section (tool_policy, tts, prompt_templates) are addressed as
section.field because the section holds fields, not named entries.`,
		Args: usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := parseConfigTarget(args[0])
			if err != nil {
				return err
			}
			if target.field == "" {
				return usageErrorf("config set requires a field path")
			}
			value, err := parseConfigValue(args[1])
			if err != nil {
				return usageErrorf("%v", err)
			}
			// An entry that only exists in the built-in defaults (e.g. models.gpt4o
			// in a config file that does not restate it) needs its required field
			// carried over, otherwise creating the table just to set max_tokens
			// produced a model with an empty model_id and was refused. An invalid
			// config is the case these commands are used to repair, so a load
			// error only means "no seeds".
			resolved, _ := config.Load(gf.configFile)

			err = updateConfig(gf.configFile, func(raw config.RawConfig) error {
				if target.flat {
					raw.EnsureSection(target.section)[target.field] = value
					return nil
				}
				sectionMap, err := configSection(raw, target.section)
				if err != nil {
					return err
				}
				entry, ok := sectionMap[target.name]
				if !ok {
					entry = seedEntryFromDefaults(resolved, target.section, target.name)
					if entry == nil {
						entry = map[string]interface{}{}
					}
					// Persist the new entry into the aliased section table.
					raw.EnsureSection(target.section)[target.name] = entry
				}
				entry[target.field] = value
				return nil
			})
			return addRequiredFieldHint(err)
		},
	}
}

func newConfigUnsetCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "unset <section.name.field>",
		Short: "Unset a configuration value",
		Long: `Remove one field from a config entry, for example:

  zop config unset models.gpt4o.system_prompt

The result is validated before it is written: removing a field the config
requires (agents.model, models.model_id, providers.engine, an mcp_servers
transport) is refused and nothing is written. Use "zop config remove
<section.name>" to delete a whole entry.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := parseConfigTarget(args[0])
			if err != nil {
				return err
			}
			if target.field == "" {
				return usageErrorf("config unset requires a field path")
			}
			return updateConfig(gf.configFile, func(raw config.RawConfig) error {
				if target.flat {
					sec, ok := raw[target.section].(map[string]interface{})
					if !ok {
						return fmt.Errorf("%s.%s not found", target.section, target.field)
					}
					if _, ok := sec[target.field]; !ok {
						return fmt.Errorf("%s.%s not found", target.section, target.field)
					}
					delete(sec, target.field)
					return nil
				}
				sectionMap, err := configSection(raw, target.section)
				if err != nil {
					return err
				}
				entry, ok := sectionMap[target.name]
				if !ok {
					return fmt.Errorf("%s.%s not found", target.section, target.name)
				}
				if _, ok := entry[target.field]; !ok {
					return fmt.Errorf("%s.%s.%s not found", target.section, target.name, target.field)
				}
				delete(entry, target.field)
				return nil
			})
		},
	}
}

func newConfigRemoveCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <section.name>",
		Short: "Remove a configuration entry",
		Long: `Delete a whole config entry, for example:

  zop config remove agents.temp

The result is validated before it is written, so removing an entry something
else still points at (an agent's provider, an agent's model) is refused and
nothing is written.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			section, name, field, err := parseConfigPath(args[0])
			if err != nil {
				return err
			}
			if field != "" {
				return usageErrorf("config remove only accepts section.name")
			}
			return updateConfig(gf.configFile, func(raw config.RawConfig) error {
				sectionMap, err := configSection(raw, section)
				if err != nil {
					return err
				}
				if _, ok := sectionMap[name]; !ok {
					return fmt.Errorf("%s.%s not found", section, name)
				}
				// SectionTable returns aliased entry maps, so deleting through the
				// aliased section table removes the entry from the config.
				delete(raw.EnsureSection(section), name)
				return nil
			})
		},
	}
}

func newConfigEditCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "edit",
		Short: "Edit the configuration file in $EDITOR",
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := config.EnsureConfigFile(gf.configFile)
			if err != nil {
				return err
			}
			editor := os.Getenv("VISUAL")
			if editor == "" {
				editor = os.Getenv("EDITOR")
			}
			parts := strings.Fields(editor)
			if len(parts) == 0 {
				return fmt.Errorf("EDITOR is not set")
			}
			editorCmd := exec.Command(parts[0], append(parts[1:], path)...)
			editorCmd.Stdin = cmd.InOrStdin()
			editorCmd.Stdout = cmd.OutOrStdout()
			editorCmd.Stderr = cmd.ErrOrStderr()
			return editorCmd.Run()
		},
	}
}

func newConfigPathCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the default config file path",
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), config.DefaultConfigPath())
			return nil
		},
	}
}

func newConfigModelsCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "models <provider>",
		Short: "List available models from a provider",
		Args:  usageArgs(cobra.RangeArgs(1, 1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(gf.configFile)
			if err != nil {
				return err
			}

			provName := args[0]
			provCfg, err := cfg.GetProvider(provName)
			if err != nil {
				return err
			}

			engine := provCfg.Engine
			if engine == "" {
				engine = provName
			}

			prov, err := provider.NewProvider(provName, cfg)
			if err != nil {
				return err
			}

			models, err := prov.ListModels(context.Background())
			if err != nil {
				return err
			}

			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "=== Models from %s (%s) ===\n", provName, engine)
			for _, m := range models {
				fmt.Fprintf(w, "  %-30s", m.ID)
				if m.Name != m.ID {
					fmt.Fprintf(w, " name=%s", m.Name)
				}
				if m.Description != "" {
					fmt.Fprintf(w, " desc=%s", m.Description)
				}
				fmt.Fprintln(w)
			}

			return nil
		},
	}
}

func newConfigProvidersCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "providers",
		Short: "List configured providers",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(gf.configFile)
			if err != nil {
				return err
			}

			w := cmd.OutOrStdout()
			fmt.Fprintln(w, "=== Providers ===")
			names := make([]string, 0, len(cfg.Providers))
			for name := range cfg.Providers {
				names = append(names, name)
			}
			sort.Strings(names)

			for _, name := range names {
				p := cfg.Providers[name]
				fmt.Fprintf(w, "  %s", name)
				if p.Engine != "" {
					fmt.Fprintf(w, " engine=%s", p.Engine)
				}
				if p.BaseURL != "" {
					fmt.Fprintf(w, " url=%s", p.BaseURL)
				}
				if p.APIKeyEnv != "" {
					fmt.Fprintf(w, " key=%s", p.APIKeyEnv)
				}
				fmt.Fprintln(w)
			}

			return nil
		},
	}
}

func configSections() []string {
	return []string{"agents", "providers", "models", "templates", "mcp_servers", "tool_policy"}
}

// updateConfig applies fn to the on-disk config and writes the result only if
// the mutated config still validates. The whole load-mutate-validate-save
// cycle runs inside config.UpdateRaw, i.e. under the process-level config
// write lock, so a concurrent writer (the web UI) cannot have its change
// silently overwritten by the CLI's stale copy. A mutation whose result would
// not load (unknown engine, agent pointing at a missing provider, MCP server
// with neither url nor command, ...) aborts with the validation message and
// leaves the file untouched.
func updateConfig(path string, fn func(raw config.RawConfig) error) error {
	return config.UpdateRaw(path, func(raw config.RawConfig) error {
		if err := fn(raw); err != nil {
			return err
		}
		dropEmptySections(raw)
		if err := config.ValidateRaw(raw); err != nil {
			return fmt.Errorf("invalid config, nothing written: %w", err)
		}
		return nil
	})
}

// dropEmptySections removes known sections that the mutation left with no
// entries. LoadRaw materializes every known section, so without this a CLI
// edit of a config that only overrides some sections (e.g. just
// [agents.default]) would write empty [providers]/[models] tables. An empty
// table is not the same as an absent one: it clears the built-in defaults, so
// the agents referencing them would no longer load. An absent section keeps
// meaning "inherit the defaults".
func dropEmptySections(raw config.RawConfig) {
	for _, section := range configSections() {
		if sec, ok := raw[section].(map[string]interface{}); ok && len(sec) == 0 {
			delete(raw, section)
		}
	}
}

// configSection returns the named section's entries. The returned entry maps
// alias the underlying config (see config.RawConfig.SectionTable).
//
// A section that exists but holds no entries is valid, not an error: a config
// where the last entry of a section was removed, and a default config whose
// sections are all commented out, both land in that state. It yields an empty
// result so `config list` prints nothing for it instead of failing.
func configSection(raw config.RawConfig, section string) (map[string]map[string]interface{}, error) {
	section = strings.ToLower(section)
	if entries, ok := raw.SectionTable(section); ok {
		return entries, nil
	}

	value, exists := raw[section]
	if !exists {
		return nil, fmt.Errorf("unknown config section %q", section)
	}
	if _, isTable := value.(map[string]interface{}); !isTable {
		return nil, fmt.Errorf("config key %q is not a section of named entries", section)
	}
	return map[string]map[string]interface{}{}, nil
}

func sectionEntries(raw config.RawConfig, section string) (string, []string, error) {
	sectionMap, err := configSection(raw, section)
	if err != nil {
		return "", nil, err
	}
	keys := sortedKeys(sectionMap)
	return section, keys, nil
}

func parseConfigPath(path string) (string, string, string, error) {
	parts := strings.Split(path, ".")
	if len(parts) < 2 {
		return "", "", "", usageErrorf("invalid config path %q (expected section.name[.field])", path)
	}
	section := strings.ToLower(parts[0])
	name := parts[1]
	field := ""
	if len(parts) > 2 {
		field = strings.Join(parts[2:], ".")
	}
	return section, name, field, nil
}

// flatConfigSections hold plain fields, not named entries. A path into one of
// them is section.field, for example tool_policy.allow_list.
func flatConfigSection(section string) bool {
	switch section {
	case "tool_policy", "tts", "prompt_templates":
		return true
	}
	return false
}

// configTarget is a resolved config path: either a field of a named entry
// (section.name.field) or, when flat is set, a field of a flat section
// (section.field).
type configTarget struct {
	section string
	name    string
	field   string
	flat    bool
}

func parseConfigTarget(path string) (configTarget, error) {
	section, name, field, err := parseConfigPath(path)
	if err != nil {
		return configTarget{}, err
	}
	if field == "" && flatConfigSection(section) {
		return configTarget{section: section, field: name, flat: true}, nil
	}
	return configTarget{section: section, name: name, field: field}, nil
}

// parseConfigValue turns a command-line value into the value written to the
// config. Bare scalars keep the historical behaviour (strings, integers,
// floats, true/false). A value that begins with '[' or '{' is read as TOML so
// lists and inline tables can be written as well, for example
// '["ls", "-la"]' or '[{tool = "run_command", exact = ["ls"]}]'.
func parseConfigValue(value string) (interface{}, error) {
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		return parseTOMLValue(trimmed)
	}
	if value == "true" {
		return true, nil
	}
	if value == "false" {
		return false, nil
	}
	if intVal, err := strconv.ParseInt(value, 10, 64); err == nil {
		return intVal, nil
	}
	if floatVal, err := strconv.ParseFloat(value, 64); err == nil {
		return floatVal, nil
	}
	return value, nil
}

// parseTOMLValue parses a TOML list or inline table by wrapping it as the
// right-hand side of a key.
func parseTOMLValue(value string) (interface{}, error) {
	var doc map[string]interface{}
	if _, err := toml.Decode("value = "+value, &doc); err != nil {
		return nil, fmt.Errorf("invalid TOML value %q: %w (quote strings, e.g. '[\"a\", \"b\"]')", value, err)
	}
	parsed, ok := doc["value"]
	if !ok {
		return nil, fmt.Errorf("invalid TOML value %q", value)
	}
	return parsed, nil
}

// seedEntryFromDefaults returns the fields a new config entry needs to stay
// valid, taken from the resolved configuration (the file plus the built-in
// defaults). It returns nil when the name is unknown to both.
//
// This is what lets `zop config set models.gpt4o.max_tokens 2048` work on a
// config file that never restated the gpt4o entry: creating the table to hold
// max_tokens used to produce a model with an empty model_id, which validation
// then refused with a message about model_id instead of about max_tokens.
func seedEntryFromDefaults(cfg *config.Config, section, name string) map[string]interface{} {
	if cfg == nil {
		return nil
	}

	switch section {
	case "agents":
		a, ok := cfg.Agents[name]
		if !ok {
			return nil
		}
		seeded := map[string]interface{}{}
		if a.Model != "" {
			seeded["model"] = a.Model
		}
		if a.Provider != "" {
			seeded["provider"] = a.Provider
		}
		return seeded
	case "models":
		m, ok := cfg.Models[name]
		if !ok || m.ModelID == "" {
			return nil
		}
		return map[string]interface{}{"model_id": m.ModelID}
	case "providers":
		p, ok := cfg.Providers[name]
		if !ok {
			return nil
		}
		engine := p.EffectiveEngine(name)
		if engine == "" {
			return nil
		}
		return map[string]interface{}{"engine": engine}
	case "mcp_servers":
		s, ok := cfg.MCPServers[name]
		if !ok {
			return nil
		}
		seeded := map[string]interface{}{}
		if s.URL != "" {
			seeded["url"] = s.URL
		}
		if s.Command != "" {
			seeded["command"] = s.Command
		}
		return seeded
	}
	return nil
}

// addRequiredFieldHint appends the "set the required field first" explanation
// to the validation refusal it belongs to, and leaves every other error alone.
func addRequiredFieldHint(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	required := []string{
		"has no model",
		"has empty model_id",
		"has no engine",
		"has neither url nor command",
	}
	for _, needle := range required {
		if strings.Contains(msg, needle) {
			return fmt.Errorf("%w\nhint: a new entry needs its required field first (agents: model, models: model_id, providers: engine, mcp_servers: url or command); see %q",
				err, "zop config set --help")
		}
	}
	return err
}

func sortedFieldKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
