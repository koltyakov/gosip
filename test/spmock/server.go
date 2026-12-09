// Package spmock is an in-process emulation of SharePoint and the identity
// providers gosip authenticates against. It lets the whole test suite run
// without a SharePoint environment or network access.
//
// A Server listens on loopback (TLS and plain HTTP) and routes requests by
// their Host header. Its Transport dials every registered virtual host
// (contoso.sharepoint.com, login.microsoftonline.com, ...) to those
// listeners, so production code talks real HTTP, TLS and NTLM to the mock.
// Install makes the transport the process default, including for the
// go-autorest/adal senders used by Azure AD strategies.
package spmock

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/Azure/go-autorest/tracing"
)

// Server is a set of virtual hosts served from loopback listeners
type Server struct {
	tlsSrv   *httptest.Server
	plainSrv *httptest.Server

	mu    sync.RWMutex
	hosts map[string]http.Handler

	transport *http.Transport

	// Directory of identities, apps and issued credentials shared by all hosts
	Directory *Directory

	// Webhooks receives SharePoint list subscription notifications at WebhookURL
	Webhooks *WebhookReceiver

	// SharePoint sites by host name
	sitesMu sync.RWMutex
	sites   map[string]*Site

	installed   bool
	prevDefault http.RoundTripper
}

type connStateKey struct{}

// New starts a mock server with all the default virtual hosts registered
func New() *Server {
	s := &Server{
		hosts:     map[string]http.Handler{},
		sites:     map[string]*Site{},
		Directory: newDirectory(),
		Webhooks:  &WebhookReceiver{},
	}

	handler := http.HandlerFunc(s.serveHTTP)
	connContext := func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, connStateKey{}, &connState{})
	}

	s.tlsSrv = httptest.NewUnstartedServer(handler)
	s.tlsSrv.Config.ConnContext = connContext
	// Browsers (on-demand auth tests) probe with plain HTTP, handshake noise is not useful
	s.tlsSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.tlsSrv.EnableHTTP2 = false
	s.tlsSrv.StartTLS()

	s.plainSrv = httptest.NewUnstartedServer(handler)
	s.plainSrv.Config.ConnContext = connContext
	s.plainSrv.Start()

	s.transport = &http.Transport{
		DialContext:           s.dialContext,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test-only loopback mock
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	s.registerDefaults()

	return s
}

// Start creates a server and installs it as the process default transport
func Start() *Server {
	s := New()
	s.Install()
	return s
}

// Handle registers a handler for a virtual host name
func (s *Server) Handle(host string, handler http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hosts[strings.ToLower(host)] = handler
}

func (s *Server) handler(host string) http.Handler {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hosts[strings.ToLower(host)]
}

// Transport returns an HTTP transport which routes virtual hosts to the mock
func (s *Server) Transport() *http.Transport { return s.transport }

// Client returns an HTTP client bound to the mock transport
func (s *Server) Client() *http.Client { return &http.Client{Transport: s.transport} }

// TLSAddr returns the loopback address of the TLS listener
func (s *Server) TLSAddr() string { return s.tlsSrv.Listener.Addr().String() }

// Install makes the mock the default HTTP transport of the process.
// It also routes go-autorest and adal senders (Azure AD auth) to the mock.
func (s *Server) Install() {
	activeMu.Lock()
	defer activeMu.Unlock()
	s.prevDefault = http.DefaultTransport
	http.DefaultTransport = s.transport
	active = s
	s.installed = true
	// Autorest/adal build their own senders, wrapping them with a tracer's
	// transport when one is registered; the delegate resolves the active mock
	// at request time as the senders are created once per process.
	tracing.Register(mockTracer{})
}

// Close stops listeners and restores the default transport
func (s *Server) Close() {
	activeMu.Lock()
	if s.installed {
		http.DefaultTransport = s.prevDefault
		if active == s {
			active = nil
		}
		s.installed = false
	}
	activeMu.Unlock()
	s.transport.CloseIdleConnections()
	s.tlsSrv.Close()
	s.plainSrv.Close()
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	handler := s.handler(host)
	if handler == nil {
		http.Error(w, "unknown host "+host, http.StatusBadGateway)
		return
	}
	handler.ServeHTTP(w, r)
}

func (s *Server) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if isLoopback(host) {
		return dialer.DialContext(ctx, network, addr)
	}
	if s.handler(host) == nil {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	target := s.plainSrv.Listener.Addr().String()
	if port == "443" {
		target = s.tlsSrv.Listener.Addr().String()
	}
	return dialer.DialContext(ctx, network, target)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// connState keeps per-connection data, e.g. NTLM authenticated sessions
type connState struct {
	mu        sync.Mutex
	challenge []byte
	principal *Principal
}

func getConnState(r *http.Request) *connState {
	if cs, ok := r.Context().Value(connStateKey{}).(*connState); ok {
		return cs
	}
	return &connState{}
}

/* Active server delegate for long-lived senders */

var (
	activeMu sync.RWMutex
	active   *Server
)

type mockTracer struct{}

func (mockTracer) NewTransport(_ *http.Transport) http.RoundTripper { return activeTransport{} }
func (mockTracer) StartSpan(ctx context.Context, _ string) context.Context {
	return ctx
}
func (mockTracer) EndSpan(_ context.Context, _ int, _ error) {}

type activeTransport struct{}

func (activeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	activeMu.RLock()
	s := active
	activeMu.RUnlock()
	if s == nil {
		return http.DefaultTransport.RoundTrip(req)
	}
	return s.transport.RoundTrip(req)
}
