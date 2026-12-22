package provider

import (
	"context"
	"net"
	"net/http"
	"time"
)

// Connection-setup bounds for provider traffic. A provider that accepts a TCP
// connection and then never answers leaves a request parked forever unless the
// setup steps are bounded (ding-c79b784d).
const (
	providerDialTimeout     = 15 * time.Second
	providerTLSHandshake    = 15 * time.Second
	providerIdleConnTimeout = 90 * time.Second
	providerKeepAlive       = 30 * time.Second
	providerExpectContinue  = 1 * time.Second
)

// ModelListTimeout bounds one model-listing round trip. Listing models is a
// small metadata request: if the provider does not answer inside this window it
// is unreachable, and parking the caller (a UI request, or a controller build
// holding a boot single-flight) is worse than reporting that no models listed.
const ModelListTimeout = 20 * time.Second

// NewHTTPClient returns the HTTP client used for provider traffic.
//
// There is deliberately no http.Client.Timeout: completions stream for minutes
// and a whole-request deadline would cut a long reply off mid-stream. The parts
// that must never hang forever are bounded instead: connection setup (dial,
// TLS handshake) here, and each non-streaming call with a context deadline
// (see WithModelListTimeout).
func NewHTTPClient() *http.Client {
	return &http.Client{Transport: NewTransport()}
}

// NewTransport returns the transport used by NewHTTPClient. It clones the
// defaults so proxy settings and HTTP/2 support match http.DefaultTransport,
// then bounds connection setup.
func NewTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   providerDialTimeout,
		KeepAlive: providerKeepAlive,
	}).DialContext
	transport.TLSHandshakeTimeout = providerTLSHandshake
	transport.IdleConnTimeout = providerIdleConnTimeout
	transport.ExpectContinueTimeout = providerExpectContinue
	return transport
}

// WithModelListTimeout bounds a model-listing call. An earlier deadline on ctx
// still wins, so a caller with its own bound keeps it.
func WithModelListTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, ModelListTimeout)
}
