// Package webui implements the zop web UI HTTP server.
package webui

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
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
	// ctrls owns the per-session controllers, their single-flight builds and
	// the shutting-down flag.
	ctrls controllerRegistry
	// modelCacheMu guards modelCache. It is unrelated to controller
	// lifecycle, so it does not share the registry's mutex.
	modelCacheMu sync.Mutex
	modelCache   map[string]modelCacheEntry
	// httpSrvMu guards the http.Server installed by ListenAndServe and read by
	// Shutdown.
	httpSrvMu  sync.Mutex
	httpSrv    *http.Server
	logManager *LogManager
	handler    http.Handler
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
	fmt.Fprintf(w, "[webui] created default user %q with generated password: %s\n", defaultUsername, password)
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
	s.httpSrvMu.Lock()
	s.httpSrv = httpSrv
	s.httpSrvMu.Unlock()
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
// controllers closed, and closing happens outside the registry lock.
func (s *Server) Shutdown(ctx context.Context) error {
	s.httpSrvMu.Lock()
	httpSrv := s.httpSrv
	s.httpSrvMu.Unlock()
	s.ctrls.beginShutdown()

	var err error
	if httpSrv != nil {
		err = httpSrv.Shutdown(ctx)
	}

	s.ctrls.closeAll()
	return err
}
