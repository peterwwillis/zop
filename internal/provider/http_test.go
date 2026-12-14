package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The shared error decoder must read every envelope the three engines use, so
// an adapter that hits an unexpected shape still reports something readable.
func TestDecodeAPIError(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "openai/anthropic envelope",
			body: `{"error":{"message":"invalid api key","type":"invalid_request_error"}}`,
			want: "invalid api key",
		},
		{
			name: "google envelope with status",
			body: `{"error":{"code":400,"message":"API key not valid","status":"INVALID_ARGUMENT"}}`,
			want: "API key not valid",
		},
		{
			name: "bare string error",
			body: `{"error":"quota exceeded"}`,
			want: "quota exceeded",
		},
		{
			name: "top-level message",
			body: `{"message":"nope"}`,
			want: "nope",
		},
		{
			name: "html from a proxy",
			body: `<html>502 Bad Gateway</html>`,
			want: "",
		},
		{
			name: "envelope without message",
			body: `{"error":{"type":"overloaded_error"}}`,
			want: "",
		},
		{
			name: "empty body",
			body: ``,
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, decodeAPIError([]byte(tc.body)))
		})
	}
}

func TestProviderErrorText(t *testing.T) {
	assert.Equal(t, "invalid api key",
		providerErrorText([]byte(`{"error":{"message":"invalid api key"}}`), "typed fallback"))
	assert.Equal(t, "typed fallback",
		providerErrorText([]byte(`{"error":{"type":"overloaded_error"}}`), "typed fallback"),
		"the adapter's own decoded message is used when the envelope has none")
	assert.Equal(t, "<html>proxy exploded</html>",
		providerErrorText([]byte("<html>proxy exploded</html>"), ""),
		"a non-JSON body is reported verbatim so the operator sees the proxy page")
	assert.Equal(t, "empty error body", providerErrorText(nil, ""))
}

// A failed status must arrive as a StatusError whose text still starts with
// "status N:", because adapters prefix it with their own wording and operators
// grep for that.
func TestProviderHTTPDoStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
	}))
	defer srv.Close()

	endpoint := newProviderHTTP(NewHTTPClient(), srv.URL, nil)
	_, err := endpoint.do(context.Background(), call{method: http.MethodGet, path: "/v1/models"})
	require.Error(t, err)

	var statusErr *StatusError
	require.True(t, errors.As(err, &statusErr), "got %T: %v", err, err)
	assert.Equal(t, http.StatusTooManyRequests, statusErr.Status)
	assert.Equal(t, "slow down", statusErr.Detail, "the provider's message is decoded, not the raw JSON")
	assert.Equal(t, "status 429: slow down", statusErr.Error())
}

// Adapters keep whatever auth header they use, and Content-Type is only sent
// when there is a body.
func TestProviderHTTPAppliesHeaders(t *testing.T) {
	var gotAuth, gotContentType, gotAccept, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("x-goog-api-key")
		gotContentType = r.Header.Get("Content-Type")
		gotAccept = r.Header.Get("Accept")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	endpoint := newProviderHTTP(NewHTTPClient(), srv.URL+"/", map[string]string{"x-goog-api-key": "k"})

	resp, err := endpoint.do(context.Background(), call{method: http.MethodGet, path: "/v1beta/models"})
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	assert.Equal(t, "k", gotAuth)
	assert.Equal(t, "/v1beta/models", gotPath, "a trailing slash in the base URL must not double up")
	assert.Empty(t, gotContentType, "a bodyless call must not claim a JSON body")

	stream, err := endpoint.doStream(context.Background(), call{method: http.MethodPost, path: "/sse", body: []byte(`{}`)})
	require.NoError(t, err)
	require.NoError(t, stream.Close())

	assert.Equal(t, "text/event-stream", gotAccept, "streaming calls announce the accepted type")
	assert.Equal(t, "application/json", gotContentType)
}

// eventStream delivers each event and stops at end of stream.
func TestEventStreamEach(t *testing.T) {
	body := io.NopCloser(strings.NewReader("data: one\n\ndata: two\n\n"))
	stream := newEventStream(body)

	var got []string
	require.NoError(t, stream.each(func(_ string, data []byte) error {
		got = append(got, string(data))
		return nil
	}))
	assert.Equal(t, []string{"one", "two"}, got)
	require.NoError(t, stream.Close())
}
