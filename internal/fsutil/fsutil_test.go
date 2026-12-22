package fsutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.json")

	require.NoError(t, WriteFileAtomic(path, []byte("first"), 0600))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "first", string(data))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())

	// Overwrite replaces content atomically.
	require.NoError(t, WriteFileAtomic(path, []byte("second"), 0600))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "second", string(data))

	// No temp files are left behind.
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "data.json", entries[0].Name())

	// Writing into a missing directory fails cleanly.
	err = WriteFileAtomic(filepath.Join(dir, "missing", "x"), []byte("y"), 0600)
	assert.Error(t, err)
}

func TestWriteFileAtomicRenameFailureLeavesTargetIntact(t *testing.T) {
	dir := t.TempDir()
	// A non-empty directory at the target path makes the final rename fail
	// (root-proof: unlike permission bits, rename(2) still refuses).
	target := filepath.Join(dir, "blocker")
	require.NoError(t, os.MkdirAll(filepath.Join(target, "inner"), 0700))

	err := WriteFileAtomic(target, []byte("new"), 0600)
	assert.Error(t, err, "rename over a non-empty directory must fail")

	// The target is untouched and no temp files are left behind.
	info, statErr := os.Stat(target)
	require.NoError(t, statErr)
	assert.True(t, info.IsDir())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}
