package app

import (
	"github.com/peterwwillis/zop/internal/chat"
	"github.com/peterwwillis/zop/internal/provider"
)

// transcriptStore is the transcript persistence the Controller depends on:
// one message history per session name, saved as a whole.
//
// The interface is defined HERE, in the consumer package, not in internal/chat:
// the Controller is the only caller, so the seam lists exactly the operations
// it performs and stays free to shrink. internal/chat.Manager implements it
// unchanged (the compile-time assertion below proves it), which keeps the
// package testable with a fake store instead of a filesystem.
//
// Every name passed in is a STORED session name (see sessionNamer): resolving
// a caller-supplied name to its stored form is the Controller's job, not the
// store's.
type transcriptStore interface {
	// Save overwrites the full message history of a session. The Controller
	// calls it once with the history plus the user message, and again at the
	// end of a turn (or of an aborted turn).
	Save(name string, msgs []provider.Message) error
	// Get loads the message history of a session. A missing session yields
	// (nil, nil), so an unpersisted session is not an error.
	Get(name string) ([]provider.Message, error)
	// GetMetadata loads a session's metadata sidecar. A missing sidecar
	// yields (nil, nil).
	GetMetadata(name string) (*chat.SessionMetadata, error)
	// SaveMetadata writes a session's metadata sidecar.
	SaveMetadata(name string, meta chat.SessionMetadata) error
	// List returns the names of all stored sessions.
	List() ([]string, error)
	// Exists reports whether a session is already on disk.
	Exists(name string) (bool, error)
	// Rename moves a session (and its metadata sidecar) to a new name.
	Rename(oldName, newName string) error
	// Delete removes a session (and its metadata sidecar).
	Delete(name string) error
}

// The real implementation is chat.Manager; a build error here means the store
// API and the seam have drifted apart.
var _ transcriptStore = (*chat.Manager)(nil)
