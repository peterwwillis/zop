package provider

import (
	"bufio"
	"bytes"
	"io"
	"strings"
)

// eventStream is an open text/event-stream reply: the incremental parser plus
// the response body, so a caller that opens a stream also has the one object it
// must close.
type eventStream struct {
	*sseScanner
	body io.ReadCloser
}

// newEventStream wraps an open SSE response body.
func newEventStream(body io.ReadCloser) *eventStream {
	return &eventStream{sseScanner: newSSEScanner(body), body: body}
}

// Close closes the response body.
func (s *eventStream) Close() error { return s.body.Close() }

// sseScanner parses a text/event-stream one event at a time.
type sseScanner struct {
	br    *bufio.Reader
	event string
	data  bytes.Buffer
}

// newSSEScanner returns a scanner reading from r.
func newSSEScanner(r io.Reader) *sseScanner {
	return &sseScanner{br: bufio.NewReader(r)}
}

// each invokes fn once per event until the stream ends or fn returns an error.
func (s *sseScanner) each(fn func(event string, data []byte) error) error {
	for {
		event, data, ok, err := s.next()
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if err := fn(event, data); err != nil {
			return err
		}
	}
}

// next returns the next event with its joined data payload. ok is false once
// the stream is exhausted. Events are delimited by blank lines; comment lines
// (":...") are ignored; a final event without a trailing blank line is still
// delivered.
func (s *sseScanner) next() (event string, data []byte, ok bool, err error) {
	for {
		line, readErr := s.br.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		switch {
		case trimmed == "":
			if event, data, ok := s.take(); ok {
				return event, data, true, nil
			}
		case strings.HasPrefix(trimmed, ":"):
			// SSE comment / keepalive; ignore.
		case strings.HasPrefix(trimmed, "event:"):
			s.event = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		case strings.HasPrefix(trimmed, "data:"):
			s.data.WriteString(strings.TrimPrefix(strings.TrimPrefix(trimmed, "data:"), " "))
			s.data.WriteByte('\n')
		}
		if readErr != nil {
			if readErr != io.EOF {
				return "", nil, false, readErr
			}
			if event, data, ok := s.take(); ok {
				return event, data, true, nil
			}
			return "", nil, false, nil
		}
	}
}

// take returns the event accumulated so far and resets the scanner for the
// next one. The payload is copied out because the buffer is reused.
func (s *sseScanner) take() (string, []byte, bool) {
	if s.data.Len() == 0 && s.event == "" {
		return "", nil, false
	}
	payload := append([]byte(nil), bytes.TrimSpace(s.data.Bytes())...)
	event := s.event
	s.event = ""
	s.data.Reset()
	return event, payload, true
}

// scanSSE reads a text/event-stream from r and invokes fn once per event with
// the event name (may be empty) and its joined data payload. It is the
// whole-stream form of sseScanner.each; adapters that open a reply through
// providerHTTP.doStream use the scanner directly.
func scanSSE(r io.Reader, fn func(event string, data []byte) error) error {
	return newSSEScanner(r).each(fn)
}
