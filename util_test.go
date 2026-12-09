package gosip

import (
	"fmt"
	"net"
	"net/http"
)

type AnonymousCnfg struct {
	SiteURL  string `json:"siteUrl"` // SPSite or SPWeb URL, which is the context target for the API calls
	Strategy string
}

// ReadConfig reads private config with auth options
// noinspection GoUnusedParameter
func (c *AnonymousCnfg) ReadConfig(privateFile string) error { return nil }

// ParseConfig parses credentials from a provided JSON byte array content
// noinspection GoUnusedParameter
func (c *AnonymousCnfg) ParseConfig(bytesValue []byte) error { return nil }

// WriteConfig : writes private config with auth options
// noinspection GoUnusedParameter
func (c *AnonymousCnfg) WriteConfig(privateFile string) error { return nil }

// GetAuth : authenticates, receives access token
func (c *AnonymousCnfg) GetAuth() (string, int64, error) { return "", 0, nil }

// GetSiteURL : gets siteURL
func (c *AnonymousCnfg) GetSiteURL() string { return c.SiteURL }

// GetStrategy : gets auth strategy name
func (c *AnonymousCnfg) GetStrategy() string {
	if c.Strategy != "" {
		return c.Strategy
	}
	return "anonymous"
}

// SetAuth : authenticate request
// noinspection GoUnusedParameter
func (c *AnonymousCnfg) SetAuth(req *http.Request, httpClient *SPClient) error {
	if c.SiteURL == "http://restricted" {
		return fmt.Errorf("can't set auth")
	}
	return nil
}

// Fake server bootstrap helper

func startFakeServer(addr string, handler http.Handler) (*fakeServerCloser, error) {
	if addr == "" {
		addr = "127.0.0.1:0" // a free port, tests can run concurrently
	}
	srv := &http.Server{Addr: addr, Handler: handler}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}

	go func() {
		_ = srv.Serve(listener.(*net.TCPListener))
	}()

	return &fakeServerCloser{srv: srv, URL: "http://" + listener.Addr().String()}, nil
}

// fakeServerCloser shuts down a fake server together with its connections.
// Closing only the listener would leave keep-alive connections served by
// the previous test's handler, as the default transport reuses them.
type fakeServerCloser struct {
	srv *http.Server
	URL string // server base URL
}

func (c *fakeServerCloser) Close() error {
	err := c.srv.Close()
	if tr, ok := http.DefaultTransport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
	return err
}
