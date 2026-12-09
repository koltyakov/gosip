package ntlm

import (
	"io"
	"net/http"
	"sync"

	"github.com/Azure/go-ntlmssp"
)

// transport is an NTLM/Negotiate authenticating round tripper.
//
// NTLM authenticates connections: the handshake (challenge and response) must
// complete on the connection it started on. With a shared connection pool,
// concurrent requests take each other's connections between handshake steps
// and the server rejects the handshake (401). So each request, including its
// handshake, runs in a lane: a copy of the base transport used exclusively until
// the response body is closed. Lanes are reused, connections stay authenticated.
//
// Base transports which can't be copied (not *http.Transport) are used directly.
type transport struct {
	base  http.RoundTripper
	lanes *http.Transport // template of lanes, nil when lanes are not supported

	mu   sync.Mutex
	idle []*http.Transport
}

func newTransport(base http.RoundTripper) *transport {
	t := &transport{base: base}
	if tr, ok := base.(*http.Transport); ok {
		t.lanes = tr
	}
	return t
}

// BaseTransport returns the transport NTLM negotiation runs over
func (t *transport) BaseTransport() http.RoundTripper { return t.base }

// RoundTrip performs a request with NTLM/Negotiate authentication
func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.lanes == nil {
		return ntlmssp.Negotiator{RoundTripper: t.base}.RoundTrip(req)
	}

	lane := t.acquire()
	resp, err := ntlmssp.Negotiator{RoundTripper: lane}.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		t.release(lane)
		return resp, err
	}
	// The lane's connection is busy until the response body is consumed
	resp.Body = &laneBody{ReadCloser: resp.Body, release: func() { t.release(lane) }}
	return resp, nil
}

func (t *transport) acquire() *http.Transport {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := len(t.idle); n > 0 {
		lane := t.idle[n-1]
		t.idle = t.idle[:n-1]
		return lane
	}
	return t.lanes.Clone()
}

func (t *transport) release(lane *http.Transport) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.idle = append(t.idle, lane)
}

// CloseIdleConnections closes idle connections of all lanes
func (t *transport) CloseIdleConnections() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, lane := range t.idle {
		lane.CloseIdleConnections()
	}
	if ci, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		ci.CloseIdleConnections()
	}
}

// laneBody releases a lane once the response body is closed
type laneBody struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (b *laneBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.release)
	return err
}
