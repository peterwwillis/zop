package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	zopapp "github.com/peterwwillis/zop/internal/app"
	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/fsutil"
)

// FolderStore maps session names to folder names, namespaced per web user
// so users cannot see or modify each other's folder assignments.
type FolderStore struct {
	mu          sync.Mutex
	path        string
	assignments map[string]string          // "<user>/<session>" -> folder
	folders     map[string]map[string]bool // user -> explicitly created folders
}

// folderStoreFile is the persisted shape of a FolderStore.
type folderStoreFile struct {
	Assignments map[string]string   `json:"assignments"`
	Folders     map[string][]string `json:"folders"`
}

func newFolderStore(path string) (*FolderStore, error) {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = "."
		}
		path = filepath.Join(dir, "zop", "web_folders.json")
	}
	store := &FolderStore{
		path:        path,
		assignments: make(map[string]string),
		folders:     make(map[string]map[string]bool),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, err
	}

	var file folderStoreFile
	if err := json.Unmarshal(data, &file); err == nil && (file.Assignments != nil || file.Folders != nil) {
		if file.Assignments != nil {
			store.assignments = file.Assignments
		}
		for user, list := range file.Folders {
			set := make(map[string]bool)
			for _, f := range list {
				set[f] = true
			}
			store.folders[user] = set
		}
		return store, nil
	}

	// Legacy format: flat "<user>/<session>" -> folder map.
	var legacy map[string]string
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, fmt.Errorf("parsing folder store: %w", err)
	}
	store.assignments = legacy
	return store, nil
}

func (f *FolderStore) save() error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0700); err != nil {
		return err
	}
	file := folderStoreFile{
		Assignments: f.assignments,
		Folders:     make(map[string][]string),
	}
	for user, set := range f.folders {
		list := make([]string, 0, len(set))
		for folder := range set {
			list = append(list, folder)
		}
		sort.Strings(list)
		file.Folders[user] = list
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(f.path, data, 0600)
}

// folderKey builds the composite store key. Usernames and session names are
// both validated against ^[a-zA-Z0-9_-]{1,65}$, so "/" is unambiguous.
func folderKey(user, session string) string {
	return user + "/" + session
}

func (f *FolderStore) GetFolder(user, session string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.assignments[folderKey(user, session)]
}

// CreateFolder explicitly creates an empty folder for the user.
func (f *FolderStore) CreateFolder(user, folder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if folder == "" {
		return fmt.Errorf("folder name required")
	}
	if f.folders[user] == nil {
		f.folders[user] = make(map[string]bool)
	}
	f.folders[user][folder] = true
	return f.save()
}

func (f *FolderStore) SetFolder(user, session, folder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := folderKey(user, session)
	if folder == "" {
		delete(f.assignments, key)
	} else {
		f.assignments[key] = folder
	}
	return f.save()
}

func (f *FolderStore) ListFolders(user string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := make(map[string]bool)
	for folder := range f.folders[user] {
		seen[folder] = true
	}
	prefix := user + "/"
	for key, folder := range f.assignments {
		if strings.HasPrefix(key, prefix) {
			seen[folder] = true
		}
	}
	var list []string
	for folder := range seen {
		list = append(list, folder)
	}
	sort.Strings(list)
	return list
}

func (f *FolderStore) DeleteFolder(user, folder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.folders[user], folder)
	prefix := user + "/"
	for key, fldr := range f.assignments {
		if fldr == folder && strings.HasPrefix(key, prefix) {
			delete(f.assignments, key)
		}
	}
	return f.save()
}

func (f *FolderStore) ListByFolder(user string) map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make(map[string][]string)
	prefix := user + "/"
	for key, folder := range f.assignments {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		session := strings.TrimPrefix(key, prefix)
		result[folder] = append(result[folder], session)
	}
	for _, sessions := range result {
		sort.Strings(sessions)
	}
	return result
}

// LastSessionStore persists the last active session name per web user.
type LastSessionStore struct {
	mu       sync.Mutex
	path     string
	sessions map[string]string // username -> last session name
}

func newLastSessionStore(path string) (*LastSessionStore, error) {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = "."
		}
		path = filepath.Join(dir, "zop", "web_last_session.json")
	}
	ls := &LastSessionStore{path: path, sessions: make(map[string]string)}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ls, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &ls.sessions); err != nil {
		return nil, fmt.Errorf("parsing last session store: %w", err)
	}
	// A file containing literal "null" unmarshals to a NIL map (and Marshal
	// itself writes "null" for an empty/nil map), which would make the next
	// Set() panic with "assignment to entry in nil map".
	if ls.sessions == nil {
		ls.sessions = make(map[string]string)
	}
	return ls, nil
}

func (l *LastSessionStore) save() error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(l.sessions, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(l.path, data, 0600)
}

func (l *LastSessionStore) Get(username string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sessions[username]
}

func (l *LastSessionStore) Set(username, session string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if session == "" {
		delete(l.sessions, username)
	} else {
		l.sessions[username] = session
	}
	return l.save()
}

// rememberLastSession records the user's active session so a later controller
// rebuild (reload, restart, config save, relogin) restores it.
//
// The name MUST be the stored (agent-suffixed) form — CurrentSession() or
// ResolveSessionName() — because that is what the session files are called.
// Mixing raw and suffixed names here made the rename/rebuild matchers guess
// between two spellings of the same session.
func (s *Server) rememberLastSession(user, session string) {
	if user == "" {
		return
	}
	if err := s.lastSessionStore.Set(user, session); err != nil {
		log.Printf("[webui] failed to persist last session: %v", err)
	}
}

// storedSessionName maps a name as a client (or an older version, which wrote
// raw request names) recorded it onto the stored, agent-suffixed form used by
// the session files. An empty name stays empty: nothing was recorded.
func storedSessionName(ctrl *zopapp.Controller, name string) string {
	if name == "" {
		return ""
	}
	return ctrl.ResolveSessionName(name)
}

// validateSessionName rejects unusable session names with a 400 (and the
// validation message) instead of letting them reach the controller, where an
// invalid name silently falls back to the default "mobile-<agent>" session
// and the next save overwrites it.
func validateSessionName(w http.ResponseWriter, name string) bool {
	if err := chat.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// writeSessionErr maps the errors session handlers can get from the
// controller onto HTTP status codes: a turn still streaming and a rename onto
// an existing name are both conflicts, a missing session is a 404, anything
// else is an internal error.
func writeSessionErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, zopapp.ErrSendInProgress):
		writeError(w, http.StatusConflict, "a response is still streaming; try again shortly")
	case errors.Is(err, chat.ErrExists):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, chat.ErrNotExist):
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeInternalError(w, "session operation", err)
	}
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleSessionList(w, r)
	case http.MethodPost:
		s.handleSessionCreate(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSessionList(w http.ResponseWriter, r *http.Request) {
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	sessions, err := uc.ctrl.ListSessions()
	if err != nil {
		writeInternalError(w, "list sessions", err)
		return
	}
	current := uc.ctrl.CurrentSession()
	user := s.usernameFromRequest(r)
	byFolder := s.folderStore.ListByFolder(user)
	ungrouped := make(map[string]bool)
	for _, s := range sessions {
		ungrouped[s] = true
	}

	// Build folder list response
	type folderItem struct {
		Name     string   `json:"name"`
		Sessions []string `json:"sessions"`
	}
	var folders []folderItem
	for _, folder := range s.folderStore.ListFolders(user) {
		items := byFolder[folder]
		for _, sess := range items {
			delete(ungrouped, sess)
		}
		folders = append(folders, folderItem{Name: folder, Sessions: items})
	}
	var noFolder []string
	for sess := range ungrouped {
		noFolder = append(noFolder, sess)
	}
	sort.Strings(noFolder)
	if len(noFolder) > 0 {
		folders = append(folders, folderItem{Name: "", Sessions: noFolder})
	}

	// Never answer with null: the SPA iterates these arrays, and a nil slice
	// marshals to null, which crashed the sidebar's forEach on an empty state.
	if sessions == nil {
		sessions = []string{}
	}
	if folders == nil {
		folders = []folderItem{}
	}

	writeJSON(w, map[string]interface{}{
		"sessions": sessions,
		"current":  current,
		"folders":  folders,
	})
}

func (s *Server) handleSessionCreate(w http.ResponseWriter, r *http.Request) {
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	var req struct {
		Name   string `json:"name"`
		Folder string `json:"folder,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	if !validateSessionName(w, req.Name) {
		return
	}
	if err := uc.ctrl.SwitchSession(req.Name); err != nil {
		writeSessionErr(w, err)
		return
	}
	// Everything below uses the stored (agent-suffixed) name: the same name
	// the session file and the sidebar list use.
	stored := uc.ctrl.CurrentSession()
	user := s.usernameFromRequest(r)
	if req.Folder != "" {
		_ = s.folderStore.SetFolder(user, stored, req.Folder)
	}
	s.rememberLastSession(user, stored)
	writeJSON(w, map[string]string{"status": "ok", "session": stored})
}

func (s *Server) handleSessionSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// The path is the one source of truth for the session being switched to;
	// reading the body as well let a mismatched body win.
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	if !validateSessionName(w, name) {
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	if err := uc.ctrl.SwitchSession(name); err != nil {
		writeSessionErr(w, err)
		return
	}
	stored := uc.ctrl.CurrentSession()
	s.rememberLastSession(s.usernameFromRequest(r), stored)
	writeJSON(w, map[string]string{"status": "ok", "session": stored})
}

func (s *Server) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	user := s.usernameFromRequest(r)
	// Resolve BEFORE the delete: this is both the file that must go and the
	// test for "the user just deleted the session they are sitting in".
	stored := uc.ctrl.ResolveSessionName(name)
	wasCurrent := stored == uc.ctrl.CurrentSession()
	if err := uc.ctrl.DeleteSession(name); err != nil {
		writeSessionErr(w, err)
		return
	}
	_ = s.folderStore.SetFolder(user, stored, "")
	if wasCurrent {
		// Move the controller off the deleted session, otherwise the next
		// commit re-creates the file the user just deleted.
		if err := uc.ctrl.ResetSession(); err != nil {
			writeSessionErr(w, err)
			return
		}
		// Record the fresh session so a rebuild restores IT and not the
		// deleted one.
		s.rememberLastSession(user, uc.ctrl.CurrentSession())
	} else if storedSessionName(uc.ctrl, s.lastSessionStore.Get(user)) == stored {
		// The deleted session was not active but was remembered; forget it so
		// a rebuild cannot switch back to a file that no longer exists.
		s.rememberLastSession(user, "")
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleSessionMove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	name := r.PathValue("name")
	if name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	if !validateSessionName(w, name) {
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	var req struct {
		Folder string `json:"folder"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	// Store the resolved (suffixed) name so folder entries always match the
	// session files the sidebar lists.
	if err := s.folderStore.SetFolder(s.usernameFromRequest(r), uc.ctrl.ResolveSessionName(name), req.Folder); err != nil {
		writeInternalError(w, "set session folder", err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleSessionRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	oldName := r.PathValue("name")
	var req struct {
		NewName string `json:"new_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyError(w, err)
		return
	}
	if oldName == "" || req.NewName == "" {
		writeError(w, http.StatusBadRequest, "names required")
		return
	}
	// An unvalidated new name used to reach the controller, where an invalid
	// name silently resolves to the default "mobile-<agent>" session and the
	// next save overwrites it.
	if !validateSessionName(w, req.NewName) {
		return
	}
	if !validateSessionName(w, oldName) {
		return
	}
	user := s.usernameFromRequest(r)
	// Resolve before the rename: these are the stored names the folder and
	// last-session bookkeeping use, and they are how we tell whether the
	// remembered session is the one being renamed.
	oldStored := uc.ctrl.ResolveSessionName(oldName)
	lastWasRenamed := storedSessionName(uc.ctrl, s.lastSessionStore.Get(user)) == oldStored
	if err := uc.ctrl.RenameSession(oldName, req.NewName); err != nil {
		writeSessionErr(w, err)
		return
	}
	newStored := uc.ctrl.ResolveSessionName(req.NewName)
	if folder := s.folderStore.GetFolder(user, oldStored); folder != "" {
		_ = s.folderStore.SetFolder(user, oldStored, "")
		_ = s.folderStore.SetFolder(user, newStored, folder)
	}
	if lastWasRenamed {
		s.rememberLastSession(user, newStored)
	}
	writeJSON(w, map[string]string{"status": "ok", "session": newStored})
}

func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]interface{}{"folders": s.folderStore.ListFolders(s.usernameFromRequest(r))})
	case http.MethodPost:
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeBodyError(w, err)
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		if req.Name == "" {
			writeError(w, http.StatusBadRequest, "folder name required")
			return
		}
		// Persist the folder so it survives reloads and appears in lists (M20).
		if err := s.folderStore.CreateFolder(s.usernameFromRequest(r), req.Name); err != nil {
			writeInternalError(w, "create folder", err)
			return
		}
		writeJSON(w, map[string]string{"status": "ok", "folder": req.Name})
	case http.MethodDelete:
		name := r.PathValue("name")
		if name == "" {
			writeError(w, http.StatusBadRequest, "name required")
			return
		}
		if err := s.folderStore.DeleteFolder(s.usernameFromRequest(r), name); err != nil {
			writeInternalError(w, "delete folder", err)
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
