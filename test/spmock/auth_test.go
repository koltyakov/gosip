package spmock_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth"
	h "github.com/koltyakov/gosip/test/helpers"
	"github.com/koltyakov/gosip/test/spmock"
)

var (
	configs map[string]string
	mockSrv *spmock.Server
)

func TestMain(m *testing.M) {
	if h.LiveMode() {
		os.Exit(0) // the mock is not used in live mode
	}
	os.Exit(h.RunMocked(m, func(srv *spmock.Server, cnfgs map[string]string) {
		mockSrv, configs = srv, cnfgs
	}))
}

// TestStrategies authenticates with every strategy end to end:
// token/cookie acquisition, form digest and an API request
func TestStrategies(t *testing.T) {
	for _, name := range spmock.ConfigNames() {
		switch name {
		case "anon":
			continue // anonymous access is not enabled on the mock sites
		case "ondemand":
			continue // browser flow is covered in auth/ondemand tests
		}
		t.Run(name, func(t *testing.T) {
			cnfg, err := auth.NewAuthFromFile(configs[name])
			if err != nil {
				t.Fatal(err)
			}
			if err := h.CheckRequest(cnfg, configs[name]); err != nil {
				t.Fatal(err)
			}
			if err := h.CheckDigest(cnfg, configs[name]); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestWrongCredentials makes sure the mock identity providers and sites reject
// wrong secrets, so the auth tests can't pass vacuously
func TestWrongCredentials(t *testing.T) {
	cases := map[string]map[string]any{
		"spo-user":        {"password": "wrong"},
		"spo-adfs":        {"password": "wrong"},
		"spo-addin":       {"clientSecret": "wrong"},
		"spo-azurecert":   {"clientId": "00000000-0000-0000-0000-000000000000"},
		"spo-azurecreds":  {"password": "wrong"},
		"spo-azureenv":    {"env": map[string]string{"AZURE_TENANT_ID": spmock.TenantID, "AZURE_CLIENT_ID": spmock.AzureAppClientID, "AZURE_CLIENT_SECRET": "wrong"}},
		"spo-device":      {"clientId": "00000000-0000-0000-0000-000000000000"},
		"onprem-ntlm":     {"password": "wrong"},
		"onprem-adfs":     {"password": "wrong"},
		"onprem-wap":      {"password": "wrong"},
		"onprem-wap-adfs": {"password": "wrong"},
		"onprem-fba":      {"password": "wrong"},
		"onprem-tmg":      {"password": "wrong"},
		"anon":            {},
	}
	// Device flow tokens are cached per resource, use a site no token was issued for
	mockSrv.AddSite("device.sharepoint.com", "/sites/test", spmock.AuthSPO)
	cases["spo-device"]["siteUrl"] = "https://device.sharepoint.com/sites/test"

	dir := t.TempDir()
	for name, overrides := range cases {
		t.Run(name, func(t *testing.T) {
			cnfgPath := writeConfig(t, dir, name, overrides)
			cnfg, err := auth.NewAuthFromFile(cnfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkRequestNoRetry(cnfg); err == nil {
				t.Error("request with wrong credentials should fail")
			}
		})
	}
}

// TestTokenRevocation checks that the mock site stops accepting revoked sessions
func TestTokenRevocation(t *testing.T) {
	srv := spmock.New()
	defer srv.Close()

	cookies, err := srv.BrowserSignIn(spmock.SPOSiteURL)
	if err != nil {
		t.Fatal(err)
	}
	get := func() int {
		client := srv.Client()
		req, _ := http.NewRequest("GET", spmock.SPOSiteURL+"/_api/web", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := get(); code != 200 {
		t.Fatalf("expected 200, got %d", code)
	}
	srv.Directory.RevokeAll()
	if code := get(); code != 401 {
		t.Fatalf("expected 401 after revocation, got %d", code)
	}
}

// checkRequestNoRetry requests web title failing fast on auth errors
func checkRequestNoRetry(cnfg gosip.AuthCnfg) error {
	client := &gosip.SPClient{
		AuthCnfg:      cnfg,
		RetryPolicies: map[int]int{401: 0},
	}
	req, err := http.NewRequest("GET", cnfg.GetSiteURL()+"/_api/web?$select=Title", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json;odata=verbose")
	resp, err := client.Execute(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	res := struct {
		D struct{ Title string } `json:"d"`
	}{}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}
	if res.D.Title == "" {
		return fmt.Errorf("unexpected response")
	}
	return nil
}

func writeConfig(t *testing.T, dir, name string, overrides map[string]any) string {
	t.Helper()
	cnfg := map[string]any{}
	for k, v := range spmock.Configs[name] {
		cnfg[k] = v
	}
	for k, v := range overrides {
		cnfg[k] = v
	}
	if certPath, ok := cnfg["certPath"].(string); ok {
		if err := os.WriteFile(filepath.Join(dir, certPath), spmock.AppCertPFX(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := json.Marshal(cnfg)
	p := filepath.Join(dir, "private.wrong."+name+".json")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
