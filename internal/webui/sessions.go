package webui

import (
	"encoding/json"
	"fmt"
	"github.com/peterwwillis/zop/internal/fsutil"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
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
		writeError(w, http.StatusInternalServerError, err.Error())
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
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	if err := uc.ctrl.SwitchSession(req.Name); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if req.Folder != "" {
		_ = s.folderStore.SetFolder(s.usernameFromRequest(r), uc.ctrl.ResolveSessionName(req.Name), req.Folder)
	}
	// Persist the last active session for this user
	if username := s.usernameFromRequest(r); username != "" {
		if err := s.lastSessionStore.Set(username, req.Name); err != nil {
			log.Printf("[webui] failed to persist last session: %v", err)
		}
	}
	writeJSON(w, map[string]string{"status": "ok", "session": req.Name})
}

func (s *Server) handleSessionSwitch(w http.ResponseWriter, r *http.Request) {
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
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := uc.ctrl.SwitchSession(req.Name); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Persist the last active session for this user
	if username := s.usernameFromRequest(r); username != "" {
		if err := s.lastSessionStore.Set(username, req.Name); err != nil {
			log.Printf("[webui] failed to persist last session: %v", err)
		}
	}
	writeJSON(w, map[string]string{"status": "ok", "session": req.Name})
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
	if err := uc.ctrl.DeleteSession(name); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.folderStore.SetFolder(s.usernameFromRequest(r), uc.ctrl.ResolveSessionName(name), "")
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
	uc, err := s.getUserController(r)
	if err != nil {
		writeUserErr(w, r, err)
		return
	}
	var req struct {
		Folder string `json:"folder"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	// Store the resolved (suffixed) name so folder entries always match the
	// session files the sidebar lists.
	if err := s.folderStore.SetFolder(s.usernameFromRequest(r), uc.ctrl.ResolveSessionName(name), req.Folder); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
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
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if oldName == "" || req.NewName == "" {
		writeError(w, http.StatusBadRequest, "names required")
		return
	}
	if err := uc.ctrl.RenameSession(oldName, req.NewName); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Folder and last-session bookkeeping must use the stored (agent-suffixed)
	// session names; raw names here created phantom sidebar entries pointing
	// at transcripts that do not exist on disk.
	user := s.usernameFromRequest(r)
	oldStored := uc.ctrl.ResolveSessionName(oldName)
	newStored := uc.ctrl.ResolveSessionName(req.NewName)
	if folder := s.folderStore.GetFolder(user, oldStored); folder != "" {
		_ = s.folderStore.SetFolder(user, oldStored, "")
		_ = s.folderStore.SetFolder(user, newStored, folder)
	}
	// Update last session reference if the renamed session was the current one
	if user != "" {
		if current := s.lastSessionStore.Get(user); current == oldStored || current == oldName {
			if err := s.lastSessionStore.Set(user, newStored); err != nil {
				log.Printf("[webui] failed to persist last session: %v", err)
			}
		}
	}
	writeJSON(w, map[string]string{"status": "ok"})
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
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		if req.Name == "" {
			writeError(w, http.StatusBadRequest, "folder name required")
			return
		}
		// Persist the folder so it survives reloads and appears in lists (M20).
		if err := s.folderStore.CreateFolder(s.usernameFromRequest(r), req.Name); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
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
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
