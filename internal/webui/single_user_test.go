package webui

// Tests for the single-user web model (ding-e8b888a0).
//
// The web UI serves ONE account. An existing web_users.json that holds several
// accounts must keep working: the administrator stays active, the other
// accounts are ignored (they cannot log in) and their entries are never
// deleted from the file.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// writeUserFile writes a web_users.json holding one account per
// username/password pair, in argument order, and returns its path.
func writeUserFile(t *testing.T, dir string, accounts ...string) string {
	t.Helper()
	require.Zero(t, len(accounts)%2, "accounts must be username/password pairs")

	users := make([]*User, 0, len(accounts)/2)
	for i := 0; i < len(accounts); i += 2 {
		hash, err := bcrypt.GenerateFromPassword([]byte(accounts[i+1]), bcryptCost)
		require.NoError(t, err)
		users = append(users, &User{Username: accounts[i], Password: string(hash)})
	}
	data, err := json.MarshalIndent(users, "", "  ")
	require.NoError(t, err)

	path := filepath.Join(dir, "web_users.json")
	require.NoError(t, os.WriteFile(path, data, 0600))
	return path
}

// readUsernames returns the usernames stored in the user file at path.
func readUsernames(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var users []*User
	require.NoError(t, json.Unmarshal(data, &users))
	names := make([]string, 0, len(users))
	for _, u := range users {
		names = append(names, u.Username)
	}
	return names
}

// A multi-account user store must degrade to its administrator: the other
// accounts are ignored (no login, no password change), named in a log notice,
// and kept in the file across a password change.
func TestMultiAccountFileDegradesToSingleUser(t *testing.T) {
	logs := captureLogs(t)
	dir := t.TempDir()
	path := writeUserFile(t, dir, "admin", "adminpass1", "bob", "bobpass123", "carol", "carolpass1")

	store, err := NewUserStore(path)
	require.NoError(t, err)

	// The administrator is the active account.
	require.True(t, store.Authenticate("admin", "adminpass1"),
		"the admin account of a multi-account file must log in")
	// The extra accounts are ignored: correct credentials still fail.
	require.False(t, store.Authenticate("bob", "bobpass123"), "bob must be ignored")
	require.False(t, store.Authenticate("carol", "carolpass1"), "carol must be ignored")
	require.Error(t, store.SetPassword("bob", "newbobpass"),
		"an ignored account must not be able to change its password")
	require.False(t, store.MustChangePassword("bob"), "an ignored account has no pending password change")

	// The operator is told, by name, what is being ignored.
	logsEventually(t, logs, "single-user mode", "degrading a multi-account file must be logged")
	logsContain(t, logs, `using account "admin"`, "the notice must name the active account")
	logsContain(t, logs, "bob", "the notice must name the ignored accounts")
	logsContain(t, logs, "carol", "the notice must name the ignored accounts")

	// A password change rewrites the file without deleting the other accounts.
	require.NoError(t, store.SetPassword("admin", "newadminpw1"))
	require.ElementsMatch(t, []string{"admin", "bob", "carol"}, readUsernames(t, path),
		"the other accounts' data must be kept on disk, not deleted")

	// The active password changed; the ignored accounts still cannot log in
	// after the store is reloaded from the rewritten file.
	reloaded, err := NewUserStore(path)
	require.NoError(t, err)
	require.False(t, reloaded.Authenticate("admin", "adminpass1"), "the old password must be gone")
	require.True(t, reloaded.Authenticate("admin", "newadminpw1"), "the new password must work")
	require.False(t, reloaded.Authenticate("bob", "bobpass123"), "bob must stay ignored after reload")
}

// A file whose accounts are not called "admin" still works: the first account
// in the file is the active one.
func TestSingleUserPicksFirstAccountWhenNoAdmin(t *testing.T) {
	dir := t.TempDir()
	path := writeUserFile(t, dir, "alice", "alicepass1", "bob", "bobpass123")

	store, err := NewUserStore(path)
	require.NoError(t, err)

	require.True(t, store.Authenticate("alice", "alicepass1"),
		"the first account of the file must be active when there is no admin")
	require.False(t, store.Authenticate("bob", "bobpass123"), "later accounts must be ignored")
}

// A username becomes a session directory name, so an account whose name is not
// path-safe can never be active: the store picks a safe account instead.
func TestSingleUserRejectsUnsafeUsernameOnLoad(t *testing.T) {
	dir := t.TempDir()
	path := writeUserFile(t, dir, "../evil", "evilpass123", "ok_name-1", "goodpass123")

	store, err := NewUserStore(path)
	require.NoError(t, err)

	require.False(t, store.Authenticate("../evil", "evilpass123"),
		"an unsafe username must never become the active account")
	require.True(t, store.Authenticate("ok_name-1", "goodpass123"),
		"the first path-safe account must be active")
	require.True(t, validUsername(store.account.Username),
		"the active account name is used as a directory name, so it must be path-safe")
}

// The login endpoint must refuse an ignored account of a multi-account file.
func TestIgnoredAccountCannotLogIn(t *testing.T) {
	dir := t.TempDir()
	path := writeUserFile(t, dir, "admin", "adminpass1", "bob", "bobpass123")

	store, err := NewUserStore(path)
	require.NoError(t, err)
	srv := &Server{addr: "127.0.0.1:0", userStore: store}
	srv.setupRoutes()

	login := func(username, password string) int {
		body, err := json.Marshal(map[string]string{"username": username, "password": password})
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
		req.RemoteAddr = "10.0.0.7:1234"
		srv.ServeHTTP(rec, req)
		return rec.Code
	}

	require.Equal(t, http.StatusUnauthorized, login("bob", "bobpass123"),
		"an ignored account must not log in")
	require.Equal(t, http.StatusOK, login("admin", "adminpass1"),
		"the active account must still log in")
}

// The single-user login form sends only a password: an empty username means
// the one active account. An explicit wrong username still fails.
func TestLoginWithoutUsername(t *testing.T) {
	dir := t.TempDir()
	path := writeUserFile(t, dir, "admin", "adminpass1")

	store, err := NewUserStore(path)
	require.NoError(t, err)
	srv := &Server{addr: "127.0.0.1:0", userStore: store}
	srv.setupRoutes()

	login := func(body map[string]string) int {
		data, err := json.Marshal(body)
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(data))
		req.RemoteAddr = "10.0.0.8:1234"
		srv.ServeHTTP(rec, req)
		return rec.Code
	}

	require.Equal(t, http.StatusOK, login(map[string]string{"password": "adminpass1"}),
		"a password-only login must use the active account")
	require.Equal(t, http.StatusUnauthorized, login(map[string]string{"password": "wrongpass1"}))
	require.Equal(t, http.StatusUnauthorized, login(map[string]string{"username": "bob", "password": "adminpass1"}),
		"an explicit other username must still fail")
}

// /api/usage reports the controller's summed token counts for the session.
func TestUsageEndpoint(t *testing.T) {
	dir := t.TempDir()
	path := writeUserFile(t, dir, "admin", "adminpass1")

	store, err := NewUserStore(path)
	require.NoError(t, err)
	srv := &Server{addr: "127.0.0.1:0", userStore: store}
	srv.setupRoutes()

	// Login to get a session cookie.
	body, _ := json.Marshal(map[string]string{"password": "adminpass1"})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(body))
	req.RemoteAddr = "10.0.0.9:1234"
	srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	cookies := rec.Result().Cookies()
	require.NotEmpty(t, cookies)

	// Without a session the endpoint is unauthorized.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/usage", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code, "usage must sit behind auth")
	_ = cookies
}
