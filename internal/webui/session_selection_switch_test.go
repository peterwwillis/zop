package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/peterwwillis/zop/internal/chat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Per-session agent/provider/model (ding-7be19635) ─────────────────────
//
// The header selectors are per session: switching applies the session's stored
// selection and GET /api/config (and /api/sessions) reports it, while changing
// a selector records the choice in that session's metadata sidecar.

func sessionSelectionConfigTOML(srvA, srvB string) string {
	return fmt.Sprintf(`
[agents.default]
provider = "provA"
model = "fast"

[agents.coder]
provider = "provB"
model = "slow"

[providers.provA]
engine = "openai"
base_url = "%s"

[providers.provB]
engine = "openai"
base_url = "%s"

[models.fast]
model_id = "model-[ab]"
match_mode = "regex"

[models.slow]
model_id = "slow-id"
`, srvA, srvB)
}

func newSessionSelectionServer(t *testing.T) *Server {
	t.Helper()
	srvA := fakeModelsEndpoint(t, "model-a")
	srvB := fakeModelsEndpoint(t, "model-b", "slow-id")
	return newTestServerWithConfig(t, sessionSelectionConfigTOML(srvA.URL, srvB.URL))
}

type configSelection struct {
	ActiveAgent     string `json:"active_agent"`
	CurrentProvider string `json:"current_provider"`
	CurrentModel    string `json:"current_model"`
	CurrentModelKey string `json:"current_model_key"`
}

func readConfigSelection(t *testing.T, srv *Server, cookie *http.Cookie) configSelection {
	t.Helper()
	rec := getAPI(t, srv, cookie, "/api/config")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var sel configSelection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sel))
	return sel
}

func readSessionMetadataFile(t *testing.T, srv *Server, stored string) chat.SessionMetadata {
	t.Helper()
	path := filepath.Join(userSessionDir(srv, "admin"), stored+".meta.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err, "metadata sidecar missing for %q", stored)
	var meta chat.SessionMetadata
	require.NoError(t, json.Unmarshal(data, &meta))
	return meta
}

func writeTranscript(t *testing.T, srv *Server, stored string) {
	t.Helper()
	dir := userSessionDir(srv, "admin")
	require.NoError(t, os.MkdirAll(dir, 0700))
	line := `{"role":"user","content":"hello from ` + stored + `"}` + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, stored+".json"), []byte(line), 0600))
}

// Two sessions with different agents/providers/models: switching between them
// applies each session's stored values to the controller and to /api/config.
func TestSessionSwitchAppliesStoredSelection(t *testing.T) {
	srv := newSessionSelectionServer(t)
	cookie := login(t, srv)

	// Session A under the default agent.
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions", map[string]string{"name": "alpha"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	writeTranscript(t, srv, "alpha-default")
	postSwitch(t, srv, cookie, "/api/model/switch", map[string]string{"model": "fast"})

	// Session B is created under the default agent, then the user switches to
	// the coder agent and picks provB/slow while in it.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions", map[string]string{"name": "beta"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	writeTranscript(t, srv, "beta-coder")
	postSwitch(t, srv, cookie, "/api/agent/switch", map[string]string{"agent": "coder"})
	postSwitch(t, srv, cookie, "/api/provider/switch", map[string]string{"provider": "provB"})
	postSwitch(t, srv, cookie, "/api/model/switch", map[string]string{"model": "slow"})

	betaMeta := readSessionMetadataFile(t, srv, "beta-coder")
	assert.Equal(t, "coder", betaMeta.Agent, "agent choice must be written to the session sidecar")
	assert.Equal(t, "provB", betaMeta.Provider, "provider choice must be written to the session sidecar")
	assert.Equal(t, "slow", betaMeta.Model, "model choice must be written to the session sidecar")

	// Switch to session A: the header selectors must show A's selection.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/alpha-default/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sel := readConfigSelection(t, srv, cookie)
	assert.Equal(t, "default", sel.ActiveAgent)
	assert.Equal(t, "provA", sel.CurrentProvider)
	assert.Equal(t, "fast", sel.CurrentModelKey)
	assert.Equal(t, "model-a", sel.CurrentModel)

	alphaMeta := readSessionMetadataFile(t, srv, "alpha-default")
	assert.Equal(t, "default", alphaMeta.Agent)
	assert.Equal(t, "provA", alphaMeta.Provider)
	assert.Equal(t, "fast", alphaMeta.Model)

	// GET /api/sessions reports the same current selector values.
	rec = sessionRequest(t, srv, cookie, http.MethodGet, "/api/sessions", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listing struct {
		ActiveAgent     string `json:"active_agent"`
		CurrentProvider string `json:"current_provider"`
		CurrentModelKey string `json:"current_model_key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listing))
	assert.Equal(t, "default", listing.ActiveAgent)
	assert.Equal(t, "provA", listing.CurrentProvider)
	assert.Equal(t, "fast", listing.CurrentModelKey)

	// Switch back to session B: the coder/provB/slow selection is restored.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/beta-coder/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sel = readConfigSelection(t, srv, cookie)
	assert.Equal(t, "coder", sel.ActiveAgent)
	assert.Equal(t, "provB", sel.CurrentProvider)
	assert.Equal(t, "slow", sel.CurrentModelKey)
	assert.Equal(t, "slow-id", sel.CurrentModel)
}

// A model picked in one session must survive switching away and back, even
// after another session picked a different model.
func TestSessionSwitchRestoresLatestPickedModel(t *testing.T) {
	srv := newSessionSelectionServer(t)
	cookie := login(t, srv)

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions", map[string]string{"name": "one"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	writeTranscript(t, srv, "one-default")
	postSwitch(t, srv, cookie, "/api/model/switch", map[string]string{"model": "slow"})

	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions", map[string]string{"name": "two"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	writeTranscript(t, srv, "two-default")
	postSwitch(t, srv, cookie, "/api/model/switch", map[string]string{"model": "fast"})

	secondMeta := readSessionMetadataFile(t, srv, "two-default")
	assert.Equal(t, "fast", secondMeta.Model)
	assert.Equal(t, "default", secondMeta.Agent)

	// Back to session one: slow is restored.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/one-default/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sel := readConfigSelection(t, srv, cookie)
	assert.Equal(t, "slow", sel.CurrentModelKey, "session one must restore the model chosen while in it")
	assert.Equal(t, "slow-id", sel.CurrentModel)

	// And back to session two: fast is still there.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/two-default/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sel = readConfigSelection(t, srv, cookie)
	assert.Equal(t, "fast", sel.CurrentModelKey, "session two must keep its own model")
	assert.Equal(t, "model-a", sel.CurrentModel)
}

// A new session with no metadata uses the current/default selection.
func TestNewSessionWithoutMetadataUsesCurrentSelection(t *testing.T) {
	srv := newSessionSelectionServer(t)
	cookie := login(t, srv)

	postSwitch(t, srv, cookie, "/api/model/switch", map[string]string{"model": "slow"})
	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions", map[string]string{"name": "fresh"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	sel := readConfigSelection(t, srv, cookie)
	assert.Equal(t, "default", sel.ActiveAgent)
	assert.Equal(t, "provA", sel.CurrentProvider)
	assert.Equal(t, "slow", sel.CurrentModelKey, "a session without metadata keeps the current selection")
}
