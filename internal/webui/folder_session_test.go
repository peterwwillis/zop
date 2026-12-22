package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// folderListing is the shape of GET /api/sessions that these tests assert on.
type folderListing struct {
	Current  string   `json:"current"`
	Sessions []string `json:"sessions"`
	Folders  []struct {
		Name     string   `json:"name"`
		Sessions []string `json:"sessions"`
	} `json:"folders"`
}

func listFolders(t *testing.T, srv *Server, cookie *http.Cookie) folderListing {
	t.Helper()
	rec := sessionRequest(t, srv, cookie, http.MethodGet, "/api/sessions", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listing folderListing
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listing))
	return listing
}

// sessionsIn returns the sessions listed under the named folder ("" is the
// ungrouped bucket).
func (l folderListing) sessionsIn(name string) []string {
	for _, f := range l.Folders {
		if f.Name == name {
			return f.Sessions
		}
	}
	return nil
}

// sessionFiles lists the transcript files on disk for the web user.
func sessionFiles(t *testing.T, srv *Server) []string {
	t.Helper()
	entries, err := os.ReadDir(userSessionDir(srv, "admin"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var files []string
	for _, e := range entries {
		files = append(files, e.Name())
	}
	return files
}

// Creating a chat from a folder (POST /api/sessions with a folder) must file it
// under that folder: in GET /api/sessions right away, in the folder store file
// on disk, and still there after a controller rebuild (reload/restart).
func TestSessionCreatedInFolderIsGroupedAndPersisted(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/folders", map[string]string{"name": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions",
		map[string]string{"name": "work-chat", "folder": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var created map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	stored := "work-chat-" + agent
	require.Equal(t, stored, created["session"])

	// Grouped under "work" at once, and not in the ungrouped bucket.
	listing := listFolders(t, srv, cookie)
	assert.Contains(t, listing.sessionsIn("work"), stored)
	assert.NotContains(t, listing.sessionsIn(""), stored)
	assert.Equal(t, stored, listing.Current)

	// Nothing was sent, so no session file may be left behind.
	assert.Empty(t, sessionFiles(t, srv), "an empty chat must not write a session file")

	// The assignment is in the folder store file on disk.
	data, err := os.ReadFile(srv.folderStore.path)
	require.NoError(t, err)
	var storedFile folderStoreFile
	require.NoError(t, json.Unmarshal(data, &storedFile))
	assert.Equal(t, "work", storedFile.Assignments[folderKey("admin", stored)])
	assert.Contains(t, storedFile.Folders["admin"], "work")

	// A controller rebuild (reload/restart) keeps the grouping.
	forgetController(t, srv, cookie)
	listing = listFolders(t, srv, cookie)
	assert.Contains(t, listing.sessionsIn("work"), stored)
	assert.NotContains(t, listing.sessionsIn(""), stored)
}

// After a message is sent in a folder chat, the transcript exists and the
// session stays grouped under its folder, including after a controller rebuild.
func TestSessionCreatedInFolderStaysGroupedAfterMessage(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()
	ctrl.SetProvider(&streamingMockProvider{content: "hello back"})

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions",
		map[string]string{"name": "chat", "folder": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored := "chat-" + agent
	require.Equal(t, stored, ctrl.CurrentSession())

	_, err := ctrl.SendPrompt(context.Background(), "hello", nil)
	require.NoError(t, err)
	require.FileExists(t, sessionFilePath(srv, "admin", stored))

	listing := listFolders(t, srv, cookie)
	assert.Contains(t, listing.sessionsIn("work"), stored)
	assert.Contains(t, listing.Sessions, stored)
	assert.NotContains(t, listing.sessionsIn(""), stored)

	forgetController(t, srv, cookie)
	listing = listFolders(t, srv, cookie)
	assert.Contains(t, listing.sessionsIn("work"), stored)
	assert.Contains(t, listing.Sessions, stored)
	assert.NotContains(t, listing.sessionsIn(""), stored)
}

// A chat created in a folder and abandoned without a message must not leave an
// empty session file behind, and its empty folder row goes away when the user
// starts another chat or switches away.
func TestAbandonedEmptyChatLeavesNoFileOrFolderRow(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions",
		map[string]string{"name": "chat", "folder": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored := "chat-" + agent
	require.Contains(t, listFolders(t, srv, cookie).sessionsIn("work"), stored)

	// "New chat" clears the chat the user never used.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/chat/clear", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, sessionFiles(t, srv), "clearing an unused chat must not write a session file")
	listing := listFolders(t, srv, cookie)
	assert.NotContains(t, listing.sessionsIn("work"), stored,
		"the abandoned chat stayed as an empty row in its folder")

	// Same when the user switches away instead of clearing.
	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions",
		map[string]string{"name": "second", "folder": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	second := "second-" + agent
	require.Contains(t, listFolders(t, srv, cookie).sessionsIn("work"), second)

	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/mobile/switch", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, listFolders(t, srv, cookie).sessionsIn("work"), second)
	assert.Empty(t, sessionFiles(t, srv), "switching away from an unused chat must not write a session file")
}

// Renaming a chat that was created in a folder but never sent keeps it in the
// folder under its new name (there is no transcript to move yet).
func TestFolderOnlyChatRenamesWithinFolder(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions",
		map[string]string{"name": "chat", "folder": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	oldStored := "chat-" + agent

	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions/"+oldStored+"/rename",
		map[string]string{"new_name": "renamed"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	newStored := "renamed-" + agent
	listing := listFolders(t, srv, cookie)
	assert.Contains(t, listing.sessionsIn("work"), newStored)
	assert.NotContains(t, listing.sessionsIn("work"), oldStored)
	assert.Equal(t, newStored, listing.Current)
	assert.Empty(t, sessionFiles(t, srv))
}

// ding-2ea951eb: deleting a folder must remove the folder and its assignments
// from the store file on disk, but keep the sessions assigned to it. They
// become ungrouped (listed under the "" bucket), survive a controller rebuild,
// and their transcript files are untouched.
func TestDeleteFolderKeepsSessionsUngrouped(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	ctrl := sessionController(t, srv, cookie)
	agent := ctrl.ActiveAgent()
	ctrl.SetProvider(&streamingMockProvider{content: "hello back"})

	rec := sessionRequest(t, srv, cookie, http.MethodPost, "/api/folders",
		map[string]string{"name": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = sessionRequest(t, srv, cookie, http.MethodPost, "/api/sessions",
		map[string]string{"name": "chat", "folder": "work"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored := "chat-" + agent

	// Give the session a real transcript on disk.
	_, err := ctrl.SendPrompt(context.Background(), "hello", nil)
	require.NoError(t, err)
	require.FileExists(t, sessionFilePath(srv, "admin", stored))
	listing := listFolders(t, srv, cookie)
	require.Contains(t, listing.sessionsIn("work"), stored)

	// Delete the folder through the API.
	rec = sessionRequest(t, srv, cookie, http.MethodDelete, "/api/folders/work", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The folder and assignment are gone from the persisted store file...
	data, err := os.ReadFile(srv.folderStore.path)
	require.NoError(t, err)
	var storedFile folderStoreFile
	require.NoError(t, json.Unmarshal(data, &storedFile))
	assert.NotContains(t, storedFile.Folders["admin"], "work")
	assert.NotContains(t, storedFile.Assignments, folderKey("admin", stored))

	// ...and reloading the store from disk confirms it.
	fs2, err := newFolderStore(srv.folderStore.path)
	require.NoError(t, err)
	assert.NotContains(t, fs2.ListFolders("admin"), "work")
	assert.Empty(t, fs2.GetFolder("admin", stored))

	// The session itself must not vanish: file on disk and ungrouped listing.
	require.FileExists(t, sessionFilePath(srv, "admin", stored), "deleting a folder must keep session transcripts")
	listing = listFolders(t, srv, cookie)
	assert.NotContains(t, listing.sessionsIn("work"), stored)
	assert.Empty(t, listing.sessionsIn("work"))
	assert.Contains(t, listing.sessionsIn(""), stored)
	assert.Contains(t, listing.Sessions, stored)
	assert.Equal(t, stored, listing.Current)

	// A controller rebuild (reload/restart) keeps the same ungrouped state.
	forgetController(t, srv, cookie)
	listing = listFolders(t, srv, cookie)
	assert.Empty(t, listing.sessionsIn("work"))
	assert.Contains(t, listing.sessionsIn(""), stored)
	assert.Contains(t, listing.Sessions, stored)
	require.FileExists(t, sessionFilePath(srv, "admin", stored))
}
