package provider

import (
	"bufio"
	"bytes"
	"io"
	"strings"
)

// scanSSE reads a text/event-stream from r and invokes fn once per event
// with the event name (may be empty) and its joined data payload. Events are
// delimited by blank lines; comment lines (":...") are ignored. Returns when
// the stream ends or fn returns an error.
func scanSSE(r io.Reader, fn func(event string, data []byte) error) error {
	br := bufio.NewReader(r)
	var event string
	var data bytes.Buffer

	flush := func() error {
		if data.Len() == 0 && event == "" {
			return nil
		}
		payload := bytes.TrimSpace(data.Bytes())
		err := fn(event, payload)
		event = ""
		data.Reset()
		return err
	}

	for {
		line, err := br.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		switch {
		case trimmed == "":
			if flushErr := flush(); flushErr != nil {
				return flushErr
			}
		case strings.HasPrefix(trimmed, ":"):
			// SSE comment / keepalive; ignore.
		case strings.HasPrefix(trimmed, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		case strings.HasPrefix(trimmed, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(trimmed, "data:"), " "))
			data.WriteByte('\n')
		}
		if err != nil {
			if err == io.EOF {
				return flush()
			}
			return err
		}
	}
}
