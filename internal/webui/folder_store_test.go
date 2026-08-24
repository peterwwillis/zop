package webui

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFolderStore(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "folders.json")

	fs, err := newFolderStore(path)
	require.NoError(t, err)
	const user = "alice"

	// Initially empty
	require.Empty(t, fs.ListFolders(user))
	require.Empty(t, fs.GetFolder(user, "sess1"))
	require.Empty(t, fs.ListByFolder(user))

	// Set folders
	require.NoError(t, fs.SetFolder(user, "sess1", "folder-a"))
	require.NoError(t, fs.SetFolder(user, "sess2", "folder-a"))
	require.NoError(t, fs.SetFolder(user, "sess3", "folder-b"))

	require.Equal(t, "folder-a", fs.GetFolder(user, "sess1"))
	require.Equal(t, "folder-b", fs.GetFolder(user, "sess3"))

	folders := fs.ListFolders(user)
	require.Len(t, folders, 2)
	require.Contains(t, folders, "folder-a")
	require.Contains(t, folders, "folder-b")

	byFolder := fs.ListByFolder(user)
	require.Len(t, byFolder["folder-a"], 2)
	require.Len(t, byFolder["folder-b"], 1)

	// Delete folder mapping
	require.NoError(t, fs.SetFolder(user, "sess1", ""))
	require.Empty(t, fs.GetFolder(user, "sess1"))

	// Delete folder
	require.NoError(t, fs.DeleteFolder(user, "folder-a"))
	require.Empty(t, fs.GetFolder(user, "sess2"))

	// Persistence
	require.NoError(t, fs.SetFolder(user, "sess3", "folder-c"))
	fs2, err := newFolderStore(path)
	require.NoError(t, err)
	require.Equal(t, "folder-c", fs2.GetFolder(user, "sess3"))
	require.Empty(t, fs2.GetFolder(user, "sess1"))
}

func TestFolderStorePerUserIsolation(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "folders.json")

	fs, err := newFolderStore(path)
	require.NoError(t, err)

	// Same session name for two users maps independently.
	require.NoError(t, fs.SetFolder("alice", "work", "personal"))
	require.NoError(t, fs.SetFolder("bob", "work", "projects"))

	require.Equal(t, "personal", fs.GetFolder("alice", "work"))
	require.Equal(t, "projects", fs.GetFolder("bob", "work"))

	require.Equal(t, []string{"personal"}, fs.ListFolders("alice"))
	require.Equal(t, []string{"projects"}, fs.ListFolders("bob"))

	byAlice := fs.ListByFolder("alice")
	require.Len(t, byAlice["personal"], 1)
	_, hasProjects := byAlice["projects"]
	require.False(t, hasProjects, "alice must not see bob's folder assignments")

	// Deleting a folder only affects the owning user.
	require.NoError(t, fs.DeleteFolder("alice", "personal"))
	require.Empty(t, fs.GetFolder("alice", "work"))
	require.Equal(t, "projects", fs.GetFolder("bob", "work"))
}

func TestFolderStoreLoadErrors(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "bad.json")
	require.NoError(t, os.WriteFile(path, []byte("not json"), 0600))
	_, err := newFolderStore(path)
	require.Error(t, err)
}

// M20: POST /api/folders must persist the folder, not just echo it back.
func TestCreateFolderPersists(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "folders.json")

	fs, err := newFolderStore(path)
	require.NoError(t, err)

	require.NoError(t, fs.CreateFolder("alice", "brand-new"))
	assert.Contains(t, fs.ListFolders("alice"), "brand-new")

	// Survives a reload from disk.
	fs2, err := newFolderStore(path)
	require.NoError(t, err)
	assert.Contains(t, fs2.ListFolders("alice"), "brand-new")
}

// M19/M20 regression guard: legacy flat-map folder stores load cleanly and
// keep their assignments visible under the new nested format.
func TestFolderStoreLegacyFormatLoad(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "folders.json")
	legacy := `{"alice/work": "projects", "bob/play": "games"}`
	require.NoError(t, os.WriteFile(path, []byte(legacy), 0600))

	fs, err := newFolderStore(path)
	require.NoError(t, err)
	assert.Equal(t, "projects", fs.GetFolder("alice", "work"))
	assert.Equal(t, "games", fs.GetFolder("bob", "play"))
	assert.Equal(t, []string{"projects"}, fs.ListFolders("alice"))

	// A save migrates the file to the structured format while keeping data.
	require.NoError(t, fs.CreateFolder("bob", "media"))
	fs2, err := newFolderStore(path)
	require.NoError(t, err)
	assert.Equal(t, "projects", fs2.GetFolder("alice", "work"))
	assert.Contains(t, fs2.ListFolders("bob"), "media")
}

func TestCreateFolderEndpointPersists(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	body, _ := json.Marshal(map[string]string{"name": "my-folder"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/folders", bytes.NewReader(body))
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// The folder shows up in listings...
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/folders", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Folders []string `json:"folders"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Contains(t, resp.Folders, "my-folder")

	// ...and is persisted to the store on disk.
	fs2, err := newFolderStore(srv.folderStore.path)
	require.NoError(t, err)
	assert.Contains(t, fs2.ListFolders("admin"), "my-folder")
}

// Regression (ding-d0f9be7d): renaming a session that belongs to a folder
// must reassign the folder entry under the session's STORED (agent-suffixed)
// name. Recording the raw request name made the sidebar list a phantom
// transcript that did not exist on disk, alongside the real one.
func TestSessionRenameReassignsFolderUnderStoredName(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	do := func(method, path string, body map[string]string) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, rd)
		req.AddCookie(cookie)
		srv.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s %s: %s", method, path, rec.Body.String())
		return rec
	}

	// Create a session and move it into a folder.
	do(http.MethodPost, "/api/sessions", map[string]string{"name": "work-session"})
	do(http.MethodPost, "/api/sessions/work-session/move", map[string]string{"folder": "projects"})

	// Rename it.
	do(http.MethodPost, "/api/sessions/work-session/rename", map[string]string{"new_name": "renamed"})

	// The listing must show exactly one item for the renamed session: no raw-
	// named phantom next to the stored (suffixed) file.
	rec := do(http.MethodGet, "/api/sessions", nil)
	var resp struct {
		Current string `json:"current"`
		Folders []struct {
			Name     string   `json:"name"`
			Sessions []string `json:"sessions"`
		} `json:"folders"`
		Sessions []string `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	count := 0
	for _, f := range resp.Folders {
		for _, sess := range f.Sessions {
			if strings.Contains(sess, "renamed") {
				count++
				assert.True(t, strings.HasPrefix(sess, "renamed"), "entry should carry the agent suffix: %q", sess)
			}
		}
	}
	for _, sess := range resp.Sessions {
		if strings.Contains(sess, "renamed") {
			count++
		}
	}
	assert.Equal(t, 1, count, "expected exactly one sidebar entry for the renamed session, got %+v", resp)
}
