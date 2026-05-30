package webui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	cookieName     = "zop_session"
	sessionMaxAge  = 14 * 24 * time.Hour // 2 weeks
	bcryptCost     = 10
)

// User represents a web UI user.
type User struct {
	Username string `json:"username"`
	Password string `json:"password"` // bcrypt hash
}

// Session represents an active login session.
type Session struct {
	Token     string    `json:"token"`
	Username  string    `json:"username"`
	ExpiresAt time.Time `json:"expires_at"`
}

// UserStore manages users and sessions.
type UserStore struct {
	mu       sync.RWMutex
	path     string
	users    map[string]*User
	sessions map[string]*Session
}

// NewUserStore creates a user store backed by a JSON file at path.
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
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	// Create default admin if no users exist
	if len(store.users) == 0 {
		if err := store.CreateUser("admin", "admin"); err != nil {
			return nil, fmt.Errorf("creating default user: %w", err)
		}
		log.Printf("[webui] created default user: admin / admin")
	}
	return store, nil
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

func (s *UserStore) save() error {
	return s.saveLocked()
}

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
	return os.WriteFile(s.path, data, 0600)
}

// CreateUser creates a new user with the given plaintext password.
func (s *UserStore) CreateUser(username, password string) error {
	if username == "" || password == "" {
		return fmt.Errorf("username and password required")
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
	if !s.userStore.Authenticate(req.Username, req.Password) {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	token := s.userStore.CreateSession(req.Username)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionMaxAge.Seconds()),
	})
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
