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

	// Initially empty
	require.Empty(t, fs.ListFolders())
	require.Empty(t, fs.GetFolder("sess1"))
	require.Empty(t, fs.ListByFolder())

	// Set folders
	require.NoError(t, fs.SetFolder("sess1", "folder-a"))
	require.NoError(t, fs.SetFolder("sess2", "folder-a"))
	require.NoError(t, fs.SetFolder("sess3", "folder-b"))

	require.Equal(t, "folder-a", fs.GetFolder("sess1"))
	require.Equal(t, "folder-b", fs.GetFolder("sess3"))

	folders := fs.ListFolders()
	require.Len(t, folders, 2)
	require.Contains(t, folders, "folder-a")
	require.Contains(t, folders, "folder-b")

	byFolder := fs.ListByFolder()
	require.Len(t, byFolder["folder-a"], 2)
	require.Len(t, byFolder["folder-b"], 1)

	// Delete folder mapping
	require.NoError(t, fs.SetFolder("sess1", ""))
	require.Empty(t, fs.GetFolder("sess1"))

	// Rename folder
	require.NoError(t, fs.RenameFolder("folder-b", "folder-c"))
	require.Equal(t, "folder-c", fs.GetFolder("sess3"))

	// Delete folder
	require.NoError(t, fs.DeleteFolder("folder-a"))
	require.Empty(t, fs.GetFolder("sess2"))

	// Persistence
	fs2, err := newFolderStore(path)
	require.NoError(t, err)
	require.Equal(t, "folder-c", fs2.GetFolder("sess3"))
	require.Empty(t, fs2.GetFolder("sess1"))
}

func TestFolderStoreLoadErrors(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "bad.json")
	require.NoError(t, os.WriteFile(path, []byte("not json"), 0600))
	_, err := newFolderStore(path)
	require.Error(t, err)
}
