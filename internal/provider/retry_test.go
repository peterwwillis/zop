package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMain makes the retry backoff instant for the whole package so tests that
// exercise 429/5xx replies do not wait real seconds.
func TestMain(m *testing.M) {
	retryBaseDelay = time.Millisecond
	m.Run()
}

// A 429 followed by a 200 succeeds on the retry.
func TestProviderHTTPRetriesThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	endpoint := newProviderHTTP(NewHTTPClient(), srv.URL, nil)
	resp, err := endpoint.do(context.Background(), call{method: http.MethodPost, path: "/v1/chat", body: []byte(`{}`)})
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.EqualValues(t, 2, calls.Load())
}

// A 5xx that never clears is retried to the attempt limit, then reported.
func TestProviderHTTPGivesUpAfterMaxAttempts(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"bad gateway"}}`))
	}))
	defer srv.Close()

	endpoint := newProviderHTTP(NewHTTPClient(), srv.URL, nil)
	_, err := endpoint.do(context.Background(), call{method: http.MethodGet, path: "/v1/models"})
	require.Error(t, err)
	var statusErr *StatusError
	require.True(t, errors.As(err, &statusErr))
	assert.Equal(t, http.StatusBadGateway, statusErr.Status)
	assert.EqualValues(t, maxRetryAttempts, calls.Load())
}

// A 400 is the caller's mistake and is never retried.
func TestProviderHTTPDoesNotRetryBadRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"nope"}}`))
	}))
	defer srv.Close()

	endpoint := newProviderHTTP(NewHTTPClient(), srv.URL, nil)
	_, err := endpoint.do(context.Background(), call{method: http.MethodPost, path: "/v1/chat", body: []byte(`{}`)})
	require.Error(t, err)
	assert.EqualValues(t, 1, calls.Load())
}

// Retry-After is honoured, in seconds or as an HTTP date, and clamped.
func TestRetryDelay(t *testing.T) {
	orig := retryBaseDelay
	retryBaseDelay = 500 * time.Millisecond
	defer func() { retryBaseDelay = orig }()

	assert.Equal(t, 2*time.Second, retryDelay("2", 1), "seconds form")
	assert.Equal(t, 0*time.Second, retryDelay("0", 1), "zero seconds means retry now")
	assert.Equal(t, maxRetryDelay, retryDelay("9999", 1), "a huge value is clamped")

	future := time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat)
	got := retryDelay(future, 1)
	assert.Greater(t, got, time.Duration(0))
	assert.LessOrEqual(t, got, 3*time.Second, "the date form is converted")

	assert.Equal(t, 500*time.Millisecond, retryDelay("", 1))
	assert.Equal(t, 1*time.Second, retryDelay("", 2))
	assert.Equal(t, 2*time.Second, retryDelay("", 3))
	assert.Equal(t, 500*time.Millisecond, retryDelay("garbage", 1), "an unreadable value falls back to backoff")
}

// A cancelled context stops the wait instead of running out the backoff.
func TestProviderHTTPRetryStopsOnCancel(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	orig := retrySleep
	retrySleep = func(ctx context.Context, d time.Duration) error {
		cancel()
		return sleepContext(ctx, d)
	}
	defer func() { retrySleep = orig }()

	endpoint := newProviderHTTP(NewHTTPClient(), srv.URL, nil)
	_, err := endpoint.do(ctx, call{method: http.MethodGet, path: "/v1/models"})
	require.Error(t, err)
	assert.EqualValues(t, 1, calls.Load(), "no second attempt after cancel")
}
