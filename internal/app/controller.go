package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/config"
	zopengine "github.com/peterwwillis/zop/internal/engine"
	"github.com/peterwwillis/zop/internal/mcp"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/tool"
	"github.com/peterwwillis/zop/internal/tts"
)

const (
	defaultSessionName          = "mobile"
	defaultWhisperModelFilename = "ggml-base.en.bin"
)

// newTTSSpeaker builds the TTS speaker. It is a variable so tests can inject a
// double: the real constructor loads a model of hundreds of megabytes, which a
// lifecycle test does not need (ding-c79b784d).
var newTTSSpeaker = tts.NewSpeaker

// ErrSendInProgress is returned by SendPrompt when another prompt is already
// being processed on this controller. Session and agent mutators wrap it too:
// they refuse to change the active session while one of its turns is
// streaming.
var ErrSendInProgress = errors.New("another prompt is already in progress")

// tryBeginCurrentSessionMutation serializes a mutation of the ACTIVE session
// against an in-flight send. Callers must invoke it BEFORE taking c.mu and
// call the returned release function when the mutation is done.
//
// TryLock is deliberate: a mutation that arrives mid-send fails fast with
// ErrSendInProgress instead of parking an HTTP request for the length of an
// LLM turn. sendMu is always taken before c.mu (the order SendPrompt uses),
// so the two locks cannot deadlock.
func (c *Controller) tryBeginCurrentSessionMutation(op string) (func(), error) {
	if !c.sendMu.TryLock() {
		return nil, fmt.Errorf("cannot %s: %w", op, ErrSendInProgress)
	}
	return c.sendMu.Unlock, nil
}

// isCurrentSession reports whether name refers to the active session, in
// either its base form or its stored (agent-suffixed) form.
func (c *Controller) isCurrentSession(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolveSessionNameLocked(name) == c.sessionNameLocked()
}

// Controller coordinates config, providers, and chat history for the mobile UI.
type Controller struct {
	mu         sync.Mutex
	sendMu     sync.Mutex // serializes SendPrompt; TryLock rejects concurrent sends
	cfg        *config.Config
	configPath string
	agentName  string
	// modelKey is the [models] config key (e.g. "fast") that produced
	// modelConfig, as opposed to modelConfig.ModelID (e.g. "gpt-4o-mini").
	// UI selectors list keys, so they need the key to show the truth.
	modelKey       string
	modelConfig    config.ModelConfig
	providerConfig config.ProviderConfig
	prov           provider.Provider
	systemPrompt   string
	messages       []provider.Message
	// sessionMgr persists transcripts (the transcriptStore seam); the real
	// implementation is chat.Manager. sessionBase is the REQUESTED session
	// name, which sessionNamer resolves to the stored, agent-suffixed name.
	sessionMgr   transcriptStore
	sessionBase  string
	speaker      tts.Speaker
	toolRegistry *tool.Registry
	toolsEnabled bool
	ttsEnabled   bool
	mcpClients   []*mcp.Client
	sessionDir   string // optional override for chat session storage dir
	// sessionUsage holds the summed token counts per stored session name.
	sessionUsage map[string]provider.Usage
	// closed records that Close already released the controller's resources,
	// so a second Close is a no-op instead of a double close.
	closed bool
}

// ControllerOption configures a Controller during creation.
type ControllerOption func(*Controller)

// WithTTS controls whether the controller initializes text-to-speech.
func WithTTS(enabled bool) ControllerOption {
	return func(c *Controller) {
		c.ttsEnabled = enabled
	}
}

// WithSessionDir overrides the directory where chat sessions are stored.
// By default sessions live under a "sessions" directory next to the config
// file; callers can namespace them (e.g. per web user).
func WithSessionDir(dir string) ControllerOption {
	return func(c *Controller) {
		c.sessionDir = dir
	}
}

// NewController loads configuration and prepares a provider instance.
//
// Construction is bounded by defaultControllerBuildTimeout; use
// NewControllerContext to also cancel it when the caller goes away.
func NewController(configPath, sessionName, agentName string, opts ...ControllerOption) (*Controller, error) {
	return NewControllerContext(context.Background(), configPath, sessionName, agentName, opts...)
}

// NewControllerContext is NewController with a caller context. Cancelling ctx
// aborts the build (model listing, MCP connects) instead of finishing work the
// caller no longer wants.
//
// On every error return the controller releases what it already built (TTS
// speaker, session manager, MCP clients). Callers therefore must NOT close the
// returned controller on a nil-controller error, and must close it when the
// error is nil.
func NewControllerContext(ctx context.Context, configPath, sessionName, agentName string, opts ...ControllerOption) (*Controller, error) {
	return buildController(ctx, configPath, sessionName, agentName, opts...)
}

// buildController is the body of NewControllerContext. The named error return
// feeds the deferred cleanup that releases partially built resources.
func buildController(ctx context.Context, configPath, sessionName, agentName string, opts ...ControllerOption) (_ *Controller, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	buildCtx, cancel := context.WithTimeout(ctx, defaultControllerBuildTimeout)
	defer cancel()

	if configPath == "" {
		configPath = config.DefaultConfigPath()
	}
	// For portability (e.g. on Android), set model paths relative to cache directory
	// if they are not already overridden by environment variables.
	if configPath != "" {
		if _, ok := os.LookupEnv("ZOP_WHISPER_MODEL"); !ok {
			_ = os.MkdirAll(filepath.Dir(defaultWhisperModelPath()), 0700)
			_ = os.Setenv("ZOP_WHISPER_MODEL", defaultWhisperModelPath())
		}
		if _, ok := os.LookupEnv("ZOP_TTS_MODEL"); !ok {
			_ = os.MkdirAll(defaultTTSModelPath(), 0700)
			_ = os.Setenv("ZOP_TTS_MODEL", defaultTTSModelPath())
		}
	}

	if err := ensureWhisperModelPath(); err != nil {
		return nil, err
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %q: %w", configPath, err)
	}
	if agentName == "" {
		agentName = defaultAgentName(cfg)
	}

	// An empty session name stays empty here: the sessionNamer turns it into
	// the default session name, so "no name requested" has one owner.
	ctrl := &Controller{
		cfg:          cfg,
		configPath:   configPath,
		agentName:    agentName,
		sessionBase:  sessionName,
		toolRegistry: tool.NewRegistry(),
	}

	// Apply options before initialization so TTS can be disabled.
	for _, opt := range opts {
		opt(ctrl)
	}

	defer func() {
		if err == nil {
			return
		}
		// A build that fails after a resource was created must release it: the
		// caller gets (nil, err) and can never close the half-built controller,
		// so its TTS engine and MCP child processes would leak (ding-c79b784d).
		_ = ctrl.Close()
	}()

	ctrl.initSpeaker()

	// Derive session directory from config directory if we have a path.
	// This ensures portability (e.g. on Android) where we want everything
	// in the app's assigned storage.
	sessionDir := ""
	if ctrl.sessionDir != "" {
		sessionDir = ctrl.sessionDir
	} else if configPath != "" {
		sessionDir = filepath.Join(filepath.Dir(configPath), "sessions")
	}

	sessionMgr, err := chat.NewManager(sessionDir)
	if err != nil {
		return nil, err
	}
	ctrl.sessionMgr = sessionMgr

	// The provider runtime performs network I/O; it is built before the
	// controller is shared, so no lock is needed yet.
	rt, err := buildRuntime(buildCtx, ctrl.cfg, ctrl.configPath, ctrl.agentName)
	if err != nil {
		return nil, err
	}
	ctrl.installRuntimeLocked(rt)

	err = ctrl.loadHistoryLocked()
	if err != nil {
		return nil, err
	}
	return ctrl, nil
}

// initSpeaker builds the TTS speaker when voice output was requested. TTS is
// optional: a failure is logged and the controller keeps running without it.
func (c *Controller) initSpeaker() {
	if !c.ttsEnabled {
		return
	}
	speaker, err := newTTSSpeaker(c.cfg.TTS)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[zop] TTS initialization failed: %v\n", err)
	}
	c.speaker = speaker
}

// ConfigPath returns the active config file path.
func (c *Controller) ConfigPath() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configPath
}

// AgentNames returns available agent names in sorted order.
func (c *Controller) AgentNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg == nil {
		return nil
	}
	return c.cfg.SortedAgentNames()
}

// ActiveAgent returns the currently selected agent name.
func (c *Controller) ActiveAgent() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.agentName
}

// Provider returns the current provider.
func (c *Controller) Provider() provider.Provider {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prov
}

// SetProvider overrides the current provider. (Primarily for testing)
func (c *Controller) SetProvider(p provider.Provider) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prov = p
}

// SetProviderByName switches the active provider by name and reloads the provider instance.
//
// The provider is built and its model list fetched BEFORE c.mu is taken: both
// touch the network, and holding the controller lock across it stalled every
// other request on the same controller (ding-c79b784d).
func (c *Controller) SetProviderByName(name string) error {
	c.mu.Lock()
	cfg := cloneConfigLocked(c.cfg)
	agentName := c.agentName
	c.mu.Unlock()

	prov, err := provider.NewProvider(name, cfg)
	if err != nil {
		return err
	}
	provCfg, err := cfg.GetProvider(name)
	if err != nil {
		return err
	}
	agent, err := cfg.GetAgent(agentName)
	if err != nil {
		return err
	}

	// Resolve model against the NEW provider's model list so the switcher
	// does not leave a stale model config from the previous provider (M13).
	modelCfg, err := cfg.ResolveModel(agent.Model, listModelIDs(context.Background(), prov))
	if err != nil {
		return err
	}

	// Publish only after everything succeeded, so a failure cannot leave the
	// controller with a new provider and a stale model.
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prov = prov
	c.providerConfig = provCfg
	c.modelConfig = modelCfg
	c.modelKey = agent.Model
	// Record the switch in the in-memory agent record as well: the provider
	// name readers (CurrentProviderName, Config) and every later reload
	// resolve it from there, so a stale entry silently reverts the switch
	// (ding-51daebc7).
	agent.Provider = name
	c.cfg.Agents[c.agentName] = agent
	// Re-render the prompt from the updated in-memory state: templates
	// reading .Agent or .Model must not keep pre-switch values. Rendering is
	// pure string work - no network runs under c.mu (ding-c79b784d).
	return c.refreshSystemPromptLocked()
}

// SetModel overrides the current model configuration.
//
// Listing the provider's models happens BEFORE c.mu is taken (see
// SetProviderByName).
func (c *Controller) SetModel(modelName string) error {
	c.mu.Lock()
	cfg := cloneConfigLocked(c.cfg)
	prov := c.prov
	c.mu.Unlock()

	modelIDs := listModelIDs(context.Background(), prov)

	c.mu.Lock()
	defer c.mu.Unlock()

	modelCfg, err := cfg.ResolveModel(modelName, modelIDs)
	if err != nil {
		// An unresolvable name still switches: fall back to the literal model
		// ID with generation defaults, never zero values.
		modelCfg = config.DefaultModelConfig(modelName)
	}
	c.modelConfig = modelCfg
	c.modelKey = modelName
	// Record the switch in the in-memory agent record so a later reload or
	// session change keeps it (ding-51daebc7).
	if c.cfg != nil {
		if agent, err := c.cfg.GetAgent(c.agentName); err == nil {
			agent.Model = modelName
			c.cfg.Agents[c.agentName] = agent
		}
	}
	// A system prompt template can read .Model, so the switch must re-render
	// the prompt instead of leaving the previous model's prompt in place.
	return c.refreshSystemPromptLocked()
}

// refreshSystemPromptLocked re-resolves and re-renders the system prompt from
// the current agent and model state, so prompt templates that read .Agent or
// .Model cannot keep showing pre-switch values. Caller must hold c.mu.
func (c *Controller) refreshSystemPromptLocked() error {
	c.systemPrompt = ""
	tmplStr, err := c.resolveSystemPromptLocked()
	if err != nil {
		return err
	}
	if tmplStr == "" {
		return nil
	}
	c.systemPrompt, err = c.executeTemplateLocked(tmplStr, "")
	return err
}

// CurrentModelName returns the current model ID.
func (c *Controller) CurrentModelName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.modelConfig.ModelID
}

// CurrentModelKey returns the [models] config key of the active model (the
// name the selectors list), falling back to the model ID when the active model
// was never a config key. ModelNames() returns keys but modelConfig holds the
// resolved ID, so without this the web UI compared a key list against an ID and
// selected the wrong entry (or none) whenever the two differed.
func (c *Controller) CurrentModelKey() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.modelKey != "" {
		return c.modelKey
	}
	return c.modelConfig.ModelID
}

// Config returns a snapshot of the active configuration. The returned value
// is a copy whose top-level maps are independent of the live config, so
// callers may read (and locally mutate) it without racing controller updates.
func (c *Controller) Config() *config.Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cloneConfigLocked(c.cfg)
}

// cloneConfigLocked copies cfg together with its top-level maps. It must be
// called with c.mu held. Entry values are shared but treated as immutable;
// updates replace map entries rather than mutating them in place.
func cloneConfigLocked(cfg *config.Config) *config.Config {
	if cfg == nil {
		return nil
	}
	out := *cfg
	out.Agents = make(map[string]config.AgentConfig, len(cfg.Agents))
	for k, v := range cfg.Agents {
		out.Agents[k] = v
	}
	out.Providers = make(map[string]config.ProviderConfig, len(cfg.Providers))
	for k, v := range cfg.Providers {
		out.Providers[k] = v
	}
	out.Models = make(map[string]config.ModelConfig, len(cfg.Models))
	for k, v := range cfg.Models {
		out.Models[k] = v
	}
	out.Templates = make(map[string]config.TemplateConfig, len(cfg.Templates))
	for k, v := range cfg.Templates {
		out.Templates[k] = v
	}
	out.MCPServers = make(map[string]config.MCPServerConfig, len(cfg.MCPServers))
	for k, v := range cfg.MCPServers {
		out.MCPServers[k] = v
	}
	// The template env allowlist is a slice, so the snapshot needs its own
	// copy: templates render from the snapshot and must not observe a config
	// swap half way through a turn.
	if allowed := cfg.PromptTemplates.AllowedEnv; allowed != nil {
		out.PromptTemplates.AllowedEnv = append([]string(nil), allowed...)
	}
	return &out
}

// ReplaceAutoLoadedModels atomically replaces the auto-loaded models of a
// provider in the live config. It exists so web handlers do not mutate the
// shared config maps outside the controller lock.
func (c *Controller) ReplaceAutoLoadedModels(providerName string, models []provider.ModelInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.Models == nil {
		c.cfg.Models = make(map[string]config.ModelConfig)
	}
	for mName, mCfg := range c.cfg.Models {
		if mCfg.AutoLoaded && mCfg.Provider == providerName {
			delete(c.cfg.Models, mName)
		}
	}
	for _, m := range models {
		modelName := m.ID
		if modelName == "" {
			modelName = m.Name
		}
		if modelName == "" {
			continue
		}
		// Manually configured models take precedence.
		if _, exists := c.cfg.Models[modelName]; !exists {
			c.cfg.Models[modelName] = config.ModelConfig{
				ModelID:       modelName,
				MatchMode:     "glob",
				MaxTokens:     4096,
				Temperature:   1.0,
				TopP:          1.0,
				TopK:          0,
				RepeatPenalty: 0,
				AutoLoaded:    true,
				Provider:      providerName,
			}
		}
	}
}

// ProviderNames returns available provider names in sorted order.
func (c *Controller) ProviderNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg == nil {
		return nil
	}
	var names []string
	for name := range c.cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ModelNames returns available model names from config in sorted order.
func (c *Controller) ModelNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg == nil {
		return nil
	}
	var names []string
	for name := range c.cfg.Models {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// CurrentProviderName returns the provider name for the active agent.
func (c *Controller) CurrentProviderName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	agent, err := c.cfg.GetAgent(c.agentName)
	if err != nil {
		return ""
	}
	return agent.Provider
}

// MissingAPIKeyWarning returns a warning string if the provider expects an API key.
func (c *Controller) MissingAPIKeyWarning() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.providerConfig.APIKeyEnv != "" && c.providerConfig.APIKey() == "" {
		return fmt.Sprintf("warning: environment variable %s is not set; API requests will fail", c.providerConfig.APIKeyEnv)
	}
	return ""
}

// Messages returns a copy of the current message history.
func (c *Controller) Messages() []provider.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]provider.Message(nil), c.messages...)
}

// ReloadConfig reloads config from disk and refreshes the provider.
//
// Reading the config, loading the TTS engine, listing provider models, and
// connecting MCP servers all happen BEFORE c.mu is taken: they are slow (the
// TTS engine alone loads a model of hundreds of megabytes) and the old code
// held the controller lock across every one of them (ding-c79b784d). The new
// state is installed atomically afterwards; the resources it replaced are
// closed outside the lock.
func (c *Controller) ReloadConfig() error {
	release, err := c.tryBeginCurrentSessionMutation("reload config")
	if err != nil {
		return err
	}
	defer release()

	c.mu.Lock()
	configPath := c.configPath
	oldAgent := c.agentName
	ttsEnabled := c.ttsEnabled
	c.mu.Unlock()

	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	// Build the new speaker BEFORE closing the old one so a failure leaves
	// the working speaker installed (M13).
	speaker, spErr := newTTSSpeaker(cfg.TTS)
	if spErr != nil && ttsEnabled {
		return fmt.Errorf("re-initializing TTS speaker: %w", spErr)
	}
	if spErr != nil {
		// TTS is optional; log and continue without voice output.
		fmt.Fprintf(os.Stderr, "[zop] TTS initialization failed: %v\n", spErr)
	}

	// Resolve the agent the new config leaves us on before building the
	// runtime: building for a removed agent cannot work.
	newAgent := oldAgent
	if _, ok := cfg.Agents[newAgent]; !ok {
		newAgent = defaultAgentName(cfg)
	}

	rt, err := buildRuntime(context.Background(), cfg, configPath, newAgent)
	if err != nil {
		// Nothing was installed: the fresh speaker has no owner, so release it
		// instead of leaking a loaded engine.
		if speaker != nil {
			_ = speaker.Close()
		}
		return err
	}

	c.mu.Lock()
	oldSpeaker := c.speaker
	oldClients := c.installRuntimeLocked(rt)
	c.cfg = cfg
	c.agentName = newAgent
	if newAgent != oldAgent {
		c.stripAgentSuffixLocked(oldAgent)
	}
	c.speaker = speaker
	err = c.loadHistoryLocked()
	c.mu.Unlock()

	// Resources replaced by this reload are closed OUTSIDE the lock: closing an
	// MCP client tears down a child process and a speaker close can block.
	if oldSpeaker != nil {
		_ = oldSpeaker.Close()
	}
	closeMCPClients(oldClients)
	return err
}

// SetAgent updates the active agent and refreshes the provider.
//
// Sessions are stored per agent (<base>-<agent>), so an agent switch also
// re-points the session namespace: any suffix left over from the previous
// agent is stripped from the base and the history of the NEW agent's session
// is loaded (fresh if that agent has none). The previous agent's transcript
// stays in its own file untouched.
func (c *Controller) SetAgent(name string) error {
	release, err := c.tryBeginCurrentSessionMutation("switch agent")
	if err != nil {
		return err
	}
	defer release()

	c.mu.Lock()
	if _, ok := c.cfg.Agents[name]; !ok {
		c.mu.Unlock()
		return fmt.Errorf("agent %q not found in config", name)
	}
	if c.agentName == name {
		c.mu.Unlock()
		return nil
	}
	oldAgent := c.agentName
	cfg := cloneConfigLocked(c.cfg)
	configPath := c.configPath
	c.mu.Unlock()

	// Build the new agent's runtime outside the lock: it lists models and
	// connects MCP servers over the network (ding-c79b784d).
	rt, err := buildRuntime(context.Background(), cfg, configPath, name)
	if err != nil {
		return err
	}

	c.mu.Lock()
	oldClients := c.installRuntimeLocked(rt)
	c.agentName = name
	c.stripAgentSuffixLocked(oldAgent)
	err = c.loadHistoryLocked()
	c.mu.Unlock()

	closeMCPClients(oldClients)
	return err
}

// stripAgentSuffixLocked removes the given agent's suffix from sessionBase so
// the next session-name resolution lands in another agent's namespace instead
// of compounding suffixes ("chat-default" + agent "coder" must become
// "chat-coder", not "chat-default-coder"). It must be called with c.mu held.
func (c *Controller) stripAgentSuffixLocked(agent string) {
	if namer, changed := c.namerLocked().dropAgentSuffix(agent); changed {
		c.sessionBase = namer.base
	}
}

// TTSConfig returns the current TTS configuration.
func (c *Controller) TTSConfig() config.TTSConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.TTS
}

// DisableTTS disables text-to-speech by closing and nil-ing the speaker.
func (c *Controller) DisableTTS() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.speaker != nil {
		_ = c.speaker.Close()
	}
	c.speaker = nil
}

// ClearSession clears the session history on disk and in memory.
func (c *Controller) ClearSession() error {
	release, err := c.tryBeginCurrentSessionMutation("clear the current session")
	if err != nil {
		return err
	}
	defer release()

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sessionMgr != nil {
		if err := c.sessionMgr.Delete(c.sessionNameLocked()); err != nil {
			// Ignore "does not exist" since the session may only be in memory.
			if !errors.Is(err, chat.ErrNotExist) {
				return err
			}
		}
	}
	return c.resetMessagesLocked()
}

// ToolsEnabled returns whether tool calling is currently enabled.
func (c *Controller) ToolsEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.toolsEnabled
}

// SetToolsEnabled enables or disables tool calling for subsequent prompts.
func (c *Controller) SetToolsEnabled(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.toolsEnabled = enabled
	// Keep the in-memory config in step, or a config read/save round-trip
	// reports the previous value and a controller rebuild reverts the switch
	// (ding-b23101f9). Persisting it to disk is the caller's job.
	if c.cfg != nil {
		c.cfg.DisableTools = !enabled
	}
}

// ListSessions returns all available session names.
func (c *Controller) ListSessions() ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sessionMgr == nil {
		return nil, nil
	}
	return c.sessionMgr.List()
}

// applyAgentRuntime switches the provider runtime to another agent without
// changing session naming or loading history. SwitchSession uses it to restore
// the agent recorded on a session; the caller owns the session switch.
func (c *Controller) applyAgentRuntime(name string) error {
	c.mu.Lock()
	if _, ok := c.cfg.Agents[name]; !ok {
		c.mu.Unlock()
		return fmt.Errorf("agent %q not found in config", name)
	}
	if c.agentName == name {
		c.mu.Unlock()
		return nil
	}
	cfg := cloneConfigLocked(c.cfg)
	configPath := c.configPath
	c.mu.Unlock()

	// Build the new agent's runtime outside the lock: it lists models and
	// connects MCP servers over the network (ding-c79b784d).
	rt, err := buildRuntime(context.Background(), cfg, configPath, name)
	if err != nil {
		return err
	}

	c.mu.Lock()
	oldClients := c.installRuntimeLocked(rt)
	c.agentName = name
	err = c.refreshSystemPromptLocked()
	c.mu.Unlock()

	closeMCPClients(oldClients)
	return err
}

// SwitchSession switches to a different chat session, loading its history.
// A switch while a turn is streaming is refused with ErrSendInProgress: the
// in-flight turn owns the current transcript and would otherwise overwrite
// the transcript of the session being switched to.
//
// A session's metadata sidecar records the agent, provider and model it was
// last used with; switching applies those values so the header selectors show
// the session's own selection. A session without metadata keeps the current
// selection.
func (c *Controller) SwitchSession(name string) error {
	release, err := c.tryBeginCurrentSessionMutation("switch session")
	if err != nil {
		return err
	}
	defer release()

	c.mu.Lock()
	if c.sessionMgr == nil {
		c.mu.Unlock()
		return fmt.Errorf("session manager not available")
	}
	target := c.resolveSwitchTargetLocked(name)
	meta, metaErr := c.sessionMgr.GetMetadata(target)
	if metaErr != nil {
		fmt.Fprintf(os.Stderr, "[zop] could not read session metadata %q: %v\n", target, metaErr)
		meta = nil
	}
	c.mu.Unlock()

	if meta != nil {
		c.applySessionMetadata(meta)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.sessionBase = target
	return c.loadHistoryLocked()
}

// applySessionMetadata applies the selection stored on a session to the live
// controller. Values that no longer resolve are logged and skipped: a stale
// sidecar must not stop the user from opening the session.
func (c *Controller) applySessionMetadata(meta *chat.SessionMetadata) {
	if meta.Agent != "" {
		if err := c.applyAgentRuntime(meta.Agent); err != nil {
			fmt.Fprintf(os.Stderr, "[zop] session agent %q not applied: %v\n", meta.Agent, err)
		}
	}
	if meta.Provider != "" && meta.Provider != c.CurrentProviderName() {
		if err := c.SetProviderByName(meta.Provider); err != nil {
			fmt.Fprintf(os.Stderr, "[zop] session provider %q not applied: %v\n", meta.Provider, err)
		}
	}
	if meta.Model != "" && meta.Model != c.CurrentModelKey() {
		if err := c.SetModel(meta.Model); err != nil {
			fmt.Fprintf(os.Stderr, "[zop] session model %q not applied: %v\n", meta.Model, err)
		}
	}
}

// sessionSelection is the header selector state recorded on a session.
type sessionSelection struct {
	agent    string
	provider string
	model    string
}

// selectionLocked snapshots the active agent's selector values. Caller must
// hold c.mu.
func (c *Controller) selectionLocked() sessionSelection {
	sel := sessionSelection{agent: c.agentName, model: c.modelKey}
	if c.cfg != nil {
		if agent, err := c.cfg.GetAgent(c.agentName); err == nil {
			sel.provider = agent.Provider
		}
	}
	if sel.model == "" {
		sel.model = c.modelConfig.ModelID
	}
	return sel
}

// saveSessionSelection writes the selection into a session's metadata sidecar,
// preserving fields other tools stored there (CLI flags, TTS settings, ...).
func saveSessionSelection(mgr transcriptStore, name string, sel sessionSelection) error {
	if mgr == nil || name == "" {
		return nil
	}
	meta, err := mgr.GetMetadata(name)
	if err != nil {
		return err
	}
	if meta == nil {
		meta = &chat.SessionMetadata{}
	}
	meta.Agent = sel.agent
	meta.Provider = sel.provider
	meta.Model = sel.model
	return mgr.SaveMetadata(name, *meta)
}

// SaveSessionMetadata records the controller's active agent, provider and model
// on the named session's metadata sidecar. name must be the stored
// (agent-suffixed) session name, as returned by CurrentSession.
func (c *Controller) SaveSessionMetadata(name string) error {
	if name == "" {
		return nil
	}
	c.mu.Lock()
	mgr := c.sessionMgr
	sel := c.selectionLocked()
	c.mu.Unlock()
	return saveSessionSelection(mgr, name, sel)
}

// resolveSwitchTargetLocked resolves a switch target to its stored session
// name. An existing transcript or metadata sidecar under the given name wins,
// which lets a cross-agent session (whose file name carries another agent's
// suffix) be opened by its stored name. Caller must hold c.mu.
func (c *Controller) resolveSwitchTargetLocked(name string) string {
	if c.sessionKnownLocked(name) {
		return name
	}
	return c.resolveSessionNameLocked(name)
}

// ResetSession resets the controller to a fresh default session without
// deleting any existing session files. Used for "New chat".
func (c *Controller) ResetSession() error {
	release, err := c.tryBeginCurrentSessionMutation("reset the current session")
	if err != nil {
		return err
	}
	defer release()

	c.mu.Lock()
	defer c.mu.Unlock()

	c.sessionBase = defaultSessionName
	return c.resetMessagesLocked()
}

// ResolveSessionName returns the stored (agent-suffixed) form of a session
// name: an exact match on the active base (or its already-suffixed form)
// resolves to the current stored name; any other unsuffixed name gets the
// active agent suffix. Web handlers use this so folder assignments and last-
// session bookkeeping reference the same names the session files use.
func (c *Controller) ResolveSessionName(name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolveSessionNameLocked(name)
}

// resolveSessionNameLocked turns a caller-supplied session name into the
// stored file name. An existing file under the given name always wins, then
// the namer's rules apply. Caller must hold c.mu.
//
// The existence check is what keeps legacy sessions (saved before agent
// suffixing, under the bare name) working: the sidebar lists the file name,
// so delete, rename and switch receive "legacy" and must target legacy.json,
// not the legacy-<agent> name that never existed. Without it, delete silently
// swallowed the missing-file error and reported success while the file stayed.
func (c *Controller) resolveSessionNameLocked(name string) string {
	if c.sessionExistsLocked(name) {
		return name
	}
	return c.namerLocked().resolve(name)
}

// sessionExistsLocked reports whether a transcript file is stored under name.
// Caller must hold c.mu.
func (c *Controller) sessionExistsLocked(name string) bool {
	if c.sessionMgr == nil || name == "" {
		return false
	}
	ok, err := c.sessionMgr.Exists(name)
	return err == nil && ok
}

// sessionMetadataExistsLocked reports whether a metadata sidecar is stored
// under name. A metadata-only session (created but given no message yet) keeps
// its stored name across agent switches. Caller must hold c.mu.
func (c *Controller) sessionMetadataExistsLocked(name string) bool {
	if c.sessionMgr == nil || name == "" {
		return false
	}
	meta, err := c.sessionMgr.GetMetadata(name)
	return err == nil && meta != nil
}

// sessionKnownLocked reports whether either a transcript or a metadata sidecar
// pins name as a stored session name. Caller must hold c.mu.
func (c *Controller) sessionKnownLocked(name string) bool {
	return c.sessionExistsLocked(name) || c.sessionMetadataExistsLocked(name)
}

// RenameSession renames a session file from old to new.
//
// Session names are agent-suffixed internally (see sessionNameLocked): with an
// active agent "default", base "chat" is stored as "chat-default". Web UI
// callers pass either form, so both are resolved here; otherwise a rename of
// base "a" to "b" would leave saves going to "b-<agent>" while the renamed
// history lives in "b", forking the transcript across two files.
func (c *Controller) RenameSession(old, new string) error {
	// Renaming the active session re-points live controller state, so it must
	// not interleave with a streaming turn. Renaming any other session only
	// touches files and stays available during a send.
	if c.isCurrentSession(old) {
		release, err := c.tryBeginCurrentSessionMutation("rename the current session")
		if err != nil {
			return err
		}
		defer release()
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sessionMgr == nil {
		return fmt.Errorf("session manager not available")
	}

	// Resolve both names to their stored (suffixed) forms so subsequent
	// saves keep using one file.
	oldStored := c.resolveSessionNameLocked(old)
	newStored := c.resolveSessionNameLocked(new)
	// Whether this rename moves the ACTIVE session; read before the rename so
	// the check does not depend on state after the move.
	wasCurrent := oldStored == c.sessionNameLocked()
	if oldStored == newStored {
		// No-op rename to the same stored name; moving the file onto itself
		// would destroy the transcript.
		return nil
	}

	found, err := c.sessionMgr.Exists(oldStored)
	if err != nil {
		return err
	}
	if !found {
		if !wasCurrent {
			// Renaming a nonexistent session must not silently create the
			// target (Manager.Get returns empty, not an error, for missing
			// files), which produced duplicate sidebar entries.
			return fmt.Errorf("session %q %w", old, chat.ErrNotExist)
		}
		// Current but never persisted: re-point the base name only.
		c.sessionBase = new
		return nil
	}

	// One atomic file move (transcript and sidecar) instead of save-then-
	// delete, which could leave two copies or none after a crash. A rename
	// onto an existing name fails with chat.ErrExists instead of quietly
	// destroying the other session's transcript.
	if err := c.sessionMgr.Rename(oldStored, newStored); err != nil {
		return err
	}
	// Web callers pass either the base or the resolved (suffixed) current
	// session name as old; both mean "rename what is currently active".
	if wasCurrent || c.sessionBase == old {
		c.sessionBase = new
	}
	return nil
}

// DeleteSession deletes a specific session by name.
//
// Callers may pass either the base name or the stored (agent-suffixed) name:
// the name is resolved through resolveSessionNameLocked exactly like rename
// and switch do. Deleting the unresolved base name used to target a file that
// does not exist, swallow the ErrNotExist, and report success while the
// session survived.
//
// Deleting the active session while a turn is streaming is refused with
// ErrSendInProgress: the turn's commit would write the transcript back and
// resurrect the deleted file. Deleting any other session is a pure file
// operation and stays available.
func (c *Controller) DeleteSession(name string) error {
	if c.isCurrentSession(name) {
		release, err := c.tryBeginCurrentSessionMutation("delete the current session")
		if err != nil {
			return err
		}
		defer release()
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sessionMgr == nil {
		return fmt.Errorf("session manager not available")
	}
	if err := c.sessionMgr.Delete(c.resolveSessionNameLocked(name)); err != nil {
		// Ignore "does not exist" since the session may only be in memory.
		if !errors.Is(err, chat.ErrNotExist) {
			return err
		}
	}
	return nil
}

// CurrentSession returns the name of the current session.
func (c *Controller) CurrentSession() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionNameLocked()
}

// SaveCurrentSession persists the current message history to the current session.
func (c *Controller) SaveCurrentSession() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessionMgr == nil {
		return nil
	}
	// Session files never store the system prefix (see buildSystemMessagesLocked).
	name := c.sessionNameLocked()
	if err := c.sessionMgr.Save(name, zopengine.WithoutSystemMessages(c.messages)); err != nil {
		return err
	}
	if err := saveSessionSelection(c.sessionMgr, name, c.selectionLocked()); err != nil {
		fmt.Fprintf(os.Stderr, "[zop] warning: could not save session metadata: %v\n", err)
	}
	return nil
}

// buildSystemMessagesLocked builds the fresh system-role prefix of the
// in-memory transcript: the agent system prompt, the ZOP.md instructions, and
// the tool-use notice.
//
// These messages are NEVER written to a session file (see the commit closure in
// SendPrompt and SaveCurrentSession); they are rebuilt on every load and reset
// so that editing an agent's system prompt, or ZOP.md, applies to existing
// sessions instead of freezing the prompt captured at the first send.
func (c *Controller) buildSystemMessagesLocked() []provider.Message {
	var messages []provider.Message
	if c.systemPrompt != "" {
		messages = append(messages, provider.Message{Role: "system", Content: c.systemPrompt})
	}

	zopInstructions, err := config.LoadZopInstructions(c.configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not load ZOP.md: %v\n", err)
	} else if zopInstructions != "" {
		messages = append(messages, provider.Message{Role: "system", Content: zopInstructions})
	}

	if c.toolsEnabled {
		messages = append(messages, provider.Message{
			Role:    "system",
			Content: "You have access to tools. Use them ONLY when explicitly required by the user's request or necessary to fulfill it. If you can provide a high-quality response without tools, do so.",
		})
	}
	return messages
}

func (c *Controller) resetMessagesLocked() error {
	c.messages = c.buildSystemMessagesLocked()
	return nil
}

// SendPrompt sends a prompt to the provider and persists chat history.
// Prompt assembly, the tool-call loop, and round caps are owned by the shared
// engine package; this adapter supplies controller state, persistence hooks,
// and streaming wiring.
func (c *Controller) SendPrompt(ctx context.Context, prompt string, streamFunc func(string)) (string, error) {
	return c.SendPromptWithStatus(ctx, prompt, streamFunc, nil)
}

// SendPromptWithStatus is SendPrompt with an extra callback for transient
// progress notices (currently tool rounds). Notices are UI feedback only: they
// are never appended to the assistant text, so they are not shown as part of
// the reply, not read aloud by auto-TTS, and not persisted.
func (c *Controller) SendPromptWithStatus(ctx context.Context, prompt string, streamFunc func(string), statusFunc func(string)) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", nil
	}

	// Reject concurrent sends: interleaved sends snapshot/append/commit the
	// shared message history and would silently drop one caller's exchange.
	if !c.sendMu.TryLock() {
		return "", ErrSendInProgress
	}
	defer c.sendMu.Unlock()

	// Snapshot all mutable controller state once, up front, so template
	// resolution and completion cannot race agent/provider switches.
	c.mu.Lock()
	modelCfg := c.modelConfig
	prov := c.prov
	sessionMgr := c.sessionMgr
	sessionName := c.sessionNameLocked()
	configPath := c.configPath
	cfgSnap := cloneConfigLocked(c.cfg)
	agentName := c.agentName
	selection := c.selectionLocked()
	c.mu.Unlock()

	st := promptState{cfg: cfgSnap, configPath: configPath, agentName: agentName, modelCfg: modelCfg}
	tmplStr, err := st.userPromptTemplate()
	if err != nil {
		return "", err
	}
	finalPrompt, err := st.executeTemplate(tmplStr, prompt)
	if err != nil {
		return "", err
	}

	c.mu.Lock()
	registry := c.toolRegistry
	toolsEnabled := c.toolsEnabled
	base := append([]provider.Message(nil), c.messages...)
	c.mu.Unlock()

	// commit persists the transcript and syncs it into memory. The engine
	// calls it once with the assembled transcript (history + user message) and
	// once at turn end, matching the previous save points.
	//
	// The file always receives the turn: the snapshotted sessionName is where
	// this conversation belongs, even if the user has moved on. The in-memory
	// transcript is adopted ONLY while the controller still points at that same
	// session; after a switch the live state belongs to the new session and
	// must not be replaced by this turn's history.
	//
	// The write goes through the snapshotted transcriptStore seam, so a test can
	// drive the send path with a fake store instead of a filesystem.
	commit := func(messages []provider.Message) error {
		if sessionMgr != nil && sessionName != "" {
			// Strip the system-role messages: the file must never carry a
			// baked-in system prompt, or a reload would keep using the one
			// captured at the first send forever (ding-3739bb9e). The
			// in-memory transcript keeps the full prefix for the next send.
			if err := sessionMgr.Save(sessionName, zopengine.WithoutSystemMessages(messages)); err != nil {
				return err
			}
			if err := saveSessionSelection(sessionMgr, sessionName, selection); err != nil {
				fmt.Fprintf(os.Stderr, "[zop] warning: could not save session metadata: %v\n", err)
			}
		}
		c.mu.Lock()
		if c.sessionNameLocked() == sessionName {
			c.messages = messages
		}
		c.mu.Unlock()
		return nil
	}

	var turnUsage provider.Usage
	content, _, err := zopengine.Run(ctx, prov, registry, base, finalPrompt, zopengine.Options{
		Model:        modelCfg,
		Stream:       streamFunc != nil,
		StreamFunc:   streamFunc,
		ToolsEnabled: toolsEnabled,
		OnUserMessage: func(messages []provider.Message) error {
			if err := commit(messages); err != nil {
				return fmt.Errorf("saving user message: %w", err)
			}
			return nil
		},
		OnTurnEnd: commit,
		// A turn stopped mid-stream still commits: the engine appends the
		// partial assistant reply to the transcript before calling this, so
		// the user message is never left dangling and the text the user
		// watched survives a reload.
		OnTurnAborted: func(messages []provider.Message, _ error) error {
			return commit(messages)
		},
		Hooks: zopengine.Hooks{
			OnUsage: func(u provider.Usage) {
				turnUsage = turnUsage.Add(u)
			},
			OnToolRound: func() {
				// Report the round out of band. Writing a marker into the
				// stream put "[tool calling...]" inside the assistant
				// message text, where auto-TTS read it aloud.
				if statusFunc != nil {
					statusFunc("tool round")
				}
			},
		},
	})
	c.mu.Lock()
	if !turnUsage.IsZero() {
		if c.sessionUsage == nil {
			c.sessionUsage = make(map[string]provider.Usage)
		}
		key := c.resolveSessionNameLocked(sessionName)
		c.sessionUsage[key] = c.sessionUsage[key].Add(turnUsage)
	}
	c.mu.Unlock()
	if err != nil {
		// content carries the partial reply of an aborted turn (empty for
		// failures that produced no text); the caller still gets the error.
		return content, err
	}
	return content, nil
}

// SessionUsage returns the summed token counts reported for the current
// session, including turns from earlier in this process.
func (c *Controller) SessionUsage() provider.Usage {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessionUsage == nil {
		return provider.Usage{}
	}
	return c.sessionUsage[c.resolveSessionNameLocked(c.sessionBase)]
}

// Speak converts text to speech and plays it.
func (c *Controller) Speak(ctx context.Context, text string) error {
	c.mu.Lock()
	speaker := c.speaker
	c.mu.Unlock()

	if speaker == nil {
		return fmt.Errorf("voice output is not enabled")
	}
	return speaker.Speak(ctx, text)
}

// StreamAudio synthesizes text and streams raw PCM audio to w.
// It returns the sample rate (Hz) of the audio.
func (c *Controller) StreamAudio(ctx context.Context, text string, w io.Writer) (int, error) {
	c.mu.Lock()
	speaker := c.speaker
	c.mu.Unlock()

	if speaker == nil {
		return 0, fmt.Errorf("voice output is not enabled")
	}
	streamer, ok := speaker.(tts.AudioStreamer)
	if !ok {
		return 0, fmt.Errorf("speaker does not support streaming")
	}
	return streamer.StreamAudio(ctx, text, w)
}

// TTSStatus returns availability and configuration of the TTS engine.
// A non-nil speaker is not enough: builds without the "tts" tag install a
// do-nothing stub speaker, so availability must also require that the engine
// was compiled in (ding-f17d85db).
func (c *Controller) TTSStatus() (available bool, modelName string, speed float32, prebufferMS int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.speaker != nil && tts.IsBuiltIn() {
		available = true
	}
	speed = 1.0
	if c.cfg != nil {
		speed = c.cfg.TTS.Speed
		if speed <= 0 {
			speed = 1.0
		}
		prebufferMS = c.cfg.TTS.PrebufferMS
		modelName = c.cfg.TTS.ModelName
		if modelName == "" {
			modelName = c.cfg.TTS.PiperModel
		}
	}
	return
}

// TTSSampleRate returns the sample rate (Hz) the TTS engine streams at, or 0
// when voice output is unavailable or the engine cannot report its rate before
// synthesis starts. Callers that must configure an audio encoder up front use
// it instead of guessing, because models differ (ding-f17d85db).
func (c *Controller) TTSSampleRate() int {
	c.mu.Lock()
	speaker := c.speaker
	c.mu.Unlock()

	if speaker == nil || !tts.IsBuiltIn() {
		return 0
	}
	return tts.SampleRateOf(speaker)
}

// WaitSpeaker waits for voice output to finish.
func (c *Controller) WaitSpeaker() error {
	c.mu.Lock()
	speaker := c.speaker
	c.mu.Unlock()

	if speaker != nil {
		return speaker.Wait()
	}
	return nil
}

// Close releases controller resources: MCP clients, TTS speaker, and any other
// held state. It is idempotent and closes everything even if some resources
// fail.
//
// The resource handles are detached under c.mu and closed AFTER the lock is
// released: closing an MCP client tears down a child process, and a speaker
// close can block, so neither may run while other callers wait for controller
// state (ding-c79b784d).
func (c *Controller) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	clients := c.mcpClients
	c.mcpClients = nil
	speaker := c.speaker
	c.speaker = nil
	c.mu.Unlock()

	var firstErr error
	for _, client := range clients {
		if client == nil {
			continue
		}
		if err := client.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if speaker != nil {
		if err := speaker.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// loadHistoryLocked restores the transcript of the current session.
//
// Damaged session files are recovered (quarantined) inside chat.Manager.Get,
// which returns no error for them, so a corrupt file cannot fail controller
// construction: it just yields an empty history and a fresh transcript here.
// An error from Get therefore means a real filesystem problem.
func (c *Controller) loadHistoryLocked() error {
	if c.sessionMgr == nil {
		return c.resetMessagesLocked()
	}
	history, err := c.sessionMgr.Get(c.sessionNameLocked())
	if err != nil {
		return err
	}
	// Session files never contain system messages (they are stripped before
	// every save), so prepend a freshly built prefix instead of trusting the
	// file: prompt edits then apply to existing sessions. Legacy files that
	// still hold a system line are stripped, so the transcript never ends up
	// with two prefixes.
	c.messages = append(c.buildSystemMessagesLocked(), zopengine.WithoutSystemMessages(history)...)
	return nil
}

// namerLocked returns the session-naming rules for the current base name and
// agent. Caller must hold c.mu.
func (c *Controller) namerLocked() sessionNamer {
	return newSessionNamer(c.sessionBase, c.agentName)
}

// sessionNameLocked returns the stored (agent-suffixed) name of the current
// session. A legacy session whose bare base file exists (and whose suffixed
// twin does not) keeps being written to that file instead of forking into a
// second, empty session. Caller must hold c.mu.
func (c *Controller) sessionNameLocked() string {
	stored := c.namerLocked().stored()
	if c.sessionKnownLocked(stored) {
		return stored
	}
	base := c.namerLocked().validBase()
	if base != stored && c.sessionKnownLocked(base) {
		return base
	}
	return stored
}

func defaultAgentName(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	if _, ok := cfg.Agents["default"]; ok {
		return "default"
	}
	names := cfg.SortedAgentNames()
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// modelCacheDir returns the base directory for default model storage.
func modelCacheDir() string {
	if d, err := os.UserCacheDir(); err == nil {
		return d
	} else if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".cache")
	}
	return "."
}

// defaultWhisperModelPath returns the fallback path for the whisper model.
func defaultWhisperModelPath() string {
	return filepath.Join(modelCacheDir(), "zop", "whisper", defaultWhisperModelFilename)
}

// defaultTTSModelPath returns the fallback directory for TTS models.
func defaultTTSModelPath() string {
	return filepath.Join(modelCacheDir(), "zop", "tts")
}

func ensureWhisperModelPath() error {
	if _, ok := os.LookupEnv("ZOP_WHISPER_MODEL"); ok {
		return nil
	}
	return os.Setenv("ZOP_WHISPER_MODEL", defaultWhisperModelPath())
}

// CombineSystemMessages merges all system-role messages into a single
// leading system message. Kept as a wrapper for compatibility; the
// implementation lives in the shared engine package.
func CombineSystemMessages(messages []provider.Message) []provider.Message {
	return zopengine.CombineSystemMessages(messages)
}
