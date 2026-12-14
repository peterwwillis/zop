package webui

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/peterwwillis/zop/internal/fsutil"
	"golang.org/x/crypto/bcrypt"
)

const (
	cookieName    = "zop_session"
	sessionMaxAge = 14 * 24 * time.Hour // 2 weeks
	bcryptCost    = 10
)

// Request body caps enforced by authMiddleware for every /api/ request. The
// cap is installed BEFORE the auth check, so an unauthenticated POST (e.g.
// /api/login) cannot stream a multi-GB body into memory and OOM the process.
const (
	// maxAPIBodyBytes is the default cap: every JSON API request is small.
	maxAPIBodyBytes = 1 << 20 // 1 MiB
	// maxConfigSaveBodyBytes applies to /api/config/save, whose payload is a
	// whole config file: many providers, agents and MCP servers exceed 1 MiB.
	maxConfigSaveBodyBytes = 4 << 20 // 4 MiB
)

// User represents a web UI user.
type User struct {
	Username           string `json:"username"`
	Password           string `json:"password"` // bcrypt hash
	MustChangePassword bool   `json:"must_change_password,omitempty"`
}

// Session represents an active login session.
type Session struct {
	Token     string    `json:"token"`
	Username  string    `json:"username"`
	ExpiresAt time.Time `json:"expires_at"`
}

// loginAttempt tracks consecutive failed logins per key for brute-force lockout.
type loginAttempt struct {
	count       int
	lockedUntil time.Time
	// lastFailure is when this counter was last incremented. It lets the
	// prune drop abandoned counters (see recordLoginFailure).
	lastFailure time.Time
}

const (
	maxFailedLogins    = 5
	loginLockoutPeriod = 15 * time.Minute
)

// UserStore manages users and sessions.
type UserStore struct {
	mu                sync.RWMutex
	path              string
	users             map[string]*User
	sessions          map[string]*Session
	failures          map[string]*loginAttempt
	generatedPassword string
}

// NewUserStore creates a user store backed by a JSON file at path.
// If no users exist, an "admin" account is created with a cryptographically
// random password; the account is flagged MustChangePassword until a real
// password is set.
//
// The password is NEVER logged: log output goes through the LogManager into
// the in-memory buffer and the 0644 log file, both of which GET /api/logs
// serves to every authenticated user. Callers print the password once to the
// operator's terminal via Server.PrintGeneratedPasswordNotice instead.
func NewUserStore(path string) (*UserStore, error) {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = "."
		}
		path = filepath.Join(dir, "zop", "web_users.json")
	}
	store := &UserStore{
		path:     path,
		users:    make(map[string]*User),
		sessions: make(map[string]*Session),
		failures: make(map[string]*loginAttempt),
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	if len(store.users) == 0 {
		password, err := generatePassword()
		if err != nil {
			return nil, fmt.Errorf("generating initial password: %w", err)
		}
		if err := store.CreateUser("admin", password); err != nil {
			return nil, fmt.Errorf("creating default user: %w", err)
		}
		store.mu.Lock()
		store.users["admin"].MustChangePassword = true
		store.generatedPassword = password
		store.mu.Unlock()
		if err := store.saveLocked(); err != nil {
			return nil, fmt.Errorf("saving default user: %w", err)
		}
		// No password here — see the NewUserStore doc comment. The CLI prints
		// it once to the operator's original stderr.
		log.Printf("[webui] created default user %q with a generated password (printed once to the terminal; change it after first login)", "admin")
	}
	return store, nil
}

// GeneratedDefaultPassword returns the auto-generated password for the
// initial admin account, if one was generated during this process lifetime.
func (s *UserStore) GeneratedDefaultPassword() (string, bool) {
	return s.generatedPassword, s.generatedPassword != ""
}

func (s *UserStore) load() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var users []*User
	if err := json.Unmarshal(data, &users); err != nil {
		return fmt.Errorf("parsing user store: %w", err)
	}
	for _, u := range users {
		s.users[u.Username] = u
	}
	return nil
}

// saveLocked persists the user store. Callers must hold s.mu.
func (s *UserStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	users := make([]*User, 0, len(s.users))
	for _, u := range s.users {
		users = append(users, u)
	}
	data, err := json.MarshalIndent(users, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.path, data, 0600)
}

// validUsernameRegex is the pattern usernames must satisfy. Usernames are
// used as session-directory names, so they must be path-safe.
var validUsernameRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,65}$`)

// validUsername reports whether name is a safe username.
func validUsername(name string) bool { return validUsernameRegex.MatchString(name) }

// CreateUser creates a new user with the given plaintext password.
func (s *UserStore) CreateUser(username, password string) error {
	if username == "" || password == "" {
		return fmt.Errorf("username and password required")
	}
	if !validUsername(username) {
		return fmt.Errorf("username must be 1-65 chars (a-z, A-Z, 0-9, _, -)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.users[username]; exists {
		return fmt.Errorf("user %q already exists", username)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return fmt.Errorf("hashing password: %w", err)
	}
	s.users[username] = &User{Username: username, Password: string(hash)}
	return s.saveLocked()
}

// SetPassword updates a user's password hash, clears the MustChangePassword
// flag, and invalidates EVERY session of that user (including the caller's):
// a stolen cookie must not survive a password rotation. The user logs in again
// with the new password, which they have just proved they know.
func (s *UserStore) SetPassword(username, password string) error {
	if password == "" {
		return fmt.Errorf("password required")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return fmt.Errorf("hashing password: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return fmt.Errorf("user %q not found", username)
	}
	u.Password = string(hash)
	u.MustChangePassword = false
	for token, sess := range s.sessions {
		if sess.Username == username {
			delete(s.sessions, token)
		}
	}
	return s.saveLocked()
}

// Authenticate checks username and password.
func (s *UserStore) Authenticate(username, password string) bool {
	s.mu.RLock()
	user, ok := s.users[username]
	s.mu.RUnlock()
	if !ok {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)) == nil
}

// CreateSession creates a new session and returns the token.
func (s *UserStore) CreateSession(username string) string {
	token := generateToken()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[token] = &Session{
		Token:     token,
		Username:  username,
		ExpiresAt: time.Now().Add(sessionMaxAge),
	}
	return token
}

// GetSession returns the session for the given token if valid.
func (s *UserStore) GetSession(token string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[token]
	if !ok || time.Now().After(sess.ExpiresAt) {
		delete(s.sessions, token)
		return nil
	}
	return sess
}

// DeleteSession removes a session.
func (s *UserStore) DeleteSession(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, token)
}

func generateToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// generatePassword returns a random URL-safe password with ~96 bits of
// entropy.
func generatePassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// loginLocked reports whether the given login key is currently locked out.
func (s *UserStore) loginLocked(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	att := s.failures[key]
	return att != nil && time.Now().Before(att.lockedUntil)
}

// recordLoginFailure increments the failure counter for key, locking the key
// out after maxFailedLogins consecutive failures.
func (s *UserStore) recordLoginFailure(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	// Opportunistically prune stale entries. A lockout that has expired is
	// dropped whatever its count: previously only count==0 entries were
	// removed, so an attacker could keep expired entries alive forever and
	// grow the map without bound. Counters that never reached a lockout are
	// dropped once they have been idle for a full lockout period, so the
	// current key's counter is never reset mid-attack.
	for k, att := range s.failures {
		if k == key {
			continue
		}
		if !att.lockedUntil.IsZero() && now.After(att.lockedUntil) {
			delete(s.failures, k)
			continue
		}
		if att.count > 0 && now.Sub(att.lastFailure) > loginLockoutPeriod {
			delete(s.failures, k)
		}
	}
	att := s.failures[key]
	if att == nil {
		att = &loginAttempt{}
		s.failures[key] = att
	}
	att.count++
	att.lastFailure = now
	if att.count >= maxFailedLogins {
		att.lockedUntil = now.Add(loginLockoutPeriod)
		att.count = 0
	}
}

// clearLoginFailures resets the failure counter for key after a successful
// login.
func (s *UserStore) clearLoginFailures(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failures, key)
}

// MustChangePassword reports whether the named user must set a new password
// before using the API.
func (s *UserStore) MustChangePassword(username string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[username]
	return ok && u.MustChangePassword
}

// usernameFromRequest extracts the authenticated username from the request cookie.
func (s *Server) usernameFromRequest(r *http.Request) string {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	sess := s.userStore.GetSession(cookie.Value)
	if sess == nil {
		return ""
	}
	return sess.Username
}

// apiBodyLimit returns the request body cap authMiddleware installs for path.
// ok is false when the handler sets its own cap, which must not be stacked.
func apiBodyLimit(path string) (limit int64, ok bool) {
	switch path {
	case "/api/transcribe":
		// handleTranscribe installs its own 20 MiB cap.
		return 0, false
	case "/api/config/save":
		return maxConfigSaveBodyBytes, true
	}
	return maxAPIBodyBytes, true
}

// authMiddleware caps request bodies and protects handlers behind session
// authentication.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Cap the body of EVERY /api/ request before anything reads it, and
		// before the auth check: without this a pre-auth POST /api/login with
		// a huge body is buffered in memory. Exceeding the cap surfaces as a
		// decode error, which handlers map to 413 via writeBodyError.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Body != nil {
			if limit, ok := apiBodyLimit(r.URL.Path); ok {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
		}
		// Allow health and login endpoints without auth
		if r.URL.Path == "/api/health" || r.URL.Path == "/api/login" || r.URL.Path == "/api/logout" {
			next.ServeHTTP(w, r)
			return
		}
		// Allow static assets (the SPA will handle auth UI-side)
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		cookie, err := r.Cookie(cookieName)
		if err != nil || cookie.Value == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		sess := s.userStore.GetSession(cookie.Value)
		if sess == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		// Users flagged MustChangePassword may only change their password, log
		// out, or ask /api/auth/check what to do next until they set a real
		// one. /api/auth/check leaks nothing (it only describes the caller's
		// own session) and the SPA boot needs its JSON — a bare 403 there left
		// the front end unable to show the forced-change screen.
		if s.userStore.MustChangePassword(sess.Username) &&
			r.URL.Path != "/api/password" && r.URL.Path != "/api/auth/check" {
			writeError(w, http.StatusForbidden, "password change required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	lockKey := req.Username + "|" + s.clientKey(r)
	if s.userStore.loginLocked(lockKey) {
		writeError(w, http.StatusTooManyRequests, "too many failed logins; try again later")
		return
	}
	if !s.userStore.Authenticate(req.Username, req.Password) {
		s.userStore.recordLoginFailure(lockKey)
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	s.userStore.clearLoginFailures(lockKey)
	token := s.userStore.CreateSession(req.Username)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsTLS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionMaxAge.Seconds()),
	})
	writeJSON(w, map[string]interface{}{
		"status":               "ok",
		"must_change_password": s.userStore.MustChangePassword(req.Username),
	})
}

// requestIsTLS reports whether the request arrived over HTTPS, either
// directly (r.TLS) or via a TLS-terminating proxy that sets
// X-Forwarded-Proto. Without the proxy check the session cookie would be
// marked non-Secure behind such a proxy.
func requestIsTLS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return r.Header.Get("X-Forwarded-Proto") == "https"
}

// clientKey identifies the login source for the brute-force lockout.
//
// It uses the TCP peer address only. X-Forwarded-For is attacker-controlled
// unless a reverse proxy in front of zop rewrites it, so trusting it by
// default lets an attacker rotate the header on every request, get a fresh
// lockout bucket each time (defeating the lockout entirely), and grow the
// failures map without bound. Set ZOP_TRUST_PROXY=1 (read once when the
// server is created) when zop really runs behind a proxy; the leftmost
// X-Forwarded-For entry is then used.
func (s *Server) clientKey(r *http.Request) string {
	if s.trustProxy {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			if i := strings.IndexByte(fwd, ','); i >= 0 {
				return strings.TrimSpace(fwd[:i])
			}
			return strings.TrimSpace(fwd)
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// handlePassword lets an authenticated user set a new password. It is also
// the only API endpoint available to users flagged MustChangePassword.
func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sess := s.userStore.GetSession(cookie.Value)
	if sess == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	if !s.userStore.Authenticate(sess.Username, req.CurrentPassword) {
		writeError(w, http.StatusForbidden, "current password incorrect")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "new password must be at least 8 characters")
		return
	}
	if err := s.userStore.SetPassword(sess.Username, req.NewPassword); err != nil {
		log.Printf("[webui] password change for %q failed: %v", sess.Username, err)
		writeError(w, http.StatusInternalServerError, "failed to update password")
		return
	}
	log.Printf("[webui] user %q changed their password; all their sessions were invalidated", sess.Username)
	writeJSON(w, map[string]interface{}{
		"status": "ok",
		// SetPassword kills every session of the user, including this one.
		"sessions_invalidated": true,
	})
}

// handleLogout ends the session. POST only: SameSite=Lax sends the session
// cookie on a top-level GET navigation, so a GET-able /api/logout would let any
// page (a link, an <img>, a redirect) log the victim out.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cookie, err := r.Cookie(cookieName)
	if err == nil && cookie.Value != "" {
		s.userStore.DeleteSession(cookie.Value)
		s.ctrlMu.Lock()
		uc := s.controllers[cookie.Value]
		delete(s.controllers, cookie.Value)
		// Forget any in-flight controller build for this token so later
		// requests cannot join a build nobody will use. The session is
		// already gone, so a build that still finishes publishes a controller
		// for a dead token and reapControllers drops it on next use.
		delete(s.pendingCtrls, cookie.Value)
		s.ctrlMu.Unlock()
		// Closed outside ctrlMu: Close tears down MCP child processes.
		closeUserControllers([]*userController{uc})
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, map[string]string{"status": "ok"})
}
