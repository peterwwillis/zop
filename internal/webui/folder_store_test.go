package webui

import (
	"os"
	"path/filepath"
	"testing"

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
