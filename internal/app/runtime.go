package app

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/mcp"
	"github.com/peterwwillis/zop/internal/provider"
	"github.com/peterwwillis/zop/internal/tool"
)

const (
	// defaultControllerBuildTimeout bounds controller construction. Building a
	// controller lists provider models and connects to every configured MCP
	// server over the network; without a bound a provider that accepts the
	// connection and never answers parks the build (and, in the web UI, the
	// boot single-flight every request for that session waits on) forever.
	defaultControllerBuildTimeout = 2 * time.Minute
	// mcpConnectTimeout bounds connecting to ONE MCP server and listing its
	// tools, so one dead server cannot consume the whole build budget.
	mcpConnectTimeout = 30 * time.Second
)

// providerRuntime is everything a controller derives from its config that
// needs I/O to build: the provider client, the resolved model, the system
// prompt, the tool registry, and the MCP clients behind it.
//
// Building a providerRuntime performs network I/O (model listing, MCP connect
// and list-tools) and can take seconds. It is therefore always built WITHOUT
// holding c.mu and installed afterwards with installRuntimeLocked, so readers
// of controller state never wait on the network (ding-c79b784d).
type providerRuntime struct {
	prov           provider.Provider
	providerConfig config.ProviderConfig
	modelConfig    config.ModelConfig
	modelKey       string
	systemPrompt   string
	toolRegistry   *tool.Registry
	toolsEnabled   bool
	mcpClients     []*mcp.Client
}

// buildRuntime derives the provider-dependent state for agentName from cfg.
// It must be called WITHOUT holding c.mu. cfg is read but never mutated, so
// callers pass a snapshot (cloneConfigLocked) when the live config can change
// concurrently.
//
// On error nothing is left open: any MCP client that connected before the
// failure is closed before returning.
func buildRuntime(ctx context.Context, cfg *config.Config, configPath, agentName string) (_ *providerRuntime, err error) {
	agent, err := cfg.GetAgent(agentName)
	if err != nil {
		return nil, err
	}

	prov, err := provider.New(agentName, cfg)
	if err != nil {
		return nil, err
	}

	provCfg, err := cfg.GetProvider(agent.Provider)
	if err != nil {
		return nil, err
	}

	// Resolve the configured model pattern against the provider's live model
	// list. A provider that cannot list models still resolves: ResolveModel
	// returns the configured entry unchanged when the list is empty.
	modelCfg, err := cfg.ResolveModel(agent.Model, listModelIDs(ctx, prov))
	if err != nil {
		return nil, err
	}

	systemPrompt, err := buildSystemPrompt(cfg, configPath, agentName, modelCfg)
	if err != nil {
		return nil, err
	}

	registry, toolsEnabled, clients, err := buildTools(ctx, cfg, agent)
	if err != nil {
		return nil, err
	}

	rt := &providerRuntime{
		prov:           prov,
		providerConfig: provCfg,
		modelConfig:    modelCfg,
		modelKey:       agent.Model,
		systemPrompt:   systemPrompt,
		toolRegistry:   registry,
		toolsEnabled:   toolsEnabled,
		mcpClients:     clients,
	}
	return rt, nil
}

// buildSystemPrompt resolves and renders the agent's system prompt for the
// given config snapshot.
func buildSystemPrompt(cfg *config.Config, configPath, agentName string, modelCfg config.ModelConfig) (string, error) {
	st := promptState{cfg: cfg, configPath: configPath, agentName: agentName, modelCfg: modelCfg}
	tmplStr, err := st.systemPrompt()
	if err != nil {
		return "", err
	}
	if tmplStr == "" {
		return "", nil
	}
	return st.executeTemplate(tmplStr, "")
}

// buildTools builds the tool registry for agent, connecting to every configured
// MCP server. It must be called WITHOUT holding c.mu (connecting spawns child
// processes and opens sockets). Clients that connect are returned to the caller,
// which owns closing them; a server that fails to connect is logged and skipped.
func buildTools(ctx context.Context, cfg *config.Config, agent config.AgentConfig) (*tool.Registry, bool, []*mcp.Client, error) {
	policy := cfg.ToolPolicy
	if agent.ToolPolicy != nil {
		policy = *agent.ToolPolicy
	}
	// The per-agent policy replaces the global one wholesale, allow_all included.
	toolsEnabled := !agent.DisableTools && !cfg.DisableTools && policy.ToolsAllowed()

	registry := tool.NewRegistry()
	pc, err := tool.NewPolicyChecker(policy)
	if err != nil {
		return nil, false, nil, fmt.Errorf("invalid tool policy: %w", err)
	}
	registry.Register(&tool.RunCommandTool{Policy: pc})

	checker, err := tool.NewPolicyChecker(policy)
	if err != nil {
		return nil, false, nil, fmt.Errorf("invalid tool policy: %w", err)
	}

	var clients []*mcp.Client
	for name, mcpCfg := range cfg.MCPServers {
		client, tools, cerr := connectMCPServer(ctx, name, mcpCfg, checker)
		if cerr != nil {
			fmt.Fprintf(os.Stderr, "Warning: %v\n", cerr)
			continue
		}
		clients = append(clients, client)
		for _, t := range tools {
			registry.Register(t)
		}
	}
	return registry, toolsEnabled, clients, nil
}

// connectMCPServer connects to one MCP server and lists its tools, bounded by
// mcpConnectTimeout. The client is closed on error, so a failed server never
// leaks a child process or connection.
func connectMCPServer(ctx context.Context, name string, mcpCfg config.MCPServerConfig, checker *tool.PolicyChecker) (*mcp.Client, []*mcp.ToolWrapper, error) {
	connectCtx, cancel := context.WithTimeout(ctx, mcpConnectTimeout)
	defer cancel()

	client, err := mcp.NewClient(connectCtx, mcpCfg.URL, mcpCfg.Command, mcpCfg.Args...)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to connect to MCP server %q: %w", name, err)
	}
	wrappers, err := mcp.WrapTools(connectCtx, client, checker)
	if err != nil {
		// The client connected but yielded no tools; close it so it does not
		// leak until the next reload or shutdown.
		_ = client.Close()
		return nil, nil, fmt.Errorf("failed to list tools for MCP server %q: %w", name, err)
	}
	return client, wrappers, nil
}

// listModelIDs returns the provider's model IDs, or nil when the provider
// cannot list them. Listing is best-effort: the caller resolves the configured
// model pattern with or without it.
func listModelIDs(ctx context.Context, prov provider.Provider) []string {
	if prov == nil {
		return nil
	}
	models, err := prov.ListModels(ctx)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	return ids
}

// installRuntimeLocked swaps in a new runtime and returns the MCP clients of
// the runtime it replaced. The CALLER must close the returned clients after
// releasing c.mu, because closing them tears down child processes and sockets.
func (c *Controller) installRuntimeLocked(rt *providerRuntime) []*mcp.Client {
	previous := c.mcpClients
	c.prov = rt.prov
	c.providerConfig = rt.providerConfig
	c.modelConfig = rt.modelConfig
	c.modelKey = rt.modelKey
	c.systemPrompt = rt.systemPrompt
	c.toolRegistry = rt.toolRegistry
	c.toolsEnabled = rt.toolsEnabled
	c.mcpClients = rt.mcpClients
	return previous
}

// closeMCPClients closes every client, ignoring individual failures (a client
// that already died has nothing left to release).
func closeMCPClients(clients []*mcp.Client) {
	for _, client := range clients {
		if client != nil {
			_ = client.Close()
		}
	}
}
