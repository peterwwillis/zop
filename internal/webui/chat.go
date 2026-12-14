package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/config"
	"github.com/peterwwillis/zop/internal/provider"
)

// userController wraps a zopapp.Controller for a web session.
type userController struct {
	ctrl *zopapp.Controller
}

// controllerBuild tracks an in-flight controller construction so concurrent
// requests for the same session token wait for ONE build instead of each
// constructing a duplicate. NewController loads a full TTS engine (~hundreds
// of MB); the SPA boot fires five parallel initial requests, and the old
// build-then-dedupe approach ran five sherpa loads at once — OOM-killing the
// server on memory-constrained hosts.
type controllerBuild struct {
	done chan struct{}
	err  error
}

// errNotAuthenticated marks requests with no valid session cookie. Handlers
// map it to 401 (not 500) via writeUserErr.
var errNotAuthenticated = errors.New("not authenticated")

// errBuildAbandoned is what a follower of an in-flight controller build sees
// when the leader gave up without building one: its client disconnected during
// the retry backoff, or the build panicked. Followers must never inherit a
// dead build — a stale pendingCtrls entry makes every later request for that
// session token wait on a build nobody will finish.
var errBuildAbandoned = errors.New("controller build abandoned")

// errServerShuttingDown is returned once Shutdown started. A server that has
// begun shutting down must not build or publish controllers: anything built
// after the controller map was drained would never be closed.
var errServerShuttingDown = errors.New("server is shutting down")

func (s *Server) getUserController(r *http.Request) (*userController, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, fmt.Errorf("%w: no session cookie", errNotAuthenticated)
	}
	sess := s.userStore.GetSession(cookie.Value)
	if sess == nil {
		return nil, fmt.Errorf("%w: invalid session", errNotAuthenticated)
	}
	username := sess.Username

	s.ctrlMu.Lock()
	shuttingDown := s.shuttingDown
	s.ctrlMu.Unlock()
	if shuttingDown {
		return nil, errServerShuttingDown
	}

	// Drop controllers whose web session is gone BEFORE taking ctrlMu for this
	// request: closing them happens outside the lock (see reapControllers).
	s.reapControllers()

	s.ctrlMu.Lock()
	// A Server built as a struct literal (tests, embedders that do not call
	// NewServer) has nil maps. Writing pendingCtrls/controllers then panics
	// with "assignment to entry in nil map", which recoverMiddleware turns
	// into a bare 500 with only a log line to show for it (ding-9adcd13a).
	// Initialise them here, the way modelCache already is.
	if s.controllers == nil {
		s.controllers = make(map[string]*userController)
	}
	if s.pendingCtrls == nil {
		s.pendingCtrls = make(map[string]*controllerBuild)
	}
	if uc, ok := s.controllers[cookie.Value]; ok && uc.ctrl != nil {
		s.ctrlMu.Unlock()
		return uc, nil
	}
	build := s.pendingCtrls[cookie.Value]
	isLeader := false
	if build == nil {
		build = &controllerBuild{done: make(chan struct{})}
		s.pendingCtrls[cookie.Value] = build
		isLeader = true
	}
	s.ctrlMu.Unlock()

	if !isLeader {
		// Wait for the single in-flight build instead of constructing a
		// duplicate controller.
		select {
		case <-build.done:
		case <-r.Context().Done():
			return nil, fmt.Errorf("client disconnected while building controller")
		}
		if build.err != nil {
			return nil, build.err
		}
		s.ctrlMu.Lock()
		uc, ok := s.controllers[cookie.Value]
		s.ctrlMu.Unlock()
		if ok && uc.ctrl != nil {
			return uc, nil
		}
		return nil, fmt.Errorf("controller unavailable")
	}

	// Leader: build the controller OUTSIDE ctrlMu; NewController performs
	// network I/O (provider ListModels, MCP connects) which would otherwise
	// stall every other HTTP request waiting on the lock.
	return s.buildControllerAsLeader(r, cookie.Value, username, build)
}

// buildControllerAsLeader builds the controller for token, acting as the
// single-flight leader registered by getUserController.
//
// Every exit from this function — success, build failure, client disconnect
// during the retry backoff, or a panic — runs the same deferred cleanup. It
// clears pendingCtrls[token], records the outcome in build.err so followers do
// not hang, and closes build.done. The defer is the ONLY closer of
// build.done, so it runs exactly once on every path.
func (s *Server) buildControllerAsLeader(r *http.Request, token, username string, build *controllerBuild) (uc *userController, err error) {
	// The controller this call constructs. It is released by the deferred
	// cleanup unless it was published to s.controllers (ownership transfer).
	var ctrl *zopapp.Controller

	defer func() {
		var surplus *zopapp.Controller
		s.ctrlMu.Lock()
		delete(s.pendingCtrls, token)
		if ctrl != nil && (uc == nil || uc.ctrl != ctrl) {
			// Built but never published here (a failure below the build, or
			// another leader published first): close it rather than leak its
			// TTS engine and MCP clients.
			surplus = ctrl
		}
		if _, published := s.controllers[token]; !published {
			// Nothing will serve this token, so followers must not wait on it.
			// Give them the real failure when there is one, otherwise report
			// that the build was abandoned (leader client left, or panic).
			if err != nil {
				build.err = err
			} else {
				build.err = errBuildAbandoned
			}
		}
		s.ctrlMu.Unlock()

		if surplus != nil {
			// Closed outside ctrlMu: Close() tears down MCP child processes.
			_ = surplus.Close()
		}
		// Closing done is the happens-before edge that publishes build.err to
		// the followers waiting on it, and this defer is the only closer.
		close(build.done)
	}()

	// Namespace chat sessions per user so no user can list, read, rename,
	// or delete another user's transcripts. Usernames are validated to be
	// path-safe (see CreateUser).
	sessionDir := filepath.Join(filepath.Dir(s.configPath), "sessions", username)
	var buildErr error
	for attempt := 1; attempt <= 2; attempt++ {
		// The request context bounds the build: when the client goes away,
		// listing models and connecting MCP servers stops instead of finishing
		// work nobody will use (the deferred cleanup closes the partial build).
		ctrl, buildErr = zopapp.NewControllerContext(r.Context(), s.configPath, username, "", zopapp.WithTTS(true), zopapp.WithSessionDir(sessionDir))
		if buildErr == nil {
			break
		}
		if ctrl != nil {
			// Defensive: a half-built controller must not leak between attempts.
			_ = ctrl.Close()
			ctrl = nil
		}
		log.Printf("[webui] controller build failed for %q (attempt %d): %v", username, attempt, buildErr)
		if attempt == 1 {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
				return nil, fmt.Errorf("client disconnected while building controller: %w", errBuildAbandoned)
			}
		}
	}
	if buildErr != nil {
		return nil, fmt.Errorf("creating controller: %w", buildErr)
	}

	if last := s.lastSessionStore.Get(username); last != "" {
		// Restore the last active session for this user, if any.
		if serr := ctrl.SwitchSession(last); serr != nil {
			log.Printf("[webui] failed to restore session %q: %v", last, serr)
		}
	}

	s.ctrlMu.Lock()
	if s.shuttingDown {
		// Shutdown already drained (and closed) the controller map. Publishing
		// now would hand out a controller nobody will ever close, so leave it
		// to the deferred cleanup instead.
		s.ctrlMu.Unlock()
		return nil, errServerShuttingDown
	}
	if existing, ok := s.controllers[token]; ok && existing.ctrl != nil {
		// Defensive: someone published for this token meanwhile. Keep theirs;
		// the deferred cleanup closes ours.
		s.ctrlMu.Unlock()
		return existing, nil
	}
	// Publish and return the same *userController: re-reading the map after
	// unlocking would race with logout/ config-save closing the entry and could
	// return (nil, nil).
	uc = &userController{ctrl: ctrl}
	s.controllers[token] = uc
	s.ctrlMu.Unlock()
	return uc, nil
}

// reapControllers closes and removes controllers whose web session is gone
// (expired or deleted), so abandoned sessions do not leak controllers, TTS
// engines, and MCP clients. GetSession deletes expired sessions as a side
// effect; calling it is safe because UserStore has its own mutex.
//
// It must be called WITHOUT ctrlMu held (it takes the lock itself), and the
// controllers are detached under ctrlMu then CLOSED after it is released: Close
// tears down MCP child processes and a TTS engine, which must not run while
// every other request waits for ctrlMu (ding-c79b784d).
func (s *Server) reapControllers() {
	s.ctrlMu.Lock()
	var reaped []*userController
	for token, uc := range s.controllers {
		if s.userStore.GetSession(token) == nil {
			reaped = append(reaped, uc)
			delete(s.controllers, token)
		}
	}
	s.ctrlMu.Unlock()
	closeUserControllers(reaped)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	agents := uc.ctrl.AgentNames()
	activeAgent := uc.ctrl.ActiveAgent()
	providers := uc.ctrl.ProviderNames()
	currentProvider := uc.ctrl.CurrentProviderName()
	currentModel := uc.ctrl.CurrentModelName()
	// models are config KEYS, so the selector needs the key of the active
	// model, not its resolved model_id (they differ when a key maps to a
	// different model_id). current_model stays for API compatibility.
	currentModelKey := uc.ctrl.CurrentModelKey()
	models := uc.ctrl.ModelNames()

	writeJSON(w, map[string]interface{}{
		"agents":            agents,
		"active_agent":      activeAgent,
		"providers":         providers,
		"current_provider":  currentProvider,
		"current_model":     currentModel,
		"current_model_key": currentModelKey,
		"models":            models,
	})
}

func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	// Only the conversation is user-facing. The in-memory transcript also
	// carries a fresh system prefix (agent prompt, ZOP.md, tools notice) and
	// tool-role traffic; rendering those showed the user their own private
	// instruction set (ding-3739bb9e).
	msgs := uc.ctrl.Messages()
	visible := make([]provider.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "user" || m.Role == "assistant" {
			visible = append(visible, m)
		}
	}
	writeJSON(w, map[string]interface{}{"messages": visible})
}

func (s *Server) handleChatClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	// Save current messages before clearing
	if err := uc.ctrl.SaveCurrentSession(); err != nil {
		log.Printf("[webui] failed to save session before clear: %v", err)
	}
	if err := uc.ctrl.ResetSession(); err != nil {
		writeSessionErr(w, err)
		return
	}
	// Record the fresh session: without this the previous (cleared) session
	// stayed remembered and the next controller rebuild restored it, bringing
	// the cleared conversation back.
	s.rememberLastSession(s.usernameFromRequest(r), uc.ctrl.CurrentSession())
	writeJSON(w, map[string]string{"status": "ok", "session": uc.ctrl.CurrentSession()})
}

func (s *Server) handleChatSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" {
		writeError(w, http.StatusBadRequest, "empty prompt")
		return
	}

	sse, err := newSSEWriter(w)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var mu sync.Mutex
	var fullResponse string

	streamFunc := func(chunk string) {
		mu.Lock()
		fullResponse += chunk
		mu.Unlock()
		_ = sse.WriteEvent("chunk", chunk)
	}

	// statusFunc reports transient progress (a tool round). It is a separate
	// SSE event so the marker never becomes part of the assistant text (where
	// auto-TTS would read it aloud) and is never persisted.
	statusFunc := func(status string) {
		_ = sse.WriteEvent("status", status)
	}

	resp, sendErr := uc.ctrl.SendPromptWithStatus(ctx, req.Prompt, streamFunc, statusFunc)
	if sendErr != nil {
		_ = sse.WriteEvent("error", sendErr.Error())
		return
	}

	mu.Lock()
	if fullResponse == "" && resp != "" {
		_ = sse.WriteEvent("chunk", resp)
	}
	mu.Unlock()

	_ = sse.WriteEvent("done", "")

	// Persist the last active session for this user (already the stored,
	// agent-suffixed form).
	s.rememberLastSession(s.usernameFromRequest(r), uc.ctrl.CurrentSession())
}

func (s *Server) handleAgentSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	var req struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	if err := uc.ctrl.SetAgent(req.Agent); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok", "agent": uc.ctrl.ActiveAgent()})
}

func (s *Server) handleProviderSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	var req struct {
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	if err := uc.ctrl.SetProviderByName(req.Provider); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Persist provider change to config so it survives controller recreation.
	if err := persistAgentField(uc.ctrl, "provider", req.Provider); err != nil {
		log.Printf("[webui] warning: failed to persist provider change: %v", err)
	}
	writeJSON(w, map[string]string{"status": "ok", "provider": req.Provider})
}

func (s *Server) handleModelSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	var req struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	if err := uc.ctrl.SetModel(req.Model); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Persist model change to config so it survives controller recreation.
	if err := persistAgentField(uc.ctrl, "model", req.Model); err != nil {
		log.Printf("[webui] warning: failed to persist model change: %v", err)
	}
	writeJSON(w, map[string]string{"status": "ok", "model": req.Model})
}

func (s *Server) handleProviderModels(w http.ResponseWriter, r *http.Request) {
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	name := strings.TrimPrefix(r.URL.Path, "/api/providers/")
	name = strings.TrimSuffix(name, "/models")
	if name == "" {
		writeError(w, http.StatusBadRequest, "missing provider name")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.handleProviderModelsGet(w, r, uc, name)
	case http.MethodPost:
		s.handleProviderModelsDiscover(w, r, uc, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleProviderModelsGet(w http.ResponseWriter, r *http.Request, uc *userController, name string) {
	// Check cache first
	s.ctrlMu.Lock()
	if s.modelCache == nil {
		s.modelCache = make(map[string]modelCacheEntry)
	}
	entry, ok := s.modelCache[name]
	s.ctrlMu.Unlock()
	if ok && time.Since(entry.time) < 5*time.Minute {
		writeJSON(w, map[string]interface{}{"models": entry.models})
		return
	}

	cfg := uc.ctrl.Config()
	prov, err := provider.NewProvider(name, cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	models, err := prov.ListModels(r.Context())
	if err != nil {
		// A real status code (not 200 + error field) so clients can surface
		// WHY discovery failed instead of reporting "0 models loaded".
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	// Update cache
	s.ctrlMu.Lock()
	s.modelCache[name] = modelCacheEntry{models: models, time: time.Now()}
	s.ctrlMu.Unlock()

	writeJSON(w, map[string]interface{}{"models": models})
}

func (s *Server) handleProviderModelsDiscover(w http.ResponseWriter, r *http.Request, uc *userController, name string) {
	cfg := uc.ctrl.Config()
	prov, err := provider.NewProvider(name, cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	models, err := prov.ListModels(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	// Mark each model with its provider origin
	for i := range models {
		models[i].Provider = name
	}

	// Save to persistent store
	if s.providerModelsStore != nil {
		s.providerModelsStore.Set(name, models)
		if saveErr := s.providerModelsStore.Save(); saveErr != nil {
			log.Printf("[webui] failed to save provider models: %v", saveErr)
		}
	}

	// Add discovered models to config's models section via the controller
	// (mutating shared config maps outside the controller lock races readers).
	uc.ctrl.ReplaceAutoLoadedModels(name, models)

	// Persist autoloaded models to config file
	if err := persistAutoloadedModels(uc.ctrl, name, models); err != nil {
		log.Printf("[webui] failed to persist autoloaded models: %v", err)
	}

	// Update cache
	s.ctrlMu.Lock()
	if s.modelCache == nil {
		s.modelCache = make(map[string]modelCacheEntry)
	}
	s.modelCache[name] = modelCacheEntry{models: models, time: time.Now()}
	s.ctrlMu.Unlock()

	writeJSON(w, map[string]interface{}{
		"models":     models,
		"discovered": len(models),
	})
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}

	models, err := uc.ctrl.Provider().ListModels(r.Context())
	if err != nil {
		// Same contract as GET /api/providers/{name}/models: a provider
		// failure is a bad-gateway error, not a 200 carrying an error field.
		// Two status codes for one failure made clients guess whether the
		// list was empty or broken.
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]interface{}{"models": models})
}

// persistAgentField updates a single field for the active agent in the on-disk
// config so that runtime provider/model changes survive controller recreation.
// The load-mutate-save cycle is serialized by the process-level config write
// lock (see config.UpdateRaw) so concurrent users' changes are not lost.
func persistAgentField(ctrl *zopapp.Controller, field string, value string) error {
	path := ctrl.ConfigPath()
	agent := ctrl.ActiveAgent()
	return config.UpdateRaw(path, func(raw config.RawConfig) error {
		agents := raw.EnsureSection("agents")
		acfg, ok := agents[agent].(map[string]interface{})
		if !ok {
			acfg = make(map[string]interface{})
		}
		acfg[field] = value
		agents[agent] = acfg
		return nil
	})
}

// persistAutoloadedModels saves autoloaded models for a provider to the
// config file. Serialized via config.UpdateRaw like all other config writers.
func persistAutoloadedModels(ctrl *zopapp.Controller, providerName string, models []provider.ModelInfo) error {
	path := ctrl.ConfigPath()
	return config.UpdateRaw(path, func(raw config.RawConfig) error {
		modelsSection := raw.EnsureSection("models")

		// Remove previously auto-loaded models for this provider
		for mName, mCfgVal := range modelsSection {
			mCfg, ok := mCfgVal.(map[string]interface{})
			if !ok {
				continue
			}
			if auto, ok := mCfg["auto_loaded"].(bool); ok && auto {
				if prov, ok := mCfg["provider"].(string); ok && prov == providerName {
					delete(modelsSection, mName)
				}
			}
		}

		// Add new models
		for _, m := range models {
			modelName := m.ID
			if modelName == "" {
				modelName = m.Name
			}
			if modelName == "" {
				continue
			}
			if _, exists := modelsSection[modelName]; !exists {
				modelsSection[modelName] = map[string]interface{}{
					"model_id":       modelName,
					"match_mode":     "glob",
					"max_tokens":     4096,
					"temperature":    1.0,
					"top_p":          1.0,
					"top_k":          0,
					"repeat_penalty": 0,
					"auto_loaded":    true,
					"provider":       providerName,
				}
			}
		}
		return nil
	})
}
