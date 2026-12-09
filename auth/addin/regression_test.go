package addin

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/koltyakov/gosip"
	h "github.com/koltyakov/gosip/test/helpers"
	u "github.com/koltyakov/gosip/test/utils"
)

func TestParseRealm(t *testing.T) {
	cases := map[string]string{
		`Basic realm="not \"Bearer\", yet", Bearer realm="a\"b,c"`:                                                                          `a"b,c`,
		`Bearer realm="3f83fe32-29b2-488e-8c3f-c8b7a2e19a2f",client_id="00000003-0000-0ff1-ce00-000000000000",trusted_issuers="00000001@*"`: "3f83fe32-29b2-488e-8c3f-c8b7a2e19a2f",
		`Bearer realm="realm-only"`: "realm-only",
		`Basic realm="other,still basic", BEARER client_id="c", ReAlM = "wanted"`: "wanted",
		`Bearer realm`: "",
		`NTLM`:         "",
		``:             "",
	}
	for header, expected := range cases {
		if realm := parseRealm(header); realm != expected {
			t.Errorf("parseRealm(%q) = %q, expected %q", header, realm, expected)
		}
	}
}

// Realm cached by a first config must be reused as is by other configs
func TestRealmCache(t *testing.T) {
	if !h.ConfigExists(cnfgPath) {
		t.Skip("No auth config provided")
	}
	var realms []string
	for range 2 {
		cnfg := &AuthCnfg{}
		if err := cnfg.ReadConfig(u.ResolveCnfgPath(cnfgPath)); err != nil {
			t.Fatal(err)
		}
		cnfg.Realm = ""
		realm, err := getRealm(context.Background(), cnfg, &http.Client{})
		if err != nil {
			t.Fatal(err)
		}
		realms = append(realms, realm)
	}
	if realms[0] == "" || realms[0] != realms[1] || strings.Contains(realms[1], "Bearer") {
		t.Errorf("unexpected cached realm: %v", realms)
	}
}

func TestConcurrentSetAuth(t *testing.T) {
	if !h.ConfigExists(cnfgPath) {
		t.Skip("No auth config provided")
	}
	cnfg := &AuthCnfg{}
	if err := cnfg.ReadConfig(u.ResolveCnfgPath(cnfgPath)); err != nil {
		t.Fatal(err)
	}
	cnfg.Realm = ""
	client := &gosip.SPClient{AuthCnfg: cnfg}
	storage.Flush()
	var wg sync.WaitGroup
	p := filepath.Join(t.TempDir(), "config.json")
	wg.Go(func() {
		if err := cnfg.WriteConfig(p); err != nil {
			t.Error(err)
		}
	})
	for range 4 {
		wg.Go(func() {
			req, _ := http.NewRequest("GET", cnfg.SiteURL, nil)
			if err := cnfg.SetAuth(req, client); err != nil {
				t.Error(err)
			}
			_ = fmt.Sprintf("%#v", cnfg) // digest cache key is built concurrently
		})
	}
	wg.Wait()
}

func TestGoStringHidesSecrets(t *testing.T) {
	cnfg := &AuthCnfg{SiteURL: "https://contoso.sharepoint.com", ClientID: "id", ClientSecret: "secret-value"}
	s := fmt.Sprintf("%#v", cnfg)
	if strings.Contains(s, "secret-value") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
	cnfg.setRealm("resolved-at-runtime")
	if s != fmt.Sprintf("%#v", cnfg) {
		t.Error("GoString should not depend on runtime resolved Realm")
	}
	explicit := &AuthCnfg{SiteURL: cnfg.SiteURL, ClientID: cnfg.ClientID, ClientSecret: cnfg.ClientSecret, Realm: cnfg.getRealm()}
	if explicit.GoString() == s {
		t.Error("explicit realm used discovery identity")
	}
}

func TestRealmFromMultipleHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("WWW-Authenticate", `Basic realm="other"`)
		w.Header().Add("WWW-Authenticate", `bearer realm="wanted"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	got, err := getRealm(t.Context(), &AuthCnfg{SiteURL: srv.URL}, srv.Client())
	if err != nil || got != "wanted" {
		t.Fatalf("realm %q: %v", got, err)
	}
}

func TestRealmAndLifetimeInTokenCache(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		app := r.FormValue("client_id")
		seconds := "3600"
		if app == "app@expired" {
			seconds = "0"
		}
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"expires_in":%q}`, app, seconds)
	}))
	defer srv.Close()
	for _, realm := range []string{"first", "second", "expired"} {
		storage.Set("https://accounts.accesscontrol.windows.net/metadata/json/1?realm="+realm, srv.URL, time.Hour)
		c := &AuthCnfg{SiteURL: srv.URL, ClientID: "app", Realm: realm}
		for range 2 {
			got, _, err := getAuth(t.Context(), c, srv.Client())
			if err != nil || got != "app@"+realm {
				t.Fatalf("realm %q: %q, %v", realm, got, err)
			}
		}
	}
	if calls != 4 {
		t.Fatalf("token requests: %d, want one for each live realm and two for the expired token", calls)
	}
}
