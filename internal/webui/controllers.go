package webui

import (
	"errors"
	"sync"

	zopapp "github.com/peterwwillis/zop/internal/app"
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

// errBuildAbandoned is what a follower of an in-flight controller build sees
// when the leader gave up without building one: its client disconnected during
// the retry backoff, or the build panicked. Followers must never inherit a
// dead build — a stale pending entry makes every later request for that
// session token wait on a build nobody will finish.
var errBuildAbandoned = errors.New("controller build abandoned")

// errServerShuttingDown is returned once Shutdown started. A server that has
// begun shutting down must not build or publish controllers: anything built
// after the controller map was drained would never be closed.
var errServerShuttingDown = errors.New("server is shutting down")

// controllerRegistry owns the per-session controller map and the state that
// guards its lifecycle: the single-flight builds in progress and the
// shutting-down flag. One mutex covers all three because they are only
// meaningful together — a build must never publish into a drained map.
//
// Every method that removes a controller only DETACHES it (or returns it);
// closing is the caller's job and happens outside mu. Close tears down MCP
// child processes and a TTS engine, which must not run while every other
// request waits on the lock (ding-c79b784d).
type controllerRegistry struct {
	mu           sync.Mutex
	controllers  map[string]*userController
	pending      map[string]*controllerBuild
	shuttingDown bool
}

// initLocked creates the registry's maps. A registry built as a struct literal
// (tests, embedders that do not call NewServer) has nil maps; writing them
// then panics with "assignment to entry in nil map", which recoverMiddleware
// turns into a bare 500 with only a log line to show for it (ding-9adcd13a).
// The caller must hold mu.
func (r *controllerRegistry) initLocked() {
	if r.controllers == nil {
		r.controllers = make(map[string]*userController)
	}
	if r.pending == nil {
		r.pending = make(map[string]*controllerBuild)
	}
}

// live returns the published, usable controller for token.
func (r *controllerRegistry) live(token string) (*userController, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	uc, ok := r.controllers[token]
	if !ok || uc == nil || uc.ctrl == nil {
		return nil, false
	}
	return uc, true
}

// getOrStartBuild returns the live controller for token when one is published.
// Otherwise it returns the single-flight build for token and reports whether
// the caller must LEAD it (construct the controller) or FOLLOW it (wait for
// the leader to finish).
func (r *controllerRegistry) getOrStartBuild(token string) (uc *userController, build *controllerBuild, leader bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.initLocked()
	if uc, ok := r.controllers[token]; ok && uc != nil && uc.ctrl != nil {
		return uc, nil, false
	}
	if build := r.pending[token]; build != nil {
		return nil, build, false
	}
	build = &controllerBuild{done: make(chan struct{})}
	r.pending[token] = build
	return nil, build, true
}

// publish installs uc as the controller for token. It refuses while the
// registry is shutting down: the map was already drained, so a controller
// published now would never be closed. A controller another leader published
// meanwhile is returned instead, and the caller's own build is its to close.
func (r *controllerRegistry) publish(token string, uc *userController) (*userController, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shuttingDown {
		return nil, errServerShuttingDown
	}
	if existing, ok := r.controllers[token]; ok && existing != nil && existing.ctrl != nil {
		return existing, nil
	}
	r.initLocked()
	r.controllers[token] = uc
	return uc, nil
}

// endBuild clears the pending build for token and records its outcome in
// build.err for the followers waiting on build.done.
//
// It returns the controller the leader built when that controller was NOT
// published (a failure after the build, a lost race with another leader, or a
// shutdown refusal), so the caller can close it outside the lock instead of
// leaking its TTS engine and MCP clients.
func (r *controllerRegistry) endBuild(token string, build *controllerBuild, built *zopapp.Controller, published *userController, buildErr error) (surplus *zopapp.Controller) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, token)
	if built != nil && (published == nil || published.ctrl != built) {
		surplus = built
	}
	if _, ok := r.controllers[token]; !ok {
		// Nothing will serve this token, so followers must not wait on it.
		// Give them the real failure when there is one, otherwise report that
		// the build was abandoned (leader client left, or panic).
		if buildErr != nil {
			build.err = buildErr
		} else {
			build.err = errBuildAbandoned
		}
	}
	return surplus
}

// take detaches the controller for token (logout) and forgets any build in
// flight for it, so later requests cannot join a build nobody will use. The
// session is already gone, so a build that still finishes publishes a
// controller for a dead token and reap drops it on next use. The caller closes
// the returned controller outside the lock.
func (r *controllerRegistry) take(token string) *userController {
	r.mu.Lock()
	defer r.mu.Unlock()
	uc := r.controllers[token]
	delete(r.controllers, token)
	delete(r.pending, token)
	return uc
}

// takeAll detaches and returns every cached controller (config save, shutdown)
// so the caller can close them without holding the lock.
func (r *controllerRegistry) takeAll() []*userController {
	r.mu.Lock()
	defer r.mu.Unlock()
	taken := make([]*userController, 0, len(r.controllers))
	for token, uc := range r.controllers {
		taken = append(taken, uc)
		delete(r.controllers, token)
	}
	return taken
}

// reap detaches every controller whose web session is gone, as reported by
// sessionAlive, so abandoned sessions do not leak controllers, TTS engines and
// MCP clients. sessionAlive may delete expired sessions as a side effect
// (UserStore.GetSession does); that is safe because UserStore has its own
// mutex.
//
// The detached controllers are returned, not closed: the caller closes them
// outside the lock (ding-c79b784d).
func (r *controllerRegistry) reap(sessionAlive func(token string) bool) []*userController {
	r.mu.Lock()
	defer r.mu.Unlock()
	var reaped []*userController
	for token, uc := range r.controllers {
		if !sessionAlive(token) {
			reaped = append(reaped, uc)
			delete(r.controllers, token)
		}
	}
	return reaped
}

// closeAll detaches and closes every controller. The close happens after the
// lock is released because Close releases MCP child processes and a TTS
// engine.
func (r *controllerRegistry) closeAll() {
	closeUserControllers(r.takeAll())
}

// beginShutdown marks the registry as shutting down: from now on no controller
// is built or published, because one created after the map was drained would
// never be closed.
func (r *controllerRegistry) beginShutdown() {
	r.mu.Lock()
	r.shuttingDown = true
	r.mu.Unlock()
}

// isShuttingDown reports whether Shutdown already started.
func (r *controllerRegistry) isShuttingDown() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.shuttingDown
}

// closeUserControllers closes controllers that are no longer reachable from
// the registry. It must be called WITHOUT the registry lock held: Close releases
// MCP child processes and TTS engines and can block.
func closeUserControllers(ucs []*userController) {
	for _, uc := range ucs {
		if uc != nil && uc.ctrl != nil {
			_ = uc.ctrl.Close()
		}
	}
}
