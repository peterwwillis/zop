package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// controllerRequest builds an authenticated controller request for token.
func controllerRequest(token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
	return req
}

// TestShutdownReleasesControllersAndRefusesNewBuilds guards the shutdown order
// fixed in ding-c79b784d: Shutdown drains the HTTP server first, then releases
// every controller, and no controller may be built or published afterwards. A
// build that published into the already-drained map was never closed, leaking a
// TTS engine plus its MCP child processes.
func TestShutdownReleasesControllersAndRefusesNewBuilds(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	_, err := srv.getUserController(controllerRequest(cookie.Value))
	require.NoError(t, err)

	srv.ctrls.mu.Lock()
	require.Len(t, srv.ctrls.controllers, 1, "the session should own one controller")
	srv.ctrls.mu.Unlock()

	// No HTTP server was started by newTestServer, so this exercises the
	// controller-release half of Shutdown.
	require.NoError(t, srv.Shutdown(context.Background()))

	srv.ctrls.mu.Lock()
	remaining := len(srv.ctrls.controllers)
	srv.ctrls.mu.Unlock()
	require.Zero(t, remaining, "Shutdown must release every per-session controller")

	_, err = srv.getUserController(controllerRequest(cookie.Value))
	require.ErrorIs(t, err, errServerShuttingDown,
		"a shutting-down server must not build a controller nobody will close")
}
