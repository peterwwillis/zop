package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxErrorBody bounds how much of a failed reply is kept for the error message.
// A gateway that answers with a large HTML page must not have that page copied
// into an error string.
const maxErrorBody = 4096

// providerHTTP is the HTTP plumbing every adapter shares: one client, one base
// URL, and the static headers all requests to that endpoint carry (credentials,
// API version). It deliberately knows nothing about request or response
// payloads - each adapter keeps its own wire format - it only builds the
// request, sends it, and turns a failed status into a decoded error.
type providerHTTP struct {
	client  *http.Client
	baseURL string
	headers map[string]string
}

// newProviderHTTP builds the shared plumbing for one provider endpoint. The
// base URL is stored without a trailing slash so paths can be appended as
// given. Headers are applied verbatim, including empty values: an adapter that
// has always sent an empty credential header keeps doing so.
func newProviderHTTP(client *http.Client, baseURL string, headers map[string]string) *providerHTTP {
	return &providerHTTP{
		client:  client,
		baseURL: strings.TrimRight(baseURL, "/"),
		headers: headers,
	}
}

// call is one request to the provider endpoint: the parts an adapter decides
// (method, path, body) and the one header only streaming calls need.
type call struct {
	method string
	path   string
	body   []byte // nil means "no body" (no Content-Type is sent)
	// accept, when set, is sent as the Accept header.
	accept string
}

// request builds the HTTP request for c.
func (h *providerHTTP) request(ctx context.Context, c call) (*http.Request, error) {
	var body io.Reader
	if c.body != nil {
		body = bytes.NewReader(c.body)
	}
	req, err := http.NewRequestWithContext(ctx, c.method, h.baseURL+c.path, body)
	if err != nil {
		return nil, err
	}
	if c.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.accept != "" {
		req.Header.Set("Accept", c.accept)
	}
	for name, value := range h.headers {
		req.Header.Set(name, value)
	}
	return req, nil
}

// Retry policy for transient provider failures (429 and 5xx). A single failed
// reply used to end the whole turn. The delays are variables so tests can make
// them instant.
const (
	maxRetryAttempts = 3
	maxRetryDelay    = 30 * time.Second
)

var (
	retryBaseDelay = 500 * time.Millisecond
	retrySleep     = sleepContext
)

// sleepContext waits for d or until ctx is done.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryableStatus reports whether a failed status is worth another attempt:
// rate limiting and server errors are transient, other 4xx are not.
func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

// retryDelay returns the wait before the next attempt. A usable Retry-After
// header wins, capped so a hostile or broken value cannot park the turn.
func retryDelay(header string, attempt int) time.Duration {
	if d, ok := parseRetryAfter(header); ok {
		if d > maxRetryDelay {
			return maxRetryDelay
		}
		return d
	}
	delay := retryBaseDelay << (attempt - 1)
	if delay > maxRetryDelay {
		return maxRetryDelay
	}
	return delay
}

// parseRetryAfter reads a Retry-After header given as seconds or an HTTP date.
func parseRetryAfter(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	}
	if when, err := http.ParseTime(value); err == nil {
		d := time.Until(when)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// do sends c and returns the reply. A status of 400 or above is reported as a
// *StatusError: the body is drained (bounded) and closed, so a caller can never
// mistake a proxy error page for a successful reply. A 429 or 5xx is retried a
// bounded number of times, honouring Retry-After; the retry happens before any
// response body is handed to the caller, so a stream that has started is never
// replayed.
func (h *providerHTTP) do(ctx context.Context, c call) (*http.Response, error) {
	for attempt := 1; ; attempt++ {
		req, err := h.request(ctx, c)
		if err != nil {
			return nil, err
		}
		resp, err := h.client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 400 {
			return resp, nil
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		resp.Body.Close()
		statusErr := newStatusError(resp.StatusCode, raw)
		if attempt >= maxRetryAttempts || !retryableStatus(resp.StatusCode) {
			return nil, statusErr
		}
		if err := retrySleep(ctx, retryDelay(resp.Header.Get("Retry-After"), attempt)); err != nil {
			return nil, statusErr
		}
	}
}

// doStream sends c expecting a text/event-stream reply and returns the open
// event stream. The caller must close it.
func (h *providerHTTP) doStream(ctx context.Context, c call) (*eventStream, error) {
	c.accept = "text/event-stream"
	resp, err := h.do(ctx, c)
	if err != nil {
		return nil, err
	}
	return newEventStream(resp.Body), nil
}

// StatusError is a non-2xx provider reply. Detail is the provider's own error
// message when the body carries one, and the trimmed body otherwise; Error
// renders as "status N: detail" so an adapter can prefix it with its own
// wording and keep the message operators already know.
type StatusError struct {
	Status int
	Detail string
}

// Error implements the error interface.
func (e *StatusError) Error() string {
	return fmt.Sprintf("status %d: %s", e.Status, e.Detail)
}

// newStatusError decodes a failed reply body into a StatusError.
func newStatusError(status int, raw []byte) *StatusError {
	return &StatusError{Status: status, Detail: providerErrorText(raw, "")}
}

// providerErrorText returns the message to show for a provider error body: the
// message inside the shared error envelope when the body has one, else the
// fallback the caller already decoded, else the trimmed raw body. Every engine
// in use wraps its error in {"error":{"message":...}}; Anthropic and Google add
// type/status siblings, which stay in the adapters' typed structs because only
// they know how to read them.
func providerErrorText(raw []byte, fallback string) string {
	if msg := decodeAPIError(raw); msg != "" {
		return msg
	}
	if fallback != "" {
		return fallback
	}
	if trimmed := strings.TrimSpace(string(raw)); trimmed != "" {
		return trimmed
	}
	return "empty error body"
}

// decodeAPIError extracts the human-readable message from an error body. It
// accepts {"error":{"message":"..."}} (OpenAI, Anthropic, Google),
// {"error":"..."} and a bare {"message":"..."}. It returns "" when the body has
// none of those shapes, for example an HTML page from a proxy.
func decodeAPIError(raw []byte) string {
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ""
	}
	if len(envelope.Error) > 0 {
		var nested struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(envelope.Error, &nested); err == nil && nested.Message != "" {
			return nested.Message
		}
		var plain string
		if err := json.Unmarshal(envelope.Error, &plain); err == nil && plain != "" {
			return plain
		}
	}
	return envelope.Message
}
