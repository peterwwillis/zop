// Package webui implements the zop web UI HTTP server.
package webui

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/provider"
)

//go:embed static
var staticFS embed.FS

// modelCacheEntry holds cached model list for a provider.
type modelCacheEntry struct {
	models []provider.ModelInfo
	time   time.Time
}

// Server is the web UI HTTP server.
type Server struct {
	addr                string
	configPath          string
	userStore           *UserStore
	folderStore         *FolderStore
	providerModelsStore *ProviderModelsStore
	lastSessionStore    *LastSessionStore
	controllers         map[string]*userController
	pendingCtrls        map[string]*controllerBuild
	ctrlMu              sync.Mutex
	// shuttingDown is set by Shutdown before the HTTP server is drained. Once
	// set, no new controller is built or published: one published after the
	// controller map was drained would never be closed.
	shuttingDown bool
	httpSrv      *http.Server
	modelCache   map[string]modelCacheEntry
	logManager   *LogManager
	handler      http.Handler
	// trustProxy makes clientKey honour X-Forwarded-For. Read once from
	// ZOP_TRUST_PROXY when the server is created; off by default because the
	// header is attacker-controlled unless a reverse proxy rewrites it.
	trustProxy bool
}

// NewServer creates a new web UI server.
func NewServer(addr string, controller *zopapp.Controller, logManager *LogManager) (*Server, error) {
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	userStore, err := NewUserStore("")
	if err != nil {
		return nil, err
	}
	folderStore, err := newFolderStore("")
	if err != nil {
		return nil, err
	}
	providerModelsStore, err := NewProviderModelsStore("")
	if err != nil {
		return nil, err
	}
	lastSessionStore, err := newLastSessionStore("")
	if err != nil {
		return nil, err
	}
	s := &Server{
		addr:                addr,
		configPath:          controller.ConfigPath(),
		userStore:           userStore,
		folderStore:         folderStore,
		providerModelsStore: providerModelsStore,
		lastSessionStore:    lastSessionStore,
		controllers:         make(map[string]*userController),
		pendingCtrls:        make(map[string]*controllerBuild),
		modelCache:          make(map[string]modelCacheEntry),
		logManager:          logManager,
		trustProxy:          envTruthy("ZOP_TRUST_PROXY"),
	}
	s.setupRoutes()
	return s, nil
}

// envTruthy reports whether the named environment variable is set to a truthy
// value ("1", "true", "yes", case-insensitive).
func envTruthy(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// PrintGeneratedPasswordNotice writes the one-time bootstrap admin password to
// w, which must be the operator's ORIGINAL stderr (captured before
// NewLogManager replaced os.Stderr). Call it once, right after NewServer.
//
// The password must never go through the log package: /api/logs serves the
// captured log buffer and file to any authenticated user, so a logged password
// is a credential leak. It returns false when no password was generated in this
// process lifetime (an existing user store was loaded).
func (s *Server) PrintGeneratedPasswordNotice(w io.Writer) bool {
	password, ok := s.userStore.GeneratedDefaultPassword()
	if !ok || w == nil {
		return false
	}
	fmt.Fprintf(w, "[webui] created default user %q with generated password: %s\n", "admin", password)
	fmt.Fprintln(w, "[webui] this password is shown once — change it after first login")
	return true
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// ListenAndServe starts the HTTP server. It returns nil on graceful shutdown
// so callers do not report http.ErrServerClosed as an error.
func (s *Server) ListenAndServe() error {
	log.Printf("[webui] starting server on %s", s.addr)
	httpSrv := &http.Server{
		Addr:    s.addr,
		Handler: s,
		// Bound the header read: without it a slowloris client that dribbles
		// headers holds a connection (and a goroutine) forever once the server
		// is bound beyond loopback. ReadTimeout stays 0 because SSE streams
		// (/api/tts/stream, chat events) legitimately stay open for minutes;
		// the header timeout is the protection against slow request headers.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	s.ctrlMu.Lock()
	s.httpSrv = httpSrv
	s.ctrlMu.Unlock()
	err := httpSrv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown gracefully shuts down the HTTP server and releases every
// per-session controller.
//
// Order matters (ding-c79b784d): the controllers stay open until the HTTP
// server has drained, because a request that is still running (a streaming
// chat turn, a TTS stream) holds a controller and would otherwise find its
// speaker and MCP clients closed underneath it. Only after the drain are the
// controllers detached and closed, outside ctrlMu.
func (s *Server) Shutdown(ctx context.Context) error {
	s.ctrlMu.Lock()
	httpSrv := s.httpSrv
	s.shuttingDown = true
	s.ctrlMu.Unlock()

	var err error
	if httpSrv != nil {
		err = httpSrv.Shutdown(ctx)
	}

	closeUserControllers(s.takeControllers())
	return err
}

// takeControllers detaches and returns every cached controller, so the caller
// can close them without holding ctrlMu.
func (s *Server) takeControllers() []*userController {
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	taken := make([]*userController, 0, len(s.controllers))
	for token, uc := range s.controllers {
		taken = append(taken, uc)
		delete(s.controllers, token)
	}
	return taken
}

// closeUserControllers closes controllers that are no longer reachable from the
// server's maps. It must be called WITHOUT ctrlMu held: Close releases MCP child
// processes and TTS engines and can block.
func closeUserControllers(ucs []*userController) {
	for _, uc := range ucs {
		if uc != nil && uc.ctrl != nil {
			_ = uc.ctrl.Close()
		}
	}
}

func (s *Server) setupRoutes() {
	mux := http.NewServeMux()

	// Static files
	staticSub, _ := fs.Sub(staticFS, "static")
	fileServer := http.FileServer(http.FS(staticSub))
	mux.Handle("/", fileServer)

	// API routes
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/auth/check", s.handleAuthCheck)
	mux.HandleFunc("/api/login", s.handleLogin)
	mux.HandleFunc("/api/logout", s.handleLogout)
	mux.HandleFunc("/api/password", s.handlePassword)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/chat/messages", s.handleChatMessages)
	mux.HandleFunc("/api/chat/clear", s.handleChatClear)
	mux.HandleFunc("/api/chat/send", s.handleChatSend)
	mux.HandleFunc("/api/agent/switch", s.handleAgentSwitch)
	mux.HandleFunc("/api/provider/switch", s.handleProviderSwitch)
	mux.HandleFunc("/api/model/switch", s.handleModelSwitch)
	mux.HandleFunc("/api/models", s.handleModels)
	mux.HandleFunc("/api/providers/", s.handleProviderModels)
	mux.HandleFunc("/api/transcribe", s.handleTranscribe)
	mux.HandleFunc("/api/tts/stream", s.handleTTSStream)
	mux.HandleFunc("/api/tts/status", s.handleTTSStatus)
	mux.HandleFunc("/api/sessions", s.handleSessions)
	mux.HandleFunc("/api/sessions/{name}/switch", s.handleSessionSwitch)
	mux.HandleFunc("/api/sessions/{name}/rename", s.handleSessionRename)
	mux.HandleFunc("/api/sessions/{name}/move", s.handleSessionMove)
	mux.HandleFunc("/api/sessions/{name}", s.handleSessionDelete)
	mux.HandleFunc("/api/folders", s.handleFolders)
	mux.HandleFunc("/api/folders/{name}", s.handleFolders)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/tools/toggle", s.handleToolsToggle)
	mux.HandleFunc("/api/config/full", s.handleConfigFull)
	mux.HandleFunc("/api/config/save", s.handleConfigSave)
	mux.HandleFunc("/api/logs", s.handleLogs)

	// Wrap with middleware
	s.handler = recoverMiddleware(loggingMiddleware(s.authMiddleware(mux)))
}

// handleAuthCheck reports whether the request carries a valid session cookie
// WITHOUT building a per-user controller. The SPA boot path uses it to decide
// between the login screen and the app instantly; /api/config would block on
// NewController (provider ListModels, MCP connects, TTS model load) and leave
// the app hidden for many seconds after a reload.
func (s *Server) handleAuthCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	username := s.usernameFromRequest(r)
	if username == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	mustChange := s.userStore.MustChangePassword(username)
	writeJSON(w, map[string]interface{}{
		"authenticated":        true,
		"username":             username,
		"must_change_password": mustChange,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("[webui] error encoding JSON: %v", err)
	}
}

// writeError is the single error path for the whole API. The Content-Type
// header MUST be set before WriteHeader: once the status line is out, header
// changes are ignored and every error shipped as text/plain, breaking clients
// that parse the {error: msg} envelope.
func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"error": msg}); err != nil {
		log.Printf("[webui] error encoding JSON error body: %v", err)
	}
}

// writeInternalError logs the full error server-side and returns a generic 500
// body. Internal error strings carry disk paths, provider URLs and upstream
// messages; they belong in the log, not in a response. what is a short,
// caller-chosen operation name (e.g. "list sessions") used only for the log.
func writeInternalError(w http.ResponseWriter, what string, err error) {
	log.Printf("[webui] internal error (%s): %v", what, err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// writeBodyError maps a JSON decode error to a status: 413 when the body cap
// installed by authMiddleware tripped (http.MaxBytesReader surfaces as a decode
// error), 400 otherwise.
func writeBodyError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid JSON")
}

// writeUserErr maps authentication failures (no/invalid session cookie) to
// 401 Unauthorized and everything else to 500 Internal Server Error.
// Non-auth errors are logged with method and path: these were previously
// silent 500s (e.g. "client disconnected while building controller" bursts
// during SPA boot) that made E2E failures undiagnosable from server logs.
func writeUserErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNotAuthenticated) {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	// Non-auth errors are internal (controller build, provider, disk). Log the
	// detail, never send it: raw provider/disk strings used to leak in the 500
	// body on every SPA boot failure.
	log.Printf("[webui] %s %s: returning 500: %v", r.Method, sanitizeLogValue(r.URL.Path), err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// responseRecorder wraps an http.ResponseWriter to capture the status code.
type responseRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (rr *responseRecorder) WriteHeader(code int) {
	if !rr.wrote {
		rr.status = code
		rr.wrote = true
		rr.ResponseWriter.WriteHeader(code)
	}
}

func (rr *responseRecorder) Write(p []byte) (int, error) {
	if !rr.wrote {
		rr.status = http.StatusOK
		rr.wrote = true
	}
	return rr.ResponseWriter.Write(p)
}

func (rr *responseRecorder) Flush() {
	if f, ok := rr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// loggingMiddleware logs HTTP requests with method, path, status code, and duration.
func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rr := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rr, r)
		log.Printf("[webui] %s %s %d %s", r.Method, sanitizeLogValue(r.URL.Path), rr.status, time.Since(start))
	})
}

// recoverMiddleware recovers from panics.
func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				// Include the stack: without it a recovered panic (e.g.
				// "assignment to entry in nil map") is impossible to
				// attribute to a handler from logs alone.
				log.Printf("[webui] panic serving %s %s: %v\n%s", r.Method, sanitizeLogValue(r.URL.Path), rec, debug.Stack())
				writeError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// sseWriter writes Server-Sent Events.
type sseWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func newSSEWriter(w http.ResponseWriter) (*sseWriter, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("streaming not supported")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return &sseWriter{w: w, flusher: flusher}, nil
}

func (s *sseWriter) WriteEvent(event, data string) error {
	if event != "" {
		fmt.Fprintf(s.w, "event: %s\n", event)
	}
	for _, line := range strings.Split(data, "\n") {
		fmt.Fprintf(s.w, "data: %s\n", line)
	}
	fmt.Fprint(s.w, "\n")
	s.flusher.Flush()
	return nil
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.logManager == nil {
		writeJSON(w, map[string]interface{}{
			"lines":   "",
			"hasFile": false,
		})
		return
	}

	var lines string
	if s.logManager.HasLogFile() {
		lines = s.logManager.ReadLogFileTail(1000)
	} else {
		lines = s.logManager.ReadBuffer()
	}

	writeJSON(w, map[string]interface{}{
		"lines":   lines,
		"hasFile": s.logManager.HasLogFile(),
	})
}
