package webui

import (
	"io/fs"
	"net/http"
)

// setupRoutes builds the mux, wraps it in middleware and installs the result as
// the server handler.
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
	mux.HandleFunc("/api/usage", s.handleUsage)

	// Wrap with middleware
	s.handler = recoverMiddleware(loggingMiddleware(s.authMiddleware(mux)))
}

// The handlers below need no per-user controller, so they live next to the
// route table: the SPA boot path (health, auth check) must answer instantly and
// /api/logs serves the process log, not a session.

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
