package tmg

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/koltyakov/gosip"
)

// newTMGServer emulates TMG forms logon, issueCookie controls whether the logon succeeds
func newTMGServer(t *testing.T, issueCookie bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/CookieAuth.dll" && r.Method == "POST":
			_ = r.ParseForm()
			if got := r.PostForm.Get("curl"); got != "Z2Fsites/test" {
				t.Errorf("redirect query values should be passed as is, got curl=%q", got)
			}
			if r.PostForm.Get("username") != "user" || r.PostForm.Get("password") != "p&ss" {
				t.Errorf("unexpected credentials: %v", r.PostForm)
			}
			http.SetCookie(w, &http.Cookie{Name: "cadata", Value: "deleted", MaxAge: -1})
			if issueCookie {
				http.SetCookie(w, &http.Cookie{Name: "cadata", Value: "tmg-session", Path: "/"})
			}
			w.Header().Set("Location", "/sites/test")
			w.WriteHeader(http.StatusFound)
		case r.Header.Get("Cookie") == "":
			w.Header().Set("Location", "/CookieAuth.dll?GetLogon?curl=Z2Fsites%2Ftest&reason=0&formdir=3")
			w.WriteHeader(http.StatusFound)
		default:
			_, _ = fmt.Fprint(w, "ok")
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTMGFlow(t *testing.T) {
	srv := newTMGServer(t, true)
	cnfg := &AuthCnfg{SiteURL: srv.URL + "/sites/test", Username: "user", Password: "p&ss"}
	client := &gosip.SPClient{AuthCnfg: cnfg}

	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			req, _ := http.NewRequest("GET", cnfg.SiteURL, nil)
			if err := cnfg.SetAuth(req, client); err != nil {
				t.Error(err)
				return
			}
			if !strings.Contains(req.Header.Get("Cookie"), "cadata=tmg-session") {
				t.Errorf("unexpected cookie: %q", req.Header.Get("Cookie"))
			}
		})
	}
	wg.Wait()

	if client.CheckRedirect != nil {
		t.Error("SetAuth should not modify SPClient's CheckRedirect")
	}
}

func TestTMGFlowWithoutCookie(t *testing.T) {
	srv := newTMGServer(t, false)
	cnfg := &AuthCnfg{SiteURL: srv.URL + "/sites/test", Username: "user", Password: "p&ss"}
	if _, _, err := cnfg.GetAuth(); err == nil {
		t.Error("failed logon should be an error")
	}
	if _, found := storage.Get(strings.TrimPrefix(srv.URL, "http://") + "@tmg@user@p&ss"); found {
		t.Error("failed logon should not be cached")
	}
}

func TestGoStringHidesSecrets(t *testing.T) {
	cnfg := &AuthCnfg{SiteURL: "https://contoso.com", Username: "user", Password: "secret-password"}
	if s := fmt.Sprintf("%#v", cnfg); strings.Contains(s, "secret-password") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
}
