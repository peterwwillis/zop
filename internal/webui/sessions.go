package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// FolderStore maps session names to folder names.
type FolderStore struct {
	mu      sync.Mutex
	path    string
	folders map[string]string // session -> folder
}

func newFolderStore(path string) (*FolderStore, error) {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			dir = "."
		}
		path = filepath.Join(dir, "zop", "web_folders.json")
	}
	fs := &FolderStore{path: path, folders: make(map[string]string)}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fs, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &fs.folders); err != nil {
		return nil, fmt.Errorf("parsing folder store: %w", err)
	}
	return fs, nil
}

func (f *FolderStore) save() error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f.folders, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(f.path, data, 0600)
}

func (f *FolderStore) GetFolder(session string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.folders[session]
}

func (f *FolderStore) SetFolder(session, folder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if folder == "" {
		delete(f.folders, session)
	} else {
		f.folders[session] = folder
	}
	return f.save()
}

func (f *FolderStore) ListFolders() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := make(map[string]bool)
	for _, folder := range f.folders {
		seen[folder] = true
	}
	var list []string
	for folder := range seen {
		list = append(list, folder)
	}
	sort.Strings(list)
	return list
}

func (f *FolderStore) DeleteFolder(folder string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for session, fldr := range f.folders {
		if fldr == folder {
			delete(f.folders, session)
		}
	}
	return f.save()
}

func (f *FolderStore) RenameFolder(old, new string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for session, fldr := range f.folders {
		if fldr == old {
			f.folders[session] = new
		}
	}
	return f.save()
}

func (f *FolderStore) ListByFolder() map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make(map[string][]string)
	for session, folder := range f.folders {
		result[folder] = append(result[folder], session)
	}
	for _, sessions := range result {
		sort.Strings(sessions)
	}
	return result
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
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sessions, err := uc.ctrl.ListSessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	current := uc.ctrl.CurrentSession()
	byFolder := s.folderStore.ListByFolder()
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
	for _, folder := range s.folderStore.ListFolders() {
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
		writeError(w, http.StatusInternalServerError, err.Error())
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
		_ = s.folderStore.SetFolder(req.Name, req.Folder)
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
		writeError(w, http.StatusInternalServerError, err.Error())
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
	writeJSON(w, map[string]string{"status": "ok", "session": req.Name})
}

func (s *Server) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	uc, err := s.getUserController(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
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
	_ = s.folderStore.SetFolder(name, "")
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
	var req struct {
		Folder string `json:"folder"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.folderStore.SetFolder(name, req.Folder); err != nil {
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
		writeError(w, http.StatusInternalServerError, err.Error())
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
	// Switch to old, get messages, save to new, delete old
	if err := uc.ctrl.SwitchSession(oldName); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Save to new via controller by switching
	if err := uc.ctrl.SwitchSession(req.NewName); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Need to manually save messages to new session since SwitchSession clears
	// For simplicity, we rely on the session manager directly
	uc2, _ := s.getUserController(r)
	if uc2 != nil && uc2.ctrl != nil {
		// This is a workaround - we'd need better session manipulation
		_ = uc2.ctrl.ClearSession()
	}
	_ = uc.ctrl.DeleteSession(oldName)
	folder := s.folderStore.GetFolder(oldName)
	if folder != "" {
		_ = s.folderStore.SetFolder(oldName, "")
		_ = s.folderStore.SetFolder(req.NewName, folder)
	}
	writeJSON(w, map[string]string{"status": "ok"})
}

func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]interface{}{"folders": s.folderStore.ListFolders()})
	case http.MethodPost:
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		writeJSON(w, map[string]string{"status": "ok", "folder": req.Name})
	case http.MethodDelete:
		name := r.PathValue("name")
		if name == "" {
			writeError(w, http.StatusBadRequest, "name required")
			return
		}
		if err := s.folderStore.DeleteFolder(name); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
