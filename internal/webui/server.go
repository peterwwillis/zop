// Package webui implements the zop web UI HTTP server.
package webui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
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
	ctrlMu              sync.Mutex
	modelCache          map[string]modelCacheEntry
	logManager          *LogManager
	handler             http.Handler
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
		modelCache:          make(map[string]modelCacheEntry),
		logManager:          logManager,
	}
	s.setupRoutes()
	return s, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// ListenAndServe starts the HTTP server.
func (s *Server) ListenAndServe() error {
	log.Printf("[webui] starting server on %s", s.addr)
	return http.ListenAndServe(s.addr, s)
}

// Shutdown gracefully shuts down the server.
func (s *Server) Shutdown(ctx context.Context) error {
	return nil
}

func (s *Server) setupRoutes() {
	mux := http.NewServeMux()

	// Static files
	staticSub, _ := fs.Sub(staticFS, "static")
	fileServer := http.FileServer(http.FS(staticSub))
	mux.Handle("/", fileServer)

	// API routes
	mux.HandleFunc("/api/health", s.handleHealth)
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

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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

func writeError(w http.ResponseWriter, status int, msg string) {
	w.WriteHeader(status)
	writeJSON(w, map[string]string{"error": msg})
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
		log.Printf("[webui] %s %s %d %s", r.Method, r.URL.Path, rr.status, time.Since(start))
	})
}

// recoverMiddleware recovers from panics.
func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[webui] panic: %v", rec)
				http.Error(w, "internal server error", http.StatusInternalServerError)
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
