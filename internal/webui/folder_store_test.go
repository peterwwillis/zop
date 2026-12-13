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

// Regression (ding-03a6308f): a store file holding the literal "null" loaded
// with a nil assignments map, so the next SetFolder - reachable from
// POST /api/sessions/{name}/move - panicked with "assignment to entry in nil
// map". The store must come up empty and usable instead.
func TestFolderStoreNullFileDoesNotPanic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "folders.json")
	require.NoError(t, os.WriteFile(path, []byte("null"), 0600))

	fs, err := newFolderStore(path)
	require.NoError(t, err)
	assert.Empty(t, fs.ListFolders("alice"))

	require.NotPanics(t, func() {
		assert.NoError(t, fs.SetFolder("alice", "work", "projects"))
	})
	assert.Equal(t, "projects", fs.GetFolder("alice", "work"))

	// The result must be persisted in a shape that reloads, not "null" maps.
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"assignments": null`)

	fs2, err := newFolderStore(path)
	require.NoError(t, err)
	assert.Equal(t, "projects", fs2.GetFolder("alice", "work"))
	assert.Equal(t, []string{"projects"}, fs2.ListFolders("alice"))
}

// A structured store may also carry a null map (written by an older save that
// serialised a nil map), keeping its folders. Both maps must be usable.
func TestFolderStoreNullAssignmentsWithFolders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "folders.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"assignments": null, "folders": {"alice": ["media"]}}`), 0600))

	fs, err := newFolderStore(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"media"}, fs.ListFolders("alice"))

	require.NotPanics(t, func() {
		assert.NoError(t, fs.SetFolder("alice", "work", "media"))
	})
	assert.Equal(t, "media", fs.GetFolder("alice", "work"))
}

// An empty (or whitespace-only) store file is not corrupt: it holds no data,
// so the store starts empty and the next save rewrites it.
func TestFolderStoreEmptyFileStartsEmpty(t *testing.T) {
	for _, content := range []string{"", "\n  \n"} {
		path := filepath.Join(t.TempDir(), "folders.json")
		require.NoError(t, os.WriteFile(path, []byte(content), 0600))

		fs, err := newFolderStore(path)
		require.NoError(t, err)
		assert.Empty(t, fs.ListFolders("alice"))

		require.NotPanics(t, func() {
			assert.NoError(t, fs.SetFolder("alice", "work", "projects"))
		})
		assert.Equal(t, "projects", fs.GetFolder("alice", "work"))
	}
}

// quarantinedStoreSuffix is the on-disk marker of a quarantined store file. It
// is spelled out here (rather than referring to the production constant) so the
// test states the contract a user sees on disk.
const quarantinedStoreSuffix = ".corrupt"

// A store file that is neither format is quarantined instead of failing the
// load: the damaged bytes are kept for inspection and the store starts empty.
func TestFolderStoreCorruptFileQuarantined(t *testing.T) {
	path := filepath.Join(t.TempDir(), "folders.json")
	const broken = `{"alice/work": `
	require.NoError(t, os.WriteFile(path, []byte(broken), 0600))

	fs, err := newFolderStore(path)
	require.NoError(t, err, "a corrupt folder store must not fail the caller's boot")
	assert.Empty(t, fs.ListFolders("alice"))

	kept, err := os.ReadFile(path + quarantinedStoreSuffix)
	require.NoError(t, err, "corrupt store bytes must be preserved")
	assert.Equal(t, broken, string(kept))
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err), "the corrupt store must be moved out of the way")

	// The store keeps working and rewrites a valid file.
	require.NotPanics(t, func() {
		assert.NoError(t, fs.SetFolder("alice", "work", "projects"))
	})
	fs2, err := newFolderStore(path)
	require.NoError(t, err)
	assert.Equal(t, "projects", fs2.GetFolder("alice", "work"))

	// A second damaged file must not overwrite the first quarantine.
	require.NoError(t, os.WriteFile(path, []byte("not json"), 0600))
	_, err = newFolderStore(path)
	require.NoError(t, err)
	quarantined, err := filepath.Glob(path + quarantinedStoreSuffix + "*")
	require.NoError(t, err)
	assert.Len(t, quarantined, 2, "every damaged store file must be preserved: %v", quarantined)
}

// The panic was reachable from POST /api/sessions/{name}/move, so guard the
// handler path end to end: with a "null" store on disk the move must succeed.
func TestSessionMoveWithNullFolderStore(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)

	// Reproduce the on-disk state that used to panic.
	require.NoError(t, os.WriteFile(srv.folderStore.path, []byte("null"), 0600))
	fs, err := newFolderStore(srv.folderStore.path)
	require.NoError(t, err)
	srv.folderStore = fs

	post := func(path string, body map[string]string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
		req.AddCookie(cookie)
		srv.ServeHTTP(rec, req)
		return rec
	}

	require.Equal(t, http.StatusOK, post("/api/sessions", map[string]string{"name": "movable"}).Code)
	rec := post("/api/sessions/movable/move", map[string]string{"folder": "projects"})
	require.Equal(t, http.StatusOK, rec.Code, "move must not panic: %s", rec.Body.String())

	assert.Contains(t, srv.folderStore.ListFolders("admin"), "projects")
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
