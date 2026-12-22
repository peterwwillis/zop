package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/mcp"
	"github.com/peterwwillis/zop/internal/tool"
)

// mcpConnectTimeout bounds the start/handshake of one MCP server. Without it a
// server that starts but never answers the protocol handshake hangs the whole
// CLI with no output at all; with it the server is reported and skipped.
//
// It bounds the handshake, not the release: mcp-go closes a failed client by
// closing its stdin and waiting for the child to exit, so a server that
// ignores EOF still holds the CLI until it exits by itself. Bounding that
// needs a change in internal/mcp (kill the child), not here.
const mcpConnectTimeout = 30 * time.Second

// connectMCPServers connects every configured MCP server, registers the tools
// it offers in registry and returns a function that closes all the clients it
// opened. Callers must call that function when the run ends: the clients own
// child processes and connections that would otherwise outlive the command
// (ding-6611b6ff).
//
// A server that cannot be reached is reported on errOut and skipped. The
// warning is printed even without --verbose: a configured server that silently
// contributes no tools is indistinguishable from one that was never
// configured, and that is the confusing case.
func connectMCPServers(errOut io.Writer, servers map[string]config.MCPServerConfig, registry *tool.Registry, auth mcp.Authorizer, verbose bool) func() {
	var clients []*mcp.Client

	closeAll := func() {
		for _, c := range clients {
			_ = c.Close()
		}
	}

	names := sortedKeys(servers)
	for _, name := range names {
		server := servers[name]

		ctx, cancel := context.WithTimeout(context.Background(), mcpConnectTimeout)
		client, err := mcp.NewClient(ctx, server.URL, server.Command, server.Args...)
		if err != nil {
			cancel()
			fmt.Fprintf(errOut, "[zop] warning: mcp server %q unavailable: %v\n", name, err)
			continue
		}

		wrappers, werr := mcp.WrapTools(ctx, client, auth)
		cancel()
		if werr != nil {
			// The handshake worked but the tool list did not: release the
			// client now rather than leak it (and its child process) for the
			// rest of the run.
			_ = client.Close()
			fmt.Fprintf(errOut, "[zop] warning: mcp server %q unavailable: %v\n", name, werr)
			continue
		}

		clients = append(clients, client)
		for _, w := range wrappers {
			registry.Register(w)
		}
		if verbose {
			fmt.Fprintf(errOut, "[zop] mcp server %q connected (%d tools)\n", name, len(wrappers))
		}
	}

	if verbose {
		fmt.Fprintf(errOut, "[zop] mcp: %d of %d servers connected, %d tools available\n",
			len(clients), len(servers), len(registry.List()))
	}

	return closeAll
}
