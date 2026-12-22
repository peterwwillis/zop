package app

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

// captureTemplateEnvWarnings redirects the blocked-variable warning into a
// slice and clears the "already warned" registry for one test.
func captureTemplateEnvWarnings(t *testing.T) *[]string {
	t.Helper()
	var warned []string
	prevSink := warnBlockedTemplateEnv
	blockedEnvWarned = sync.Map{}
	warnBlockedTemplateEnv = func(name string) { warned = append(warned, name) }
	t.Cleanup(func() {
		warnBlockedTemplateEnv = prevSink
		blockedEnvWarned = sync.Map{}
	})
	return &warned
}

// A template must not be able to read credentials out of the process
// environment: an agent or system prompt is attacker-influenced text, and
// anything it renders reaches the model.
func TestPromptTemplateCannotReadUnlistedEnv(t *testing.T) {
	warned := captureTemplateEnvWarnings(t)

	configPath := writeConfig(t, `
[agents.leaky]
provider = "openai"
model = "gpt4o"
system_prompt = "key=[{{.Env.OPENAI_API_KEY}}]"

[providers.openai]
api_key_env = "OPENAI_API_KEY"

[models.gpt4o]
model_id = "gpt-4o"
`)
	t.Setenv("OPENAI_API_KEY", "sk-secret-value")

	ctrl, err := NewController(configPath, "test-session", "leaky")
	require.NoError(t, err)

	assert.NotContains(t, ctrl.systemPrompt, "sk-secret-value",
		"a template read a credential from the environment")
	assert.Equal(t, "key=[]", ctrl.systemPrompt,
		"an unlisted variable must render as the empty string")
	assert.Equal(t, []string{"OPENAI_API_KEY"}, *warned,
		"reading a blocked variable must warn exactly once")
}

// The same template works when the config declares the variable.
func TestPromptTemplateAllowedEnvRenders(t *testing.T) {
	warned := captureTemplateEnvWarnings(t)

	configPath := writeConfig(t, `
[prompt_templates]
allowed_env = ["ZOP_TEST_USER"]

[agents.env_agent]
provider = "openai"
model = "gpt4o"
system_prompt = "Hello {{.Env.ZOP_TEST_USER}}"

[providers.openai]
api_key_env = "OPENAI_API_KEY"

[models.gpt4o]
model_id = "gpt-4o"
`)
	t.Setenv("ZOP_TEST_USER", "Alice")
	t.Setenv("OPENAI_API_KEY", "sk-secret-value")

	ctrl, err := NewController(configPath, "test-session", "env_agent")
	require.NoError(t, err)

	assert.Equal(t, "Hello Alice", ctrl.systemPrompt)
	assert.Empty(t, *warned, "an allowed variable must not warn")
}

// A model and user prompt template go through the same allowlist.
func TestUserPromptTemplateUsesEnvAllowlist(t *testing.T) {
	warned := captureTemplateEnvWarnings(t)

	configPath := writeConfig(t, `
[agents.templated]
provider = "openai"
model = "gpt4o"
prompt_template = "shouty"

[templates.shouty]
prompt = "{{upper .Input}} by {{.Env.USER}} ({{.Env.AWS_SECRET_ACCESS_KEY}})"

[providers.openai]
api_key_env = "OPENAI_API_KEY"

[models.gpt4o]
model_id = "gpt-4o"
`)
	t.Setenv("USER", "alice")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")

	ctrl, err := NewController(configPath, "test-session", "templated")
	require.NoError(t, err)

	tmplStr, err := ctrl.resolveUserPromptTemplate()
	require.NoError(t, err)

	rendered, err := ctrl.executeTemplate(tmplStr, "hello")
	require.NoError(t, err)
	assert.Equal(t, "HELLO by  ()", rendered,
		"only the allowlisted variable renders; the rest are empty")
	assert.Equal(t, []string{"USER", "AWS_SECRET_ACCESS_KEY"}, *warned)
}

// A prompt is re-rendered on every turn; the warning must not repeat.
func TestBlockedEnvWarningIsLoggedOnce(t *testing.T) {
	warned := captureTemplateEnvWarnings(t)

	configPath := writeConfig(t, `
[agents.leaky]
provider = "openai"
model = "gpt4o"
system_prompt = "{{.Env.OPENAI_API_KEY}}"

[providers.openai]
api_key_env = "OPENAI_API_KEY"

[models.gpt4o]
model_id = "gpt-4o"
`)
	t.Setenv("OPENAI_API_KEY", "sk-secret-value")

	ctrl, err := NewController(configPath, "test-session", "leaky")
	require.NoError(t, err)

	// Every turn re-renders the prompt; the warning must not repeat.
	for i := 0; i < 3; i++ {
		_, err := ctrl.executeTemplate("{{.Env.OPENAI_API_KEY}}", "")
		require.NoError(t, err)
	}

	assert.Equal(t, []string{"OPENAI_API_KEY"}, *warned, "warn once per variable, not per render")
}

// TemplateEnv builds the map a template sees: named variables only.
func TestTemplateEnvOnlyExposesAllowedVariables(t *testing.T) {
	t.Setenv("ZOP_TEST_VISIBLE", "visible-value")
	t.Setenv("ZOP_TEST_HIDDEN", "hidden-value")

	cfg := &config.Config{PromptTemplates: config.PromptTemplatesConfig{
		AllowedEnv: []string{"ZOP_TEST_VISIBLE", "ZOP_TEST_UNSET"},
	}}

	env := TemplateEnv(cfg)
	assert.Equal(t, map[string]string{
		"ZOP_TEST_VISIBLE": "visible-value",
		"ZOP_TEST_UNSET":   "",
	}, env)
	assert.NotContains(t, env, "ZOP_TEST_HIDDEN")
}

// A config with no [prompt_templates] section exposes nothing, even though the
// process environment is full of values.
func TestDefaultTemplateEnvExposesNothing(t *testing.T) {
	t.Setenv("ZOP_TEST_HIDDEN", "hidden-value")

	cfgPath := writeConfig(t, `
[agents.default]
provider = "openai"
model = "gpt4o"

[providers.openai]
api_key_env = "OPENAI_API_KEY"

[models.gpt4o]
model_id = "gpt-4o"
`)
	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)

	assert.Empty(t, config.PromptTemplatesConfig{}.AllowedEnv,
		"the zero value of the allowlist must be empty")
	assert.Empty(t, TemplateEnv(cfg),
		"a config that declares no allowed_env must expose no variables")
	assert.False(t, cfg.TemplateEnvAllowed("ZOP_TEST_HIDDEN"))
	assert.False(t, cfg.TemplateEnvAllowed(""))
}

// The reference scanner covers both template forms and reports each name once.
func TestTemplateEnvRefs(t *testing.T) {
	tmplStr := `{{.Env.HOME}} {{.Env.HOME}} {{index .Env "TOKEN"}} {{.Input}} {{.Env.foo_bar9}}`
	assert.Equal(t, []string{"HOME", "TOKEN", "foo_bar9"}, templateEnvRefs(tmplStr))
	assert.Empty(t, templateEnvRefs("plain text with no template"))
}
