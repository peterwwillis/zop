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
	s.reapControllersLocked()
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
	// Namespace chat sessions per user so no user can list, read, rename,
	// or delete another user's transcripts. Usernames are validated to be
	// path-safe (see CreateUser).
	sessionDir := filepath.Join(filepath.Dir(s.configPath), "sessions", username)
	var ctrl *zopapp.Controller
	var buildErr error
	for attempt := 1; attempt <= 2; attempt++ {
		ctrl, buildErr = zopapp.NewController(s.configPath, username, "", zopapp.WithTTS(true), zopapp.WithSessionDir(sessionDir))
		if buildErr == nil {
			break
		}
		log.Printf("[webui] controller build failed for %q (attempt %d): %v", username, attempt, buildErr)
		if attempt == 1 {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
				return nil, fmt.Errorf("client disconnected while building controller")
			}
		}
	}
	if buildErr != nil {
		err = fmt.Errorf("creating controller: %w", buildErr)
	} else if last := s.lastSessionStore.Get(username); last != "" {
		// Restore the last active session for this user, if any.
		if serr := ctrl.SwitchSession(last); serr != nil {
			log.Printf("[webui] failed to restore session %q: %v", last, serr)
		}
	}

	s.ctrlMu.Lock()
	delete(s.pendingCtrls, cookie.Value)
	if err == nil {
		if uc, ok := s.controllers[cookie.Value]; ok && uc.ctrl != nil {
			// Defensive: someone published for this token meanwhile.
			_ = ctrl.Close()
			s.ctrlMu.Unlock()
			close(build.done)
			return uc, nil
		}
		s.controllers[cookie.Value] = &userController{ctrl: ctrl}
	} else {
		build.err = err
	}
	s.ctrlMu.Unlock()
	close(build.done)
	if err != nil {
		return nil, err
	}
	uc, _ := s.controllers[cookie.Value]
	return uc, nil
}

// reapControllersLocked closes and removes controllers whose web session is
// gone (expired or deleted), so abandoned sessions do not leak controllers,
// TTS engines, and MCP clients. GetSession deletes expired sessions as a side
// effect; calling it here is safe under ctrlMu because UserStore has its own
// mutex.
func (s *Server) reapControllersLocked() {
	for token, uc := range s.controllers {
		if s.userStore.GetSession(token) == nil && uc.ctrl != nil {
			_ = uc.ctrl.Close()
			delete(s.controllers, token)
		}
	}
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, err)
		return
	}

	agents := uc.ctrl.AgentNames()
	activeAgent := uc.ctrl.ActiveAgent()
	providers := uc.ctrl.ProviderNames()
	currentProvider := uc.ctrl.CurrentProviderName()
	currentModel := uc.ctrl.CurrentModelName()
	models := uc.ctrl.ModelNames()

	writeJSON(w, map[string]interface{}{
		"agents":           agents,
		"active_agent":     activeAgent,
		"providers":        providers,
		"current_provider": currentProvider,
		"current_model":    currentModel,
		"models":           models,
	})
}

func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, err)
		return
	}

	msgs := uc.ctrl.Messages()
	writeJSON(w, map[string]interface{}{"messages": msgs})
}

func (s *Server) handleChatClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, err)
		return
	}
	// Save current messages before clearing
	if err := uc.ctrl.SaveCurrentSession(); err != nil {
		log.Printf("[webui] failed to save session before clear: %v", err)
	}
	if err := uc.ctrl.ResetSession(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleChatSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, err)
		return
	}

	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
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

	resp, sendErr := uc.ctrl.SendPrompt(ctx, req.Prompt, streamFunc)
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

	// Persist the last active session for this user
	if username := s.usernameFromRequest(r); username != "" {
		sessionName := uc.ctrl.CurrentSession()
		if err := s.lastSessionStore.Set(username, sessionName); err != nil {
			log.Printf("[webui] failed to persist last session: %v", err)
		}
	}
}

func (s *Server) handleAgentSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, err)
		return
	}

	var req struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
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
		writeUserErr(w, err)
		return
	}

	var req struct {
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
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
		writeUserErr(w, err)
		return
	}

	var req struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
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
		writeUserErr(w, err)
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
		writeJSON(w, map[string]interface{}{
			"models": []provider.ModelInfo{},
			"error":  err.Error(),
		})
		return
	}

	models, err := prov.ListModels(r.Context())
	if err != nil {
		writeJSON(w, map[string]interface{}{
			"models": []provider.ModelInfo{},
			"error":  err.Error(),
		})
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
		writeJSON(w, map[string]interface{}{
			"models": []provider.ModelInfo{},
			"error":  err.Error(),
		})
		return
	}

	models, err := prov.ListModels(r.Context())
	if err != nil {
		writeJSON(w, map[string]interface{}{
			"models": []provider.ModelInfo{},
			"error":  err.Error(),
		})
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
		writeUserErr(w, err)
		return
	}

	models, err := uc.ctrl.Provider().ListModels(r.Context())
	if err != nil {
		writeJSON(w, map[string]interface{}{
			"models": []provider.ModelInfo{},
			"error":  err.Error(),
		})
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
