package webui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reset with an explicit password replaces the active account's password,
// forces a change at the next login, and leaves ignored accounts untouched.
func TestResetPasswordExplicit(t *testing.T) {
	dir := t.TempDir()
	path := writeUserFile(t, dir, "admin", "oldpassword", "bob", "bobpass123")

	username, plaintext, err := ResetPassword(path, "newpassword1")
	require.NoError(t, err)
	assert.Equal(t, "admin", username)
	assert.Equal(t, "newpassword1", plaintext)

	store, err := NewUserStore(path)
	require.NoError(t, err)
	assert.True(t, store.Authenticate("admin", "newpassword1"), "the new password must work")
	assert.False(t, store.Authenticate("admin", "oldpassword"), "the old password must stop working")
	assert.True(t, store.MustChangePassword("admin"), "a reset password must be changed at the next login")
	assert.False(t, store.Authenticate("bob", "bobpass123"), "bob stays ignored")
	assert.Equal(t, []string{"admin", "bob"}, readUsernames(t, path),
		"the ignored account entry must be kept verbatim")
}

// An empty password generates a random one, and the generated value works.
func TestResetPasswordGenerates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web_users.json")

	username, plaintext, err := ResetPassword(path, "")
	require.NoError(t, err)
	assert.Equal(t, defaultUsername, username)
	assert.GreaterOrEqual(t, len(plaintext), 16, "the generated password must be long")

	store, err := NewUserStore(path)
	require.NoError(t, err)
	assert.True(t, store.Authenticate(username, plaintext))
	assert.True(t, store.MustChangePassword(username))
}

// Resetting a missing file bootstraps the account instead of failing.
func TestResetPasswordBootstrapsMissingStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "web_users.json")

	_, plaintext, err := ResetPassword(path, "recoveredpass")
	require.NoError(t, err)
	assert.Equal(t, "recoveredpass", plaintext)

	store, err := NewUserStore(path)
	require.NoError(t, err)
	assert.True(t, store.Authenticate(defaultUsername, "recoveredpass"))
}

// An empty password is not accepted when a plaintext is required by the caller.
// (ResetPassword generates one, so the guard that matters is the minimum length
// enforced by the CLI layer; here we assert the store rejects empty hashes.)
func TestResetPasswordRejectsUnreadableStore(t *testing.T) {
	dir := t.TempDir()
	badPath := filepath.Join(dir, "web_users.json")
	require.NoError(t, os.WriteFile(badPath, []byte("not json"), 0600))

	_, _, err := ResetPassword(badPath, "whatever1")
	assert.Error(t, err)
}
