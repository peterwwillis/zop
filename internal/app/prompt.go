package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/peterwwillis/zop/internal/config"
)

// TemplateData is the data available to prompt templates.
type TemplateData struct {
	Input  string
	Config *config.Config
	Agent  config.AgentConfig
	Model  config.ModelConfig
	// Env holds only the environment variables the config explicitly allows
	// (config.PromptTemplatesConfig.AllowedEnv). Build it with TemplateEnv so
	// a template cannot read the rest of the process environment.
	Env map[string]string
}

// TemplateEnv returns the environment a prompt template may see: one entry per
// variable named in the config's allowlist, and nothing else. A template that
// reads any other variable renders the empty string (see executeTemplate, which
// also warns about it).
func TemplateEnv(cfg *config.Config) map[string]string {
	if cfg == nil {
		return map[string]string{}
	}
	allowed := cfg.PromptTemplates.AllowedEnv
	env := make(map[string]string, len(allowed))
	for _, name := range allowed {
		env[name] = os.Getenv(name)
	}
	return env
}

// templateEnvRefs returns the environment variable names a template refers to
// literally, either as {{.Env.NAME}} or as {{index .Env "NAME"}}. Names built
// at render time (for example with printf) cannot be seen here; they still
// render empty because Env only ever holds allowed entries.
func templateEnvRefs(tmplStr string) []string {
	var names []string
	seen := make(map[string]struct{})
	for _, match := range templateEnvRefPattern.FindAllStringSubmatch(tmplStr, -1) {
		name := match[1]
		if name == "" {
			name = match[2]
		}
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names
}

// templateEnvRefPattern matches both forms a template can read Env with:
// field access ({{.Env.HOME}}) and index ({{index .Env "HOME"}}).
var templateEnvRefPattern = regexp.MustCompile(`\.Env\.([A-Za-z_][A-Za-z0-9_]*)|index\s+\.Env\s+"([^"]+)"`)

// blockedEnvWarned holds the variables already reported, so a system prompt
// rendered on every turn warns once instead of on every turn.
var blockedEnvWarned sync.Map

// warnBlockedTemplateEnv reports a blocked reference. It is a variable so a
// test can capture the warning instead of writing to stderr.
var warnBlockedTemplateEnv = func(name string) {
	fmt.Fprintf(os.Stderr, "[zop] warning: prompt template reads env var %q, which is not listed in [prompt_templates] allowed_env; it renders empty\n", name)
}

// warnBlockedEnvRefs logs one warning per blocked variable a template refers
// to. A variable that is allowed, or not referenced at all, warns nothing.
func warnBlockedEnvRefs(cfg *config.Config, tmplStr string) {
	for _, name := range templateEnvRefs(tmplStr) {
		if cfg.TemplateEnvAllowed(name) {
			continue
		}
		if _, reported := blockedEnvWarned.LoadOrStore(name, struct{}{}); reported {
			continue
		}
		warnBlockedTemplateEnv(name)
	}
}

// promptState is an immutable snapshot of controller state needed for
// template resolution. Taking it under the controller lock (cloneConfigLocked
// copies the top-level maps) means template execution cannot race agent,
// provider, or model switches.
type promptState struct {
	cfg        *config.Config
	configPath string
	agentName  string
	modelCfg   config.ModelConfig
}

// snapshotPromptState captures controller state under the lock. Callers must
// not hold c.mu.
func (c *Controller) snapshotPromptState() promptState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return promptState{
		cfg:        cloneConfigLocked(c.cfg),
		configPath: c.configPath,
		agentName:  c.agentName,
		modelCfg:   c.modelConfig,
	}
}

func (st promptState) systemPrompt() (string, error) {
	agent, err := st.cfg.GetAgent(st.agentName)
	if err != nil {
		return "", fmt.Errorf("getting agent for system prompt: %w", err)
	}

	if p, err := st.resolvePromptSource(agent.SystemPrompt, agent.SystemPromptFile, agent.SystemPromptTemplate, true); p != "" || err != nil {
		return p, err
	}
	if p, err := st.resolvePromptSource(st.modelCfg.SystemPrompt, st.modelCfg.SystemPromptFile, st.modelCfg.SystemPromptTemplate, true); p != "" || err != nil {
		return p, err
	}
	return "", nil
}

func (st promptState) userPromptTemplate() (string, error) {
	agent, err := st.cfg.GetAgent(st.agentName)
	if err != nil {
		return "", fmt.Errorf("getting agent for user prompt template: %w", err)
	}
	return st.resolvePromptSource(agent.Prompt, agent.PromptFile, agent.PromptTemplate, false)
}

func (st promptState) resolvePromptSource(prompt, file, templateName string, isSystem bool) (string, error) {
	if prompt != "" {
		return prompt, nil
	}
	if file != "" {
		return st.readTemplateFile(file)
	}
	if templateName != "" {
		t, ok := st.cfg.Templates[templateName]
		if !ok {
			return "", fmt.Errorf("prompt_template %q not found", templateName)
		}
		if isSystem {
			if t.SystemPrompt != "" {
				return t.SystemPrompt, nil
			}
			if t.SystemPromptFile != "" {
				return st.readTemplateFile(t.SystemPromptFile)
			}
		} else {
			if t.Prompt != "" {
				return t.Prompt, nil
			}
			if t.PromptFile != "" {
				return st.readTemplateFile(t.PromptFile)
			}
		}
	}
	return "", nil
}

func (st promptState) readTemplateFile(path string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(st.configPath), path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading template file %q: %w", path, err)
	}
	return string(data), nil
}

// TemplateFuncs returns the shared template FuncMap available to all prompt
// templates (CLI @templates and app/system prompts alike).
func TemplateFuncs() template.FuncMap {
	return template.FuncMap{
		"now":   time.Now,
		"date":  func() string { return time.Now().Format("2006-01-02") },
		"time":  func() string { return time.Now().Format("15:04:05") },
		"upper": strings.ToUpper,
		"lower": strings.ToLower,
		"trim":  strings.TrimSpace,
		"indent": func(n int, s string) string {
			indent := strings.Repeat(" ", n)
			return strings.ReplaceAll(s, "\n", "\n"+indent)
		},
	}
}

func (st promptState) executeTemplate(tmplStr string, input string) (string, error) {
	if tmplStr == "" {
		return input, nil
	}

	agent, err := st.cfg.GetAgent(st.agentName)
	if err != nil {
		return "", fmt.Errorf("getting agent for template: %w", err)
	}

	data := TemplateData{
		Input:  input,
		Config: st.cfg,
		Agent:  agent,
		Model:  st.modelCfg,
		Env:    TemplateEnv(st.cfg),
	}

	warnBlockedEnvRefs(st.cfg, tmplStr)

	// missingkey=zero makes a variable outside the allowlist render as the
	// empty string instead of Go's "<no value>" placeholder.
	tmpl, err := template.New("prompt").Option("missingkey=zero").Funcs(TemplateFuncs()).Parse(tmplStr)
	if err != nil {
		return "", fmt.Errorf("parsing template: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("executing template: %w", err)
	}
	return buf.String(), nil
}

// resolveSystemPrompt resolves the system prompt from a consistent snapshot.
// A locked variant is used by code that already holds c.mu (refreshSystemPromptLocked).
func (c *Controller) resolveSystemPrompt() (string, error) {
	st := c.snapshotPromptState()
	return st.systemPrompt()
}

func (c *Controller) resolveSystemPromptLocked() (string, error) {
	st := promptState{cfg: c.cfg, configPath: c.configPath, agentName: c.agentName, modelCfg: c.modelConfig}
	return st.systemPrompt()
}

func (c *Controller) executeTemplateLocked(tmplStr string, input string) (string, error) {
	st := promptState{cfg: c.cfg, configPath: c.configPath, agentName: c.agentName, modelCfg: c.modelConfig}
	return st.executeTemplate(tmplStr, input)
}

// resolveUserPromptTemplate resolves the user prompt template from a
// consistent snapshot.
func (c *Controller) resolveUserPromptTemplate() (string, error) {
	st := c.snapshotPromptState()
	return st.userPromptTemplate()
}

// executeTemplate renders tmplStr with a consistent snapshot of controller
// state.
func (c *Controller) executeTemplate(tmplStr string, input string) (string, error) {
	st := c.snapshotPromptState()
	return st.executeTemplate(tmplStr, input)
}
