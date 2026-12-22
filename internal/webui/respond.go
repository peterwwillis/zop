package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
)

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("[webui] error encoding JSON: %v", err)
	}
}

// writeError is the single error path for the whole API. The Content-Type
// header MUST be set before WriteHeader: once the status line is out, header
// changes are ignored and every error shipped as text/plain, breaking clients
// that parse the {error: msg} envelope.
func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"error": msg}); err != nil {
		log.Printf("[webui] error encoding JSON error body: %v", err)
	}
}

// writeInternalError logs the full error server-side and returns a generic 500
// body. Internal error strings carry disk paths, provider URLs and upstream
// messages; they belong in the log, not in a response. what is a short,
// caller-chosen operation name (e.g. "list sessions") used only for the log.
func writeInternalError(w http.ResponseWriter, what string, err error) {
	log.Printf("[webui] internal error (%s): %v", what, err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// writeBodyError maps a JSON decode error to a status: 413 when the body cap
// installed by authMiddleware tripped (http.MaxBytesReader surfaces as a decode
// error), 400 otherwise.
func writeBodyError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid JSON")
}

// writeUserErr maps authentication failures (no/invalid session cookie) to
// 401 Unauthorized and everything else to 500 Internal Server Error.
// Non-auth errors are logged with method and path: these were previously
// silent 500s (e.g. "client disconnected while building controller" bursts
// during SPA boot) that made E2E failures undiagnosable from server logs.
func writeUserErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNotAuthenticated) {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	// Non-auth errors are internal (controller build, provider, disk). Log the
	// detail, never send it: raw provider/disk strings used to leak in the 500
	// body on every SPA boot failure.
	log.Printf("[webui] %s %s: returning 500: %v", r.Method, sanitizeLogValue(r.URL.Path), err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// sseWriter writes Server-Sent Events.
type sseWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func newSSEWriter(w http.ResponseWriter) (*sseWriter, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("streaming not supported")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return &sseWriter{w: w, flusher: flusher}, nil
}

func (s *sseWriter) WriteEvent(event, data string) error {
	if event != "" {
		fmt.Fprintf(s.w, "event: %s\n", event)
	}
	for _, line := range strings.Split(data, "\n") {
		fmt.Fprintf(s.w, "data: %s\n", line)
	}
	fmt.Fprint(s.w, "\n")
	s.flusher.Flush()
	return nil
}
