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

// errNotAuthenticated marks requests with no valid session cookie. Handlers
// map it to 401 (not 500) via writeUserErr.
var errNotAuthenticated = errors.New("not authenticated")

// getUserController returns the controller for the request's session, building
// it when no live one exists.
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

	if s.ctrls.isShuttingDown() {
		return nil, errServerShuttingDown
	}

	// Drop controllers whose web session is gone BEFORE taking the registry
	// lock for this request: closing them happens outside the lock (see
	// reapControllers).
	s.reapControllers()

	uc, build, isLeader := s.ctrls.getOrStartBuild(cookie.Value)
	if uc != nil {
		return uc, nil
	}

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
		if uc, ok := s.ctrls.live(cookie.Value); ok {
			return uc, nil
		}
		return nil, fmt.Errorf("controller unavailable")
	}

	// Leader: build the controller OUTSIDE the registry lock; NewController
	// performs network I/O (provider ListModels, MCP connects) which would
	// otherwise stall every other HTTP request waiting on the lock.
	return s.buildControllerAsLeader(r, cookie.Value, username, build)
}

// buildControllerAsLeader builds the controller for token, acting as the
// single-flight leader registered by getUserController.
//
// Every exit from this function — success, build failure, client disconnect
// during the retry backoff, or a panic — runs the same deferred cleanup. It
// clears the pending build for token, records the outcome in build.err so
// followers do not hang, and closes build.done. The defer is the ONLY closer
// of build.done, so it runs exactly once on every path.
func (s *Server) buildControllerAsLeader(r *http.Request, token, username string, build *controllerBuild) (uc *userController, err error) {
	// The controller this call constructs. It is released by the deferred
	// cleanup unless it was published to the registry (ownership transfer).
	var ctrl *zopapp.Controller

	defer func() {
		// endBuild clears the pending entry and records the outcome for the
		// followers; a controller built but not published comes back as
		// surplus (a failure below the build, or another leader published
		// first) and is closed rather than leaking its TTS engine and MCP
		// clients.
		surplus := s.ctrls.endBuild(token, build, ctrl, uc, err)
		if surplus != nil {
			// Closed outside the registry lock: Close() tears down MCP child
			// processes.
			_ = surplus.Close()
		}
		// Closing done is the happens-before edge that publishes build.err to
		// the followers waiting on it, and this defer is the only closer.
		close(build.done)
	}()

	// Sessions live under a directory named after the account. The web UI is
	// single-user (ding-e8b888a0), so in practice this is always the one active
	// account, but the layout is kept as-is so existing session directories
	// keep loading. The username is validated to be path-safe on load (see
	// validUsername).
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

	// Publish and return the same *userController: re-reading the map after
	// unlocking would race with logout/config-save closing the entry and could
	// return (nil, nil). A shutdown or another leader publishing first leaves
	// the deferred cleanup to close ours.
	uc, err = s.ctrls.publish(token, &userController{ctrl: ctrl})
	if err != nil {
		return nil, err
	}
	return uc, nil
}

// reapControllers closes and removes controllers whose web session is gone
// (expired or deleted), so abandoned sessions do not leak controllers, TTS
// engines, and MCP clients. GetSession deletes expired sessions as a side
// effect; calling it is safe because UserStore has its own mutex.
//
// It must be called WITHOUT the registry lock held (the registry takes it) and
// the detached controllers are CLOSED after the lock is released: Close tears
// down MCP child processes and a TTS engine, which must not run while every
// other request waits on the lock (ding-c79b784d).
func (s *Server) reapControllers() {
	closeUserControllers(s.ctrls.reap(func(token string) bool {
		return s.userStore.GetSession(token) != nil
	}))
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
	user := s.usernameFromRequest(r)
	current := uc.ctrl.CurrentSession()
	// Save the conversation before clearing, but never write an empty
	// transcript: a chat that was created (or switched to) and never given a
	// message has nothing to keep, and saving it left an empty session file
	// behind in the session list.
	if hasConversation(uc.ctrl.Messages()) {
		if err := uc.ctrl.SaveCurrentSession(); err != nil {
			log.Printf("[webui] failed to save session before clear: %v", err)
		}
	}
	if err := uc.ctrl.ResetSession(); err != nil {
		writeSessionErr(w, err)
		return
	}
	// Starting a new chat leaves the previous one: drop it from its folder if
	// it was never used.
	s.discardEmptySession(uc, user, current)
	// Record the fresh session: without this the previous (cleared) session
	// stayed remembered and the next controller rebuild restored it, bringing
	// the cleared conversation back.
	s.rememberLastSession(user, uc.ctrl.CurrentSession())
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

	usage := uc.ctrl.SessionUsage()
	_ = sse.WriteEvent("usage", fmt.Sprintf(`{"input":%d,"output":%d}`, usage.InputTokens, usage.OutputTokens))
	_ = sse.WriteEvent("done", "")

	// Persist the last active session for this user (already the stored,
	// agent-suffixed form).
	s.rememberLastSession(s.usernameFromRequest(r), uc.ctrl.CurrentSession())
}

// handleUsage reports the summed token counts of the current session.
func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	usage := uc.ctrl.SessionUsage()
	writeJSON(w, map[string]int{
		"input":  usage.InputTokens,
		"output": usage.OutputTokens,
	})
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
	before := uc.ctrl.CurrentSession()
	if err := uc.ctrl.SetAgent(req.Agent); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Record the chosen agent on the session the user was in and on the
	// session namespace the agent switch opened, so reopening restores it.
	for _, name := range []string{before, uc.ctrl.CurrentSession()} {
		if err := uc.ctrl.SaveSessionMetadata(name); err != nil {
			log.Printf("[webui] warning: failed to persist agent change on session %q: %v", name, err)
		}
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
	// Record the choice on the current session so reopening it restores it.
	if err := uc.ctrl.SaveSessionMetadata(uc.ctrl.CurrentSession()); err != nil {
		log.Printf("[webui] warning: failed to persist provider on session: %v", err)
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
	// Record the choice on the current session so reopening it restores it.
	if err := uc.ctrl.SaveSessionMetadata(uc.ctrl.CurrentSession()); err != nil {
		log.Printf("[webui] warning: failed to persist model on session: %v", err)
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
	s.modelCacheMu.Lock()
	if s.modelCache == nil {
		s.modelCache = make(map[string]modelCacheEntry)
	}
	entry, ok := s.modelCache[name]
	s.modelCacheMu.Unlock()
	if ok && time.Since(entry.time) < 5*time.Minute {
		writeJSON(w, map[string]interface{}{"models": entry.models})
		return
	}

	// The persisted discovery store is the canonical list the Settings UI
	// renders (provider_models in /api/config/full), so reuse it here: model
	// selection and the provider panel then show the same models, and they
	// survive a provider that is momentarily unreachable.
	if s.providerModelsStore != nil {
		if stored := s.providerModelsStore.Get(name); len(stored) > 0 {
			writeJSON(w, map[string]interface{}{"models": stored})
			return
		}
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
	for i := range models {
		models[i].Provider = name
	}

	// Update cache
	s.modelCacheMu.Lock()
	s.modelCache[name] = modelCacheEntry{models: models, time: time.Now()}
	s.modelCacheMu.Unlock()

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
	s.modelCacheMu.Lock()
	if s.modelCache == nil {
		s.modelCache = make(map[string]modelCacheEntry)
	}
	s.modelCache[name] = modelCacheEntry{models: models, time: time.Now()}
	s.modelCacheMu.Unlock()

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
