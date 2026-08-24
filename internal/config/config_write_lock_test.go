package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUpdateRawConcurrentNoLostUpdates simulates many users concurrently
// applying load-mutate-save cycles to the same config file. Under -race it
// verifies the write lock serializes the cycles; the final assertion verifies
// no user's update was lost.
func TestUpdateRawConcurrentNoLostUpdates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, WriteRaw(path, RawConfig{
		"agents": map[string]interface{}{
			"default": map[string]interface{}{"provider": "p", "model": "m"},
		},
	}))

	const users = 16
	var wg sync.WaitGroup
	for u := 0; u < users; u++ {
		wg.Add(1)
		go func(u int) {
			defer wg.Done()
			name := fmt.Sprintf("user-%02d", u)
			err := UpdateRaw(path, func(raw RawConfig) error {
				agents := raw.EnsureSection("agents")
				agents[name] = map[string]interface{}{
					"provider": "prov-" + name,
					"model":    "mod-" + name,
				}
				return nil
			})
			if err != nil {
				t.Errorf("UpdateRaw(%s): %v", name, err)
			}
		}(u)
	}
	wg.Wait()

	raw, err := LoadRaw(path)
	require.NoError(t, err)
	agents := raw.EnsureSection("agents")
	for u := 0; u < users; u++ {
		name := fmt.Sprintf("user-%02d", u)
		acfg, ok := agents[name].(map[string]interface{})
		require.True(t, ok, "lost update: agent %q missing after concurrent saves", name)
		assert.Equal(t, "prov-"+name, acfg["provider"])
	}
	// The pre-existing agent survived too.
	assert.Contains(t, agents, "default")
}

// TestUpdateRawErrorLeavesFileUntouched verifies a failing mutation function
// prevents any write.
func TestUpdateRawErrorLeavesFileUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, WriteRaw(path, RawConfig{
		"agents": map[string]interface{}{},
	}))
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	err = UpdateRaw(path, func(raw RawConfig) error {
		return fmt.Errorf("boom")
	})
	assert.Error(t, err)

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "failed UpdateRaw must not modify the file")
}

// TestConcurrentWriteRawAndReaders exercises full-file writes racing with
// LoadRaw readers. Full-file replacement is inherently last-writer-wins, so
// only file validity (parseable TOML) is asserted - under -race this also
// guards against torn/interleaved writes.
func TestConcurrentWriteRawAndReaders(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, WriteRaw(path, RawConfig{"key": "v0"}))

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_ = WriteRaw(path, RawConfig{"key": fmt.Sprintf("v%d", i)})
		}(i)
		go func() {
			defer wg.Done()
			if _, err := LoadRaw(path); err != nil && !os.IsNotExist(err) {
				t.Errorf("LoadRaw: %v", err)
			}
		}()
	}
	wg.Wait()

	raw, err := LoadRaw(path)
	require.NoError(t, err)
	assert.Contains(t, raw, "key")
}
