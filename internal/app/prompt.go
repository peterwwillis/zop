package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	Env    map[string]string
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
		Env:    make(map[string]string),
	}

	for _, env := range os.Environ() {
		if i := strings.IndexByte(env, '='); i >= 0 {
			data.Env[env[:i]] = env[i+1:]
		}
	}

	tmpl, err := template.New("prompt").Funcs(TemplateFuncs()).Parse(tmplStr)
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
