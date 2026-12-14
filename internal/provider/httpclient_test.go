package provider

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/peterwwillis/zop/internal/config"
)

func TestNewHTTPClientBoundsConnectionSetupOnly(t *testing.T) {
	client := NewHTTPClient()

	// A whole-request timeout would cut a streaming completion off mid-reply,
	// so the bound must live in the transport and in per-call contexts instead.
	require.Zero(t, client.Timeout, "provider client must not set a whole-request timeout")

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok, "provider client must use a bounded transport")
	require.NotNil(t, transport.DialContext, "dialing must be bounded")
	require.Equal(t, providerTLSHandshake, transport.TLSHandshakeTimeout)
	require.Equal(t, providerIdleConnTimeout, transport.IdleConnTimeout)
}

func TestWithModelListTimeoutSetsDefaultDeadline(t *testing.T) {
	ctx, cancel := WithModelListTimeout(context.Background())
	defer cancel()

	deadline, ok := ctx.Deadline()
	require.True(t, ok, "model listing must carry a deadline")
	require.WithinDuration(t, time.Now().Add(ModelListTimeout), deadline, 5*time.Second)
}

func TestWithModelListTimeoutKeepsEarlierCallerDeadline(t *testing.T) {
	parent, cancelParent := context.WithTimeout(context.Background(), time.Second)
	defer cancelParent()

	ctx, cancel := WithModelListTimeout(parent)
	defer cancel()

	parentDeadline, ok := parent.Deadline()
	require.True(t, ok)
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	require.Equal(t, parentDeadline, deadline, "a caller's shorter deadline must win")
}

// roundTripFunc lets a test answer an HTTP request without a server.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestListModelsAppliesTimeout proves the model-listing bound is applied inside
// the provider, so every caller gets it — including the controller build, which
// used to call ListModels with a bare context.Background().
func TestListModelsAppliesTimeout(t *testing.T) {
	prov, err := newAnthropic(config.ProviderConfig{})
	require.NoError(t, err)

	var gotDeadline time.Time
	prov.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var ok bool
		gotDeadline, ok = req.Context().Deadline()
		require.True(t, ok, "model listing request must carry a deadline")
		return nil, errors.New("no network in tests")
	})}

	_, err = prov.ListModels(context.Background())
	require.Error(t, err)
	require.WithinDuration(t, time.Now().Add(ModelListTimeout), gotDeadline, 5*time.Second)
}
