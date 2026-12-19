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

	// defaultUsername is the account zop bootstraps when the user store holds
	// no account. It is also the account the single-user model prefers when an
	// existing file holds several of them (see pickActiveAccount).
	defaultUsername = "admin"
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

// User represents the one web UI account.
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

// UserStore manages the web account and its login sessions.
//
// The web UI is SINGLE-USER (ding-e8b888a0): exactly one account can log in.
// The store still reads the multi-account JSON file format it has always used,
// but only the active account is honoured — see pickActiveAccount. There is no
// API, CLI or UI to create, list, switch or delete accounts.
type UserStore struct {
	mu   sync.RWMutex
	path string
	// account is the single active account. Only load() and the bootstrap in
	// NewUserStore set it.
	account *User
	// ignored holds the accounts of a multi-account file that are not active.
	// They never authenticate and are written back to the file unchanged when
	// the store is saved, so an operator's user data is never destroyed.
	ignored           []*User
	sessions          map[string]*Session
	failures          map[string]*loginAttempt
	generatedPassword string
}

// DefaultUserStorePath returns the user store file the web server reads.
func DefaultUserStorePath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "zop", "web_users.json")
}

// ResetPassword replaces the password of the active account in the user store
// at path (DefaultUserStorePath when empty) and forces a change at the next
// login. An empty password generates a random one; the plaintext (new or
// generated) is returned so the CLI can print it once to the operator.
//
// It exists because POST /api/password requires the current password, so a
// forgotten password could previously only be cleared by deleting the file.
// Run it while no zop web server is using the store: the running server keeps
// the account in memory and its next save would undo this write.
func ResetPassword(path, password string) (username, plaintext string, err error) {
	if path == "" {
		path = DefaultUserStorePath()
	}
	// NewUserStore bootstraps an "admin" account when the file is missing or
	// empty, so a reset is also a recovery path for a deleted store.
	store, err := NewUserStore(path)
	if err != nil {
		return "", "", err
	}
	if password == "" {
		password, err = generatePassword()
		if err != nil {
			return "", "", fmt.Errorf("generating password: %w", err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", "", fmt.Errorf("hashing password: %w", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.account == nil {
		return "", "", fmt.Errorf("user store %q holds no usable account", path)
	}
	store.account.Password = string(hash)
	store.account.MustChangePassword = true
	store.sessions = make(map[string]*Session)
	if err := store.saveLocked(); err != nil {
		return "", "", err
	}
	return store.account.Username, password, nil
}

// NewUserStore creates a user store backed by a JSON file at path.
// If the file holds no account, an "admin" account is created with a
// cryptographically random password; the account is flagged MustChangePassword
// until a real password is set.
//
// The password is NEVER logged: log output goes through the LogManager into
// the in-memory buffer and the 0644 log file, both of which GET /api/logs
// serves to every authenticated user. Callers print the password once to the
// operator's terminal via Server.PrintGeneratedPasswordNotice instead.
func NewUserStore(path string) (*UserStore, error) {
	if path == "" {
		path = DefaultUserStorePath()
	}
	store := &UserStore{
		path:     path,
		sessions: make(map[string]*Session),
		failures: make(map[string]*loginAttempt),
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	if store.account == nil {
		password, err := generatePassword()
		if err != nil {
			return nil, fmt.Errorf("generating initial password: %w", err)
		}
		if err := store.createAccount(defaultUsername, password); err != nil {
			return nil, fmt.Errorf("creating default account: %w", err)
		}
		store.generatedPassword = password
		// No password here — see the NewUserStore doc comment. The CLI prints
		// it once to the operator's original stderr.
		log.Printf("[webui] created default user %q with a generated password (printed once to the terminal; change it after first login)", defaultUsername)
	}
	return store, nil
}

// createAccount installs the single active account with a bcrypt hash of
// password and flags it MustChangePassword, so the operator replaces the
// bootstrap password at first login. It is called only by NewUserStore, before
// the store is shared, and replaces the removed multi-account CreateUser API.
func (s *UserStore) createAccount(username, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return fmt.Errorf("hashing password: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.account = &User{Username: username, Password: string(hash), MustChangePassword: true}
	return s.saveLocked()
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
	s.mu.Lock()
	s.selectAccount(users)
	s.mu.Unlock()
	return nil
}

// selectAccount chooses the single active account from the accounts stored in
// the users file and remembers the rest as ignored. Callers must hold s.mu.
//
// The web UI is single-user, so only ONE account may be active: an operator's
// existing multi-account file keeps working, but every account other than the
// active one is ignored (it cannot log in) and left in the file untouched. The
// notice names them so the operator is never left guessing why a login fails.
func (s *UserStore) selectAccount(users []*User) {
	s.account = pickActiveAccount(users)
	s.ignored = nil
	for _, u := range users {
		if u == nil || u == s.account {
			continue
		}
		if !validUsername(u.Username) {
			// Usernames name the per-account session directory, so an unsafe
			// one can never be used. Keep it in the file, never honour it.
			log.Printf("[webui] user store %q holds an account with an unsafe username (ignored)", s.path)
		}
		s.ignored = append(s.ignored, u)
	}
	if len(s.ignored) > 0 {
		names := make([]string, 0, len(s.ignored))
		for _, u := range s.ignored {
			names = append(names, u.Username)
		}
		log.Printf("[webui] single-user mode: using account %q in %q and ignoring %d other account(s): %s; extra accounts cannot log in and their entries are kept unchanged (delete them from the file if unwanted)",
			s.account.Username, s.path, len(names), strings.Join(names, ", "))
	}
}

// pickActiveAccount returns the account the single-user store honours: the
// bootstrap "admin" account when the file has one, otherwise the first account
// in the file (so a hand-written file with a different name still works). It
// returns nil when the file holds no usable account.
func pickActiveAccount(users []*User) *User {
	var first *User
	for _, u := range users {
		if u == nil || !validUsername(u.Username) {
			continue
		}
		if u.Username == defaultUsername {
			return u
		}
		if first == nil {
			first = u
		}
	}
	return first
}

// saveLocked persists the user store. Callers must hold s.mu.
//
// The active account is written first, followed by the ignored accounts
// VERBATIM: the single-user model must never delete a user's data, so a
// password change on a multi-account file rewrites every entry.
func (s *UserStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	users := make([]*User, 0, 1+len(s.ignored))
	if s.account != nil {
		users = append(users, s.account)
	}
	users = append(users, s.ignored...)
	data, err := json.MarshalIndent(users, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.path, data, 0600)
}

// validUsernameRegex is the pattern usernames must satisfy. Usernames are
// used as session-directory names, so they must be path-safe.
var validUsernameRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,65}$`)

// validUsername reports whether name is a safe username. The store validates
// it on load because a username names the per-account session directory.
func validUsername(name string) bool { return validUsernameRegex.MatchString(name) }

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
	u := s.activeAccountLocked(username)
	if u == nil {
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

// ActiveUsername returns the name of the single account that can log in. It is
// empty only when the store holds no usable account.
func (s *UserStore) ActiveUsername() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.account == nil {
		return ""
	}
	return s.account.Username
}

// activeAccountLocked returns the active account when username names it, and
// nil for every other name: an account that the single-user model ignores must
// not authenticate, change its password, or report a forced password change.
// Callers must hold s.mu.
func (s *UserStore) activeAccountLocked(username string) *User {
	if s.account == nil || s.account.Username != username {
		return nil
	}
	return s.account
}

// Authenticate checks username and password against the active account.
func (s *UserStore) Authenticate(username, password string) bool {
	s.mu.RLock()
	user := s.activeAccountLocked(username)
	var hash string
	if user != nil {
		hash = user.Password
	}
	s.mu.RUnlock()
	if user == nil {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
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

// MustChangePassword reports whether the active account must set a new
// password before using the API.
func (s *UserStore) MustChangePassword(username string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := s.activeAccountLocked(username)
	return u != nil && u.MustChangePassword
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
	// The web UI is single-user: an empty username means the one active
	// account, so the login form no longer needs to send one.
	if req.Username == "" {
		req.Username = s.userStore.ActiveUsername()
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
		// take also forgets any in-flight controller build for this token, so
		// later requests cannot join a build nobody will use.
		uc := s.ctrls.take(cookie.Value)
		// Closed outside the registry lock: Close tears down MCP child
		// processes.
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
