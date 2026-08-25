// Package chat provides conversation session management for zop.
package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/peterwwillis/zop/internal/fsutil"
	"github.com/peterwwillis/zop/internal/provider"
)

// validNameRegex matches the characters allowed in session names. Names are
// used as filenames (<name>.json), so path separators and control characters
// are excluded; spaces and common punctuation are allowed so human-friendly
// chat titles like "The roman republic" work in the web UI.
var validNameRegex = regexp.MustCompile(`^[a-zA-Z0-9 ._,'!&()+\-]+$`)

// maxSessionNameLen caps session name length (file-name friendly).
const maxSessionNameLen = 100

const autoSessionStateFile = ".auto_sessions_state"

type autoSessionState struct {
	LastByAgent map[string]string `json:"last_by_agent"`
}

type SessionMetadata struct {
	SessionID   string  `json:"session_id"`
	Agent       string  `json:"agent"`
	ConfigFile  string  `json:"config_file,omitempty"`
	Verbose     bool    `json:"verbose,omitempty"`
	Debug       bool    `json:"debug,omitempty"`
	NoTools     bool    `json:"no_tools,omitempty"`
	NoStream    bool    `json:"no_stream,omitempty"`
	Voice       bool    `json:"voice,omitempty"`
	VoiceManual bool    `json:"voice_manual,omitempty"`
	TTS         bool    `json:"tts,omitempty"`
	TTSSpeed    float32 `json:"tts_speed,omitempty"`
	TTSDelay    int     `json:"tts_delay,omitempty"`
	TTSModel    string  `json:"tts_model,omitempty"`
	WakeWord    string  `json:"wake_word,omitempty"`
	StopWord    string  `json:"stop_word,omitempty"`
	System      string  `json:"system,omitempty"`
	Interactive bool    `json:"interactive,omitempty"`
}

// Manager persists and retrieves chat sessions on the local filesystem.
// All Manager methods serialize on mu so concurrent callers (e.g. parallel
// web requests) cannot race session, metadata, or auto-state files.
type Manager struct {
	mu  sync.Mutex // serializes all file operations on dir
	dir string
}

// NewManager returns a Manager that stores sessions under dir.
// If dir is empty, the OS cache directory is used.
func NewManager(dir string) (*Manager, error) {
	if dir == "" {
		if cache, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(cache, "zop", "sessions")
		} else if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".cache", "zop", "sessions")
		} else {
			dir = "sessions"
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("creating session dir %q: %w", dir, err)
	}
	return &Manager{dir: dir}, nil
}

// sessionPath returns the file path for the named session.
func (m *Manager) sessionPath(name string) string {
	return filepath.Join(m.dir, name+".json")
}

func (m *Manager) autoStatePath() string {
	return filepath.Join(m.dir, autoSessionStateFile)
}

const metadataSuffix = ".meta.json"

func (m *Manager) metadataPath(name string) string {
	return filepath.Join(m.dir, name+".meta.json")
}

// SaveMetadata saves session metadata alongside the session file.
func (m *Manager) SaveMetadata(name string, meta SessionMetadata) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	meta.SessionID = name
	data, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("encoding session metadata: %w", err)
	}
	return fsutil.WriteFileAtomic(m.metadataPath(name), data, 0600)
}

// GetMetadata loads session metadata for a given session name.
func (m *Manager) GetMetadata(name string) (*SessionMetadata, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getMetadataLocked(name)
}

// getMetadataLocked loads session metadata; caller must hold m.mu.
func (m *Manager) getMetadataLocked(name string) (*SessionMetadata, error) {
	data, err := os.ReadFile(m.metadataPath(name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading session metadata %q: %w", name, err)
	}

	var meta SessionMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parsing session metadata %q: %w", name, err)
	}
	return &meta, nil
}

// ValidateName checks that name conforms to naming rules: 1-100 chars drawn
// from letters, digits, spaces, and . _ , ' ! & ( ) + - ; it must not start
// with a dot (hidden files / auto-session state collision) or end with a
// space or dot (invalid on some filesystems).
func ValidateName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("session name must not be empty")
	case len(name) > maxSessionNameLen:
		return fmt.Errorf("session name %q must be at most %d chars", name, maxSessionNameLen)
	case !validNameRegex.MatchString(name):
		return fmt.Errorf("session name %q may only contain letters, digits, spaces, and . _ , ' ! & ( ) + - characters", name)
	case strings.HasPrefix(name, "."):
		return fmt.Errorf("session name %q must not start with a dot", name)
	case strings.HasSuffix(name, " ") || strings.HasSuffix(name, "."):
		return fmt.Errorf("session name %q must not end with a space or dot", name)
	}
	return nil
}

// Exists reports whether a session with the given name already exists.
func (m *Manager) Exists(name string) (bool, error) {
	if err := ValidateName(name); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := os.Stat(m.sessionPath(name))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (m *Manager) loadAutoState() (autoSessionState, error) {
	data, err := os.ReadFile(m.autoStatePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return autoSessionState{LastByAgent: map[string]string{}}, nil
		}
		return autoSessionState{}, fmt.Errorf("reading auto session state: %w", err)
	}

	var state autoSessionState
	if err := json.Unmarshal(data, &state); err != nil {
		return autoSessionState{}, fmt.Errorf("parsing auto session state: %w", err)
	}
	if state.LastByAgent == nil {
		state.LastByAgent = map[string]string{}
	}
	return state, nil
}

func (m *Manager) saveAutoState(state autoSessionState) error {
	if state.LastByAgent == nil {
		state.LastByAgent = map[string]string{}
	}
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encoding auto session state: %w", err)
	}
	return fsutil.WriteFileAtomic(m.autoStatePath(), data, 0600)
}

// GetLastAutoSession returns the last auto-managed interactive session name for
// the provided agent.
func (m *Manager) GetLastAutoSession(agent string) (string, error) {
	if agent == "" {
		agent = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadAutoStateLastByAgent(agent)
}

// loadAutoStateLastByAgent reads the stored value; caller must hold m.mu.
func (m *Manager) loadAutoStateLastByAgent(agent string) (string, error) {
	state, err := m.loadAutoState()
	if err != nil {
		return "", err
	}
	return state.LastByAgent[agent], nil
}

// SetLastAutoSession stores the last auto-managed interactive session name for
// the provided agent. Passing an empty name clears the mapping.
// The load-mutate-save cycle is serialized by the Manager mutex so
// concurrent callers cannot lose each other's updates.
func (m *Manager) SetLastAutoSession(agent, name string) error {
	if agent == "" {
		agent = "default"
	}
	if name != "" {
		if err := ValidateName(name); err != nil {
			return err
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.loadAutoState()
	if err != nil {
		return err
	}
	if name == "" {
		delete(state.LastByAgent, agent)
	} else {
		state.LastByAgent[agent] = name
	}
	return m.saveAutoState(state)
}

// Get loads the message history for a session.
func (m *Manager) Get(name string) ([]provider.Message, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(m.sessionPath(name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading session %q: %w", name, err)
	}

	var msgs []provider.Message
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var msg provider.Message
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			return nil, fmt.Errorf("parsing session %q: %w", name, err)
		}
		msgs = append(msgs, msg)
	}
	return msgs, nil
}

// Save writes the full message history for a session (overwrites previous).
func (m *Manager) Save(name string, msgs []provider.Message) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var sb strings.Builder
	for _, msg := range msgs {
		data, err := json.Marshal(msg)
		if err != nil {
			return fmt.Errorf("marshaling session %q: %w", name, err)
		}
		sb.Write(data)
		sb.WriteByte('\n')
	}
	return fsutil.WriteFileAtomic(m.sessionPath(name), []byte(sb.String()), 0600)
}

// List returns all session names stored in the manager directory.
func (m *Manager) List() ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing sessions: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		// Metadata sidecars (<name>.meta.json) are not sessions.
		if strings.HasSuffix(e.Name(), metadataSuffix) {
			continue
		}
		names = append(names, strings.TrimSuffix(e.Name(), ".json"))
	}
	return names, nil
}

// ErrNotExist is returned (wrapped) when a session does not exist on disk.
// Callers should match with errors.Is instead of string comparison.
var ErrNotExist = errors.New("does not exist")

// Delete removes a session and its metadata sidecar.
func (m *Manager) Delete(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deleteLocked(name)
}

// deleteLocked removes a session and its metadata sidecar; caller must hold m.mu.
func (m *Manager) deleteLocked(name string) error {
	err := os.Remove(m.sessionPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("session %q %w", name, ErrNotExist)
	}
	if err != nil {
		return err
	}
	// Remove the orphaned metadata file if present.
	if err := os.Remove(m.metadataPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing session metadata %q: %w", name, err)
	}
	return nil
}
