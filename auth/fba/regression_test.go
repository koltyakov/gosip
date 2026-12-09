package fba

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/koltyakov/gosip/auth/internal/authutil"
)

func fbaLoginResponse(errorCode string, timeout int) string {
	return `<?xml version="1.0" encoding="utf-8"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body>` +
		`<LoginResponse xmlns="http://schemas.microsoft.com/sharepoint/soap/"><LoginResult>` +
		`<CookieName>FedAuth</CookieName><ErrorCode>` + errorCode + `</ErrorCode>` +
		fmt.Sprintf(`<TimeoutSeconds>%d</TimeoutSeconds>`, timeout) +
		`</LoginResult></LoginResponse></soap:Body></soap:Envelope>`
}

func TestFBAResponses(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		errText string
		ttl     time.Duration
	}{
		{
			name: "ServerError",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, "<html><body>Server Error</body></html>")
			},
			errText: "status: 500",
		},
		{
			name: "NotXML",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = fmt.Fprint(w, "bad gateway")
			},
			errText: "status: 502",
		},
		{
			name: "PasswordNotMatch",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, fbaLoginResponse("PasswordNotMatch", 0))
			},
			errText: "password doesn't match",
		},
		{
			name: "NoCookie",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprint(w, fbaLoginResponse("NoError", 1800))
			},
			errText: "no authentication cookie",
		},
		{
			name: "UnknownTimeout",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: "fed"})
				_, _ = fmt.Fprint(w, fbaLoginResponse("NoError", 0))
			},
			ttl: authutil.FallbackTTL,
		},
		{
			name: "Timeout",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.SetCookie(w, &http.Cookie{Name: "Other", Value: "wrong"})
				http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: "removed", MaxAge: -1})
				http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: "fed"})
				_, _ = fmt.Fprint(w, fbaLoginResponse("NoError", 1800))
			},
			ttl: 29 * time.Minute,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()

			cnfg := &AuthCnfg{SiteURL: srv.URL + "/sites/test", Username: "user", Password: tc.name}
			cookie, exp, err := cnfg.GetAuth()
			if tc.errText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Errorf("expected error containing %q, got %v", tc.errText, err)
				}
				if _, found := storage.Get(strings.TrimPrefix(srv.URL, "http://") + "@fba@user@" + tc.name); found {
					t.Error("failed auth should not be cached")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequest("GET", cnfg.SiteURL, nil)
			if err := cnfg.SetAuth(req, nil); err != nil || req.Header.Get("Cookie") != cookie {
				t.Fatalf("SetAuth after GetAuth: cookie %q, %v", req.Header.Get("Cookie"), err)
			}
			if !strings.HasPrefix(cookie, "FedAuth=fed") {
				t.Errorf("unexpected cookie: %q", cookie)
			}
			ttl := time.Until(time.Unix(exp, 0))
			if ttl <= 0 || ttl > tc.ttl+time.Second || ttl < tc.ttl-5*time.Second {
				t.Errorf("unexpected expiry %s, expected ~%s", ttl, tc.ttl)
			}
		})
	}
}

func TestGoStringHidesSecrets(t *testing.T) {
	cnfg := &AuthCnfg{SiteURL: "https://contoso.com", Username: "user", Password: "secret-password"}
	if s := fmt.Sprintf("%#v", cnfg); strings.Contains(s, "secret-password") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
}
