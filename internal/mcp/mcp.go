package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/peterwwillis/zop/internal/provider"
)

// Authorizer is an interface for authorizing tool calls.
type Authorizer interface {
	IsAllowed(toolName string, args string) bool
}

// Client is a wrapper around an MCP client.
type Client struct {
	mcpClient  *client.Client
	child      *childProcess
	serverInfo string
}

// NewClient creates a new MCP client that connects via stdio or SSE.
func NewClient(ctx context.Context, url string, command string, args ...string) (*Client, error) {
	var c *client.Client
	var err error
	var info string
	var child *childProcess

	if url != "" {
		c, err = client.NewSSEMCPClient(url)
		if err != nil {
			return nil, fmt.Errorf("creating sse mcp client: %w", err)
		}
		info = url
	} else if command != "" {
		// The stdio transport's own Close closes stdin and then Waits for the
		// subprocess. A server that ignores stdin EOF (for example a wrapper
		// script that sleeps past its teardown) would hang every Close. The
		// command hook lets us hold the child's process handle so Close can
		// kill it after a grace period (ding-fc914732).
		child = &childProcess{grace: 5 * time.Second}
		c, err = client.NewStdioMCPClientWithOptions(command, os.Environ(), args,
			transport.WithCommandFunc(child.commandFunc))
		if err != nil {
			return nil, fmt.Errorf("creating stdio mcp client: %w", err)
		}
		info = fmt.Sprintf("%s %v", command, args)
	} else {
		return nil, fmt.Errorf("either url or command must be provided for MCP client")
	}

	// From here on the client owns an open connection and possibly a child
	// process, so a failure must release it before returning.
	if err := startSession(ctx, c); err != nil {
		return nil, err
	}

	return &Client{
		mcpClient:  c,
		child:      child,
		serverInfo: info,
	}, nil
}

// childProcess holds the subprocess handle of a stdio MCP server so Close can
// kill it when a clean exit does not happen within the grace period.
type childProcess struct {
	mu    sync.Mutex
	grace time.Duration
	cmd   *exec.Cmd
}

// commandFunc is the WithCommandFunc hook: it builds the default command and
// keeps it here. The transport runs Start on the returned cmd, which fills
// cmd.Process; killAfterGrace reads it after Start has happened.
func (cp *childProcess) commandFunc(ctx context.Context, command string, env []string, args []string) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Env = env
	cp.mu.Lock()
	cp.cmd = cmd
	cp.mu.Unlock()
	return cmd, nil
}

// killAfterGrace terminates the child if it is still running after the grace
// period. It never reports the kill as an error: the caller is tearing down
// and the subprocess refusing to exit is a log-worthy nuisance, not a failure.
func (cp *childProcess) killAfterGrace() {
	cp.mu.Lock()
	cmd := cp.cmd
	cp.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	time.Sleep(cp.grace)
	// Best effort: the process may have exited cleanly in the meantime, and
	// Signal on an exited process just returns an error we ignore.
	_ = cmd.Process.Signal(syscall.SIGKILL)
}

// mcpSession is the part of *client.Client that NewClient drives. It is an
// interface so the failure paths can be tested with a fake that records Close.
type mcpSession interface {
	Start(ctx context.Context) error
	Initialize(ctx context.Context, req mcp.InitializeRequest) (*mcp.InitializeResult, error)
	Close() error
}

// startSession starts s and runs the MCP handshake. Every error return closes
// s: a failed Start or Initialize still leaves a live subprocess or an open
// connection behind, and the caller gets no client to close it with.
func startSession(ctx context.Context, s mcpSession) error {
	if err := s.Start(ctx); err != nil {
		s.Close()
		return fmt.Errorf("starting mcp client: %w", err)
	}

	initReq := mcp.InitializeRequest{
		Params: mcp.InitializeParams{
			ProtocolVersion: mcp.LATEST_PROTOCOL_VERSION,
			Capabilities:    mcp.ClientCapabilities{},
			ClientInfo: mcp.Implementation{
				Name:    "zop",
				Version: "0.1.0",
			},
		},
	}
	if _, err := s.Initialize(ctx, initReq); err != nil {
		s.Close()
		return fmt.Errorf("initializing mcp client: %w", err)
	}
	return nil
}

// ListTools returns the list of tools available on the MCP server.
func (c *Client) ListTools(ctx context.Context) ([]provider.Tool, error) {
	resp, err := c.mcpClient.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil, fmt.Errorf("listing tools: %w", err)
	}

	tools := make([]provider.Tool, 0, len(resp.Tools))
	for _, t := range resp.Tools {
		tools = append(tools, provider.Tool{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.InputSchema,
		})
	}
	return tools, nil
}

// ExecuteTool calls a tool on the MCP server.
func (c *Client) ExecuteTool(ctx context.Context, name string, args string) (string, error) {
	var params map[string]interface{}
	if err := json.Unmarshal([]byte(args), &params); err != nil {
		return "", fmt.Errorf("unmarshaling arguments: %w", err)
	}

	resp, err := c.mcpClient.CallTool(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      name,
			Arguments: params,
		},
	})
	if err != nil {
		return "", fmt.Errorf("calling tool: %w", err)
	}

	// Aggregate text content
	var output string
	for _, content := range resp.Content {
		if text, ok := content.(mcp.TextContent); ok {
			output += text.Text
		}
	}
	if resp.IsError {
		return output, fmt.Errorf("tool execution failed: %s", output)
	}
	return output, nil
}

// Close closes the connection to the MCP server.
//
// For a stdio server, the library close closes stdin and Waits for the child;
// a child that ignores stdin EOF would block forever, so the wait runs with a
// deadline and the child is killed once it passes (ding-fc914732).
func (c *Client) Close() error {
	if c.child != nil {
		go c.child.killAfterGrace()
	}
	return c.mcpClient.Close()
}

// ToolWrapper wraps an MCP tool into a tool.Definition.
type ToolWrapper struct {
	client     *Client
	name       string
	desc       string
	params     interface{}
	authorizer Authorizer
}

func (w *ToolWrapper) Name() string            { return w.name }
func (w *ToolWrapper) Description() string     { return w.desc }
func (w *ToolWrapper) Parameters() interface{} { return w.params }
func (w *ToolWrapper) Execute(ctx context.Context, args string) (string, error) {
	if w.authorizer != nil {
		if !w.authorizer.IsAllowed(w.name, args) {
			return "", fmt.Errorf("tool call %q is denied by tool policy", w.name)
		}
	}
	return w.client.ExecuteTool(ctx, w.name, args)
}

// WrapTools wraps all tools from an MCP client into tool definitions.
func WrapTools(ctx context.Context, c *Client, auth Authorizer) ([]*ToolWrapper, error) {
	resp, err := c.mcpClient.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil, err
	}
	wrappers := make([]*ToolWrapper, 0, len(resp.Tools))
	for _, t := range resp.Tools {
		wrappers = append(wrappers, &ToolWrapper{
			client:     c,
			name:       t.Name,
			desc:       t.Description,
			params:     t.InputSchema,
			authorizer: auth,
		})
	}
	return wrappers, nil
}
