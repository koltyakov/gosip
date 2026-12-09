package saml

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth/internal/authutil"
	h "github.com/koltyakov/gosip/test/helpers"
	"github.com/koltyakov/gosip/test/spmock"
	u "github.com/koltyakov/gosip/test/utils"
)

// stubOnline registers Microsoft Online login and SharePoint sign in handlers
// for a dedicated host on a private mock server
func stubOnline(t *testing.T, host string, extSTS http.HandlerFunc, signIn http.HandlerFunc) *http.Client {
	t.Helper()
	srv := spmock.New()
	t.Cleanup(srv.Close)
	srv.Handle("login.microsoftonline.com", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.ToLower(r.URL.Path) {
		case "/getuserrealm.srf":
			_, _ = fmt.Fprint(w, `{"NameSpaceType":"Managed"}`)
		case "/extsts.srf":
			extSTS(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	srv.Handle(host, signIn)
	return srv.Client()
}

func stsResponse(token, expires string) string {
	return `<S:Envelope xmlns:S="http://www.w3.org/2003/05/soap-envelope"><S:Body>` +
		`<RequestSecurityTokenResponse><Lifetime><Created>2020-01-01T00:00:00Z</Created><Expires>` + expires + `</Expires></Lifetime>` +
		`<RequestedSecurityToken><BinarySecurityToken>` + token + `</BinarySecurityToken></RequestedSecurityToken>` +
		`</RequestSecurityTokenResponse></S:Body></S:Envelope>`
}

func TestOnlineFlowCookiesAndExpiry(t *testing.T) {
	const host = "cookies.sharepoint.com"
	client := stubOnline(t, host,
		func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, stsResponse("t=token", "not-a-date"))
		},
		func(w http.ResponseWriter, _ *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: "fed", Path: "/", HttpOnly: true, Secure: true})
			http.SetCookie(w, &http.Cookie{Name: "rtFa", Value: "rt", Path: "/", Domain: "sharepoint.com", HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "Other", Value: "x"})
			w.WriteHeader(http.StatusFound)
		},
	)

	cnfg := &AuthCnfg{SiteURL: "https://" + host + "/sites/test", Username: "user@cookies.onmicrosoft.com", Password: "pass"}
	cookie, exp, err := getAuth(context.Background(), cnfg, client)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "FedAuth=fed; rtFa=rt; " {
		t.Errorf("unexpected cookie header: %q", cookie)
	}
	// Unknown expiry must not be cached forever
	ttl := time.Until(time.Unix(exp, 0))
	if ttl <= 0 || ttl > authutil.FallbackTTL+time.Second {
		t.Errorf("unexpected expiry with unparsable lifetime: %s", ttl)
	}
	if _, cacheExp, found := storage.GetWithExpiration(host + "@saml@" + cnfg.Username + "@" + cnfg.Password); !found || cacheExp.IsZero() {
		t.Error("token should be cached with an expiration")
	}
}

func TestOnlineFlowErrors(t *testing.T) {
	t.Run("Fault", func(t *testing.T) {
		const host = "fault.sharepoint.com"
		client := stubOnline(t, host,
			func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, `<S:Envelope xmlns:S="http://www.w3.org/2003/05/soap-envelope"><S:Body><S:Fault><S:Reason><S:Text>Authentication Failure</S:Text></S:Reason></S:Fault></S:Body></S:Envelope>`)
			},
			func(w http.ResponseWriter, _ *http.Request) { t.Error("sign in should not be called") },
		)
		cnfg := &AuthCnfg{SiteURL: "https://" + host + "/sites/test", Username: "user@fault.onmicrosoft.com", Password: "pass"}
		if _, _, err := getAuth(context.Background(), cnfg, client); err == nil || !strings.Contains(err.Error(), "Authentication Failure") {
			t.Errorf("expected STS fault error, got %v", err)
		}
		if _, found := storage.Get(host + "@saml@" + cnfg.Username + "@" + cnfg.Password); found {
			t.Error("failed auth should not be cached")
		}
	})

	t.Run("NoCookies", func(t *testing.T) {
		const host = "nocookies.sharepoint.com"
		client := stubOnline(t, host,
			func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, stsResponse("t=token", time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
			},
			func(w http.ResponseWriter, _ *http.Request) {
				http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: ""})
				http.SetCookie(w, &http.Cookie{Name: "rtFa", Value: "old", MaxAge: -1})
				w.WriteHeader(http.StatusForbidden)
			},
		)
		cnfg := &AuthCnfg{SiteURL: "https://" + host + "/sites/test", Username: "user@nocookies.onmicrosoft.com", Password: "pass"}
		if _, _, err := getAuth(context.Background(), cnfg, client); err == nil {
			t.Error("empty cookie should be an error")
		}
		if _, found := storage.Get(host + "@saml@" + cnfg.Username + "@" + cnfg.Password); found {
			t.Error("empty cookie should not be cached")
		}
	})

	t.Run("CanceledContext", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cnfg := &AuthCnfg{SiteURL: "https://canceled.sharepoint.com/sites/test", Username: "user@canceled.onmicrosoft.com", Password: "pass"}
		if _, _, err := getAuth(ctx, cnfg, &http.Client{}); err == nil {
			t.Error("canceled context should stop auth requests")
		}
	})
}

// Auth flows must not change redirect policy of the client used for API requests
func TestSetAuthKeepsClientRedirects(t *testing.T) {
	if !h.ConfigExists(cnfgPaths[0]) {
		t.Skip("No auth config provided")
	}
	cnfg := &AuthCnfg{}
	if err := cnfg.ReadConfig(u.ResolveCnfgPath(cnfgPaths[0])); err != nil {
		t.Fatal(err)
	}
	client := &gosip.SPClient{AuthCnfg: cnfg}
	storage.Flush() // the auth flow must run, not the cache

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			req, _ := http.NewRequest("GET", cnfg.SiteURL, nil)
			if err := cnfg.SetAuth(req, client); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if client.CheckRedirect != nil {
		t.Error("SetAuth should not modify SPClient's CheckRedirect")
	}
}

func TestGoStringHidesSecrets(t *testing.T) {
	cnfg := &AuthCnfg{SiteURL: "https://contoso.sharepoint.com", Username: "user", Password: "secret-password"}
	s := fmt.Sprintf("%#v", cnfg)
	if strings.Contains(s, "secret-password") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
	other := &AuthCnfg{SiteURL: "https://contoso.sharepoint.com", Username: "user", Password: "another"}
	if s == fmt.Sprintf("%#v", other) {
		t.Error("configs with different secrets should be distinguishable")
	}
}
