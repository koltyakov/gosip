package auth

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/test/spmock"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCookieAndAddinStrategiesKeepFirstClient(t *testing.T) {
	for _, strategy := range []string{"saml", "adfs", "tmg", "fba", "addin"} {
		t.Run(strategy, func(t *testing.T) {
			c, err := NewAuthByStrategy(strategy)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.ParseConfig([]byte(`{"siteUrl":"https://binding.invalid","adfsUrl":"https://adfs.invalid"}`)); err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequest("GET", c.GetSiteURL(), nil)
			bound := errors.New("bound transport")
			first := &gosip.SPClient{Client: http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
				return nil, bound
			})}}
			second := &gosip.SPClient{Client: http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("second transport")
			})}}
			for _, client := range []*gosip.SPClient{first, nil, second} {
				if err := c.SetAuth(req, client); !errors.Is(err, bound) {
					t.Fatalf("SetAuth: %v", err)
				}
			}
			if _, _, err := c.GetAuth(); !errors.Is(err, bound) {
				t.Fatalf("GetAuth: %v", err)
			}
		})
	}
}

type countedBody struct {
	io.ReadCloser
	closes int
}

func (b *countedBody) Close() error { b.closes++; return b.ReadCloser.Close() }

func TestEverySignInResponseIsClosed(t *testing.T) {
	srv := spmock.New()
	defer srv.Close()
	for _, name := range []string{"spo-user", "spo-adfs", "onprem-adfs", "onprem-wap-adfs"} {
		t.Run(name, func(t *testing.T) {
			p, err := spmock.WriteConfig(t.TempDir(), name)
			if err != nil {
				t.Fatal(err)
			}
			c, err := NewAuthFromFile(p)
			if err != nil {
				t.Fatal(err)
			}
			var bodies []*countedBody
			client := &gosip.SPClient{Client: http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
				resp, err := srv.Transport().RoundTrip(req)
				if err == nil {
					body := &countedBody{ReadCloser: resp.Body}
					resp.Body = body
					bodies = append(bodies, body)
					// Fail the last exchange so repeated runs can't hit the credential cache.
					if strings.HasPrefix(req.URL.Path, "/_forms/") || req.URL.Path == "/_trust/" {
						resp.Header.Del("Set-Cookie")
					}
				}
				return resp, err
			})}}
			req, _ := http.NewRequest("GET", c.GetSiteURL(), nil)
			if err := c.SetAuth(req, client); err == nil || !strings.Contains(err.Error(), "authentication cookie") {
				t.Fatalf("final exchange: %v", err)
			}
			if len(bodies) < 2 {
				t.Fatal("expected a multi-request sign-in")
			}
			for i, body := range bodies {
				if body.closes != 1 {
					t.Errorf("response %d was closed %d times", i, body.closes)
				}
			}
		})
	}
}
