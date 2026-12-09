package auth

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/koltyakov/gosip/auth/azurecert"
	"github.com/koltyakov/gosip/auth/azureenv"
)

func TestReloadRelativeAzureConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("nested", 0700); err != nil {
		t.Fatal(err)
	}
	cert, env := &azurecert.AuthCnfg{}, &azureenv.AuthCnfg{}
	for _, dir := range []string{".", "nested"} {
		path := filepath.Join(dir, "config.json")
		data := []byte(`{"certPath":"cert.pfx","env":{"AZURE_CERTIFICATE_PATH":"cert.pfx","AZURE_AUTH_LOCATION":"auth.json"}}`)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := cert.ReadConfig(path); err != nil {
			t.Fatal(err)
		}
		if err := env.ReadConfig(path); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(dir, "cert.pfx")
		if cert.CertPath != want || env.Env["AZURE_CERTIFICATE_PATH"] != want || env.Env["AZURE_AUTH_LOCATION"] != filepath.Join(dir, "auth.json") {
			t.Fatalf("%s: cert %q, env %v", path, cert.CertPath, env.Env)
		}
	}
}

func TestAuthResolver(t *testing.T) {
	strategies := []string{
		"anonymous",
		"ondemand",
		"azurecert",
		"azurecreds",
		"azureenv",
		"device",
		"addin",
		"adfs",
		"fba",
		"ntlm",
		"saml",
		"tmg",
	}

	for _, strategy := range strategies {
		t.Run(strategy, func(t *testing.T) {
			cnfg, err := NewAuthByStrategy(strategy)
			if err != nil {
				t.Error(err)
			}

			if cnfg.GetStrategy() != strategy {
				t.Errorf("strategy should be %s, but %s", strategy, cnfg.GetStrategy())
			}
		})
	}
}

func TestAuthResolverError(t *testing.T) {
	_, err := NewAuthByStrategy("unknown")
	if err == nil {
		t.Error("should return an error")
	}
}

func TestAuthFileResolver(t *testing.T) {
	// Create temp file with auth config
	file, err := os.CreateTemp("", "private.json")
	if err != nil {
		t.Error(err)
	}
	defer func() { _ = os.Remove(file.Name()) }()

	// Write auth config to the file
	_, err = file.Write([]byte(`{
		"strategy": "saml",
		"siteUrl": "https://contoso.sharepoint.com",
		"username": "user@contoso.onmicrosoft.com",
		"password": "00000000-0000-0000-0000-000000000000"
	}`))
	if err != nil {
		t.Error(err)
	}

	// Resolve auth config from the file
	cnfg, err := NewAuthFromFile(file.Name())
	if err != nil {
		t.Error(err)
	}

	if cnfg.GetStrategy() != "saml" {
		t.Errorf("strategy should be saml, but %s", cnfg.GetStrategy())
	}
}

func TestAuthFileResolverRelativePaths(t *testing.T) {
	// Paths in configs (e.g. azurecert's certPath) are relative to the config file
	dir := t.TempDir()
	cnfgPath := filepath.Join(dir, "private.json")
	if err := os.WriteFile(cnfgPath, []byte(`{
		"strategy": "azurecert",
		"siteUrl": "https://contoso.sharepoint.com",
		"certPath": "cert.pfx"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cnfg, err := NewAuthFromFile(cnfgPath)
	if err != nil {
		t.Fatal(err)
	}
	certPath := cnfg.(*azurecert.AuthCnfg).CertPath
	if filepath.Clean(certPath) != filepath.Join(dir, "cert.pfx") {
		t.Errorf("certPath is not resolved relative to the config file: %s", certPath)
	}
}
