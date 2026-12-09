package spmock

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Site URLs per authentication scenario
var (
	NTLMSiteURL    = "https://" + NTLMHost + OnPremSiteRe
	ADFSSiteURL    = "https://" + ADFSSPHost + OnPremSiteRe
	WAPSiteURL     = "https://" + WAPHost + OnPremSiteRe
	WAPADFSSiteURL = "https://" + WAPADFSHost + OnPremSiteRe
	FBASiteURL     = "https://" + FBAHost + OnPremSiteRe
	TMGSiteURL     = "https://" + TMGHost + OnPremSiteRe
)

// Configs are private.json style configurations for every supported strategy,
// named after `config/samples/private.<name>.json`
var Configs = map[string]map[string]any{
	"spo-user": {
		"strategy": "saml", "siteUrl": SPOSiteURL, "username": SPOUser, "password": Password,
	},
	"spo-adfs": {
		"strategy": "saml", "siteUrl": SPOSiteURL, "username": FederatedUser, "password": Password,
	},
	"spo-addin": {
		"strategy": "addin", "siteUrl": SPOSiteURL, "clientId": AddinClientID, "clientSecret": AddinClientSecret,
	},
	"spo-azurecert": {
		"strategy": "azurecert", "siteUrl": SPOSiteURL, "tenantId": TenantID, "clientId": AzureAppClientID,
		"certPath": "cert.pfx", "certPass": AppCertPassword,
	},
	"spo-azurecreds": {
		"strategy": "azurecreds", "siteUrl": SPOSiteURL, "tenantId": TenantID, "clientId": AzurePublicClientID,
		"username": SPOUser, "password": Password,
	},
	"spo-azureenv": {
		"strategy": "azureenv", "siteUrl": SPOSiteURL, "env": map[string]string{
			"AZURE_TENANT_ID":     TenantID,
			"AZURE_CLIENT_ID":     AzureAppClientID,
			"AZURE_CLIENT_SECRET": AzureAppClientSecret,
		},
	},
	"spo-device": {
		"strategy": "device", "siteUrl": SPOSiteURL, "clientId": AzurePublicClientID, "tenantId": TenantID,
	},
	"ondemand": {
		"strategy": "ondemand", "siteUrl": SPOSiteURL,
	},
	"anon": {
		"strategy": "anonymous", "siteUrl": SPOSiteURL,
	},
	"onprem-ntlm": {
		"strategy": "ntlm", "siteUrl": NTLMSiteURL, "username": OnPremDomain + "\\" + OnPremUser, "password": Password,
	},
	"onprem-adfs": {
		"strategy": "adfs", "siteUrl": ADFSSiteURL, "username": OnPremUPN, "password": Password,
		"relyingParty": RelyingPartySP, "adfsUrl": ADFSURL, "adfsCookie": "FedAuth",
	},
	"onprem-wap": {
		"strategy": "adfs", "siteUrl": WAPSiteURL, "username": OnPremUPN, "password": Password,
		"relyingParty": RelyingPartyWAP, "adfsUrl": ADFSURL, "adfsCookie": "EdgeAccessCookie",
	},
	"onprem-wap-adfs": {
		"strategy": "adfs", "siteUrl": WAPADFSSiteURL, "username": OnPremUPN, "password": Password,
		"relyingParty": RelyingPartyWAP, "adfsUrl": ADFSURL, "adfsCookie": "EdgeAccessCookie",
	},
	"onprem-fba": {
		"strategy": "fba", "siteUrl": FBASiteURL, "username": OnPremUser, "password": Password,
	},
	"onprem-tmg": {
		"strategy": "tmg", "siteUrl": TMGSiteURL, "username": OnPremUPN, "password": Password,
	},
}

// ConfigNames lists available mock configuration names
func ConfigNames() []string {
	names := make([]string, 0, len(Configs))
	for name := range Configs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// WriteConfig writes a mock private config (and certificates it references) to dir
func WriteConfig(dir, name string) (string, error) {
	cnfg, ok := Configs[name]
	if !ok {
		return "", fmt.Errorf("unknown mock config %s", name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if certPath, ok := cnfg["certPath"].(string); ok {
		if err := os.WriteFile(filepath.Join(dir, certPath), AppCertPFX(), 0o600); err != nil {
			return "", err
		}
	}
	data, err := json.MarshalIndent(cnfg, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "private."+name+".json")
	return p, os.WriteFile(p, data, 0o600)
}

// WriteConfigs writes all mock private configs to dir, returning paths by name
func WriteConfigs(dir string) (map[string]string, error) {
	res := map[string]string{}
	for _, name := range ConfigNames() {
		p, err := WriteConfig(dir, name)
		if err != nil {
			return nil, err
		}
		res[name] = p
	}
	return res, nil
}
