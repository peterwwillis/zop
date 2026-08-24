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
// random password which is logged once so the operator can sign in; the
// account is flagged MustChangePassword until a real password is set.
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
		log.Printf("[webui] created default user %q with generated password: %s", "admin", password)
		log.Printf("[webui] this password is shown once — change it after first login")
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

// SetPassword updates a user's password hash and clears the
// MustChangePassword flag.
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
	// Opportunistically prune stale entries.
	now := time.Now()
	for k, att := range s.failures {
		if now.After(att.lockedUntil) && att.count == 0 {
			delete(s.failures, k)
		}
	}
	att := s.failures[key]
	if att == nil {
		att = &loginAttempt{}
		s.failures[key] = att
	}
	att.count++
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

// authMiddleware protects handlers behind session authentication.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		// Users flagged MustChangePassword may only change their password (or
		// log out) until they set a real one.
		if s.userStore.MustChangePassword(sess.Username) && r.URL.Path != "/api/password" {
			writeError(w, http.StatusForbidden, "password change required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	lockKey := req.Username + "|" + clientKey(r)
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

// clientKey identifies the login source for rate limiting: the remote IP.
func clientKey(r *http.Request) string {
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		if i := strings.IndexByte(fwd, ','); i >= 0 {
			return strings.TrimSpace(fwd[:i])
		}
		return fwd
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
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
		writeError(w, http.StatusBadRequest, "invalid JSON")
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
	log.Printf("[webui] user %q changed their password", sess.Username)
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(cookieName)
	if err == nil && cookie.Value != "" {
		s.userStore.DeleteSession(cookie.Value)
		s.ctrlMu.Lock()
		if uc, ok := s.controllers[cookie.Value]; ok && uc.ctrl != nil {
			_ = uc.ctrl.Close()
		}
		delete(s.controllers, cookie.Value)
		s.ctrlMu.Unlock()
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
