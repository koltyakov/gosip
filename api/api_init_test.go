package api

import (
	"fmt"
	"os"
	"path"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koltyakov/gosip"
	a "github.com/koltyakov/gosip/auth"
	"github.com/koltyakov/gosip/auth/ntlm"
	"github.com/koltyakov/gosip/auth/saml"
	h "github.com/koltyakov/gosip/test/helpers"
	"github.com/koltyakov/gosip/test/spmock"
)

var (
	ci         bool
	skip       bool
	heavyTests bool
	envCode    string
	spClient   *gosip.SPClient
	mockSrv    *spmock.Server
	headers    struct {
		verbose         *RequestConfig
		minimalmetadata *RequestConfig
		nometadata      *RequestConfig
	}
)

// Request counters
var requestCntrs = struct {
	Errors    int32
	Responses int32
	Retries   int32
	Requests  int32
}{
	Errors:    0,
	Responses: 0,
	Retries:   0,
	Requests:  0,
}

// TestMain runs API tests against the in-process SharePoint mock by default,
// GOSIP_TEST_ENV=live (shell or .env) targets a real environment instead.
//
// GOSIP_TEST_AUTH selects the auth config the client uses, by name, e.g. "spo-user",
// "spo-addin", "onprem-ntlm" (see config/samples and spmock.Configs):
//   - mock mode: the mock's generated config, "spo-user" by default
//   - live mode: ./config/private.<name>.json; when not set, the legacy
//     ./config/integration/private.<SPAUTH_ENVCODE>.json is used
//
// SPAUTH_ENVCODE ("spo" by default or "2013") tells tests which platform
// features to expect in live mode.
func TestMain(m *testing.M) {
	h.LoadDotEnv()
	setHeadersPresets()

	ci = os.Getenv("SPAUTH_CI") == "true"
	skip = os.Getenv("SPAPI_SKIP_TESTS") == "true"
	heavyTests = os.Getenv("SPAPI_HEAVY_TESTS") == "true"

	if !h.LiveMode() {
		os.Exit(h.RunMocked(m, func(srv *spmock.Server, configs map[string]string) {
			mockSrv = srv
			envCode = "spo"
			heavyTests = true // sub webs provisioning is instant with the mock
			if os.Getenv("GOSIP_TESTS_WEBHOOKS_URL") == "" {
				_ = os.Setenv("GOSIP_TESTS_WEBHOOKS_URL", spmock.WebhookURL)
			}
			cnfgName := os.Getenv("GOSIP_TEST_AUTH")
			if cnfgName == "" {
				cnfgName = "spo-user"
			}
			if cnfgName == "ondemand" {
				fmt.Println("GOSIP_TEST_AUTH=ondemand is not supported with the mock, the strategy requires an interactive browser")
				os.Exit(1)
			}
			cnfgPath, ok := configs[cnfgName]
			if !ok {
				fmt.Printf("unknown GOSIP_TEST_AUTH config %q, available: %v\n", cnfgName, spmock.ConfigNames())
				os.Exit(1)
			}
			authCnfg, err := a.NewAuthFromFile(cnfgPath)
			if err != nil {
				fmt.Printf("can't read mock auth config: %s\n", err)
				os.Exit(1)
			}
			setupClient(&gosip.SPClient{AuthCnfg: authCnfg})
			if spClient == nil {
				os.Exit(1)
			}
		}))
	}

	envCode = os.Getenv("SPAUTH_ENVCODE")
	if envCode == "" && !skip {
		envCode = "spo"
	}

	// Live environment with a named private config, e.g. ./config/private.spo-user.json
	if cnfgName := os.Getenv("GOSIP_TEST_AUTH"); cnfgName != "" && !skip {
		cnfgPath := resolveCnfgPath("./config/private." + cnfgName + ".json")
		authCnfg, err := a.NewAuthFromFile(cnfgPath)
		if err != nil {
			fmt.Printf("Warning: can't read %s: %s\n", cnfgPath, err)
		} else {
			setupClient(&gosip.SPClient{AuthCnfg: authCnfg})
		}
		os.Exit(m.Run())
	}

	envResolver := map[string]func() *gosip.SPClient{
		"spo": func() *gosip.SPClient {
			cnfgPath := "./config/integration/private.spo.json"
			if ci {
				auth := &saml.AuthCnfg{}
				auth.SiteURL = os.Getenv("ENV_SPO_SITEURL")
				auth.Username = os.Getenv("ENV_SPO_USERNAME")
				auth.Password = os.Getenv("ENV_SPO_PASSWORD")
				if err := h.CheckAuthProps(auth, []string{"SiteURL", "Username", "Password"}); err != nil {
					return nil
				}
				return &gosip.SPClient{AuthCnfg: auth}
			}
			authCnfg, err := a.NewAuthFromFile(resolveCnfgPath(cnfgPath))
			if err != nil {
				return nil
			}
			return &gosip.SPClient{AuthCnfg: authCnfg}
		},
		"2013": func() *gosip.SPClient {
			cnfgPath := "./config/integration/private.2013.json"
			auth := &ntlm.AuthCnfg{}
			if err := auth.ReadConfig(resolveCnfgPath(cnfgPath)); err != nil {
				return nil
			}
			if err := h.CheckAuthProps(auth, []string{"SiteURL", "Username", "Password", "Domain"}); err != nil {
				return nil
			}
			return &gosip.SPClient{AuthCnfg: auth}
		},
	}

	if !skip && envResolver[envCode] != nil {
		if client := envResolver[envCode](); client != nil {
			setupClient(client)
		}
		if spClient == nil {
			fmt.Printf("Warning: can't resolve auth context for %s\n", envCode)
		}
	}

	os.Exit(m.Run())
}

// setupClient pre-authenticates the client and applies test hooks and policies
func setupClient(client *gosip.SPClient) {
	// Pre-auth for tests not include auth timing involved
	if _, _, err := client.AuthCnfg.GetAuth(); err != nil {
		fmt.Printf("can't auth, %s\n", err)
		// Force all test being skipped in case of auth issues
		return
	}

	client.Hooks = &gosip.HookHandlers{
		OnError: func(e *gosip.HookEvent) {
			atomic.AddInt32(&requestCntrs.Errors, 1)
		},
		OnResponse: func(e *gosip.HookEvent) {
			atomic.AddInt32(&requestCntrs.Responses, 1)
		},
		OnRetry: func(e *gosip.HookEvent) {
			atomic.AddInt32(&requestCntrs.Retries, 1)
		},
		OnRequest: func(e *gosip.HookEvent) {
			atomic.AddInt32(&requestCntrs.Requests, 1)
		},
	}
	client.RetryPolicies = map[int]int{
		404: 1,
	}
	client.Timeout = 30 * time.Second

	spClient = client
}

func resolveCnfgPath(relativePath string) string {
	_, filename, _, _ := runtime.Caller(1)
	return path.Join(path.Dir(filename), "..", relativePath)
}

func checkClient(t *testing.T) {
	if spClient == nil {
		t.Skip("no auth context provided")
	}
	if os.Getenv("GOMAXPROCS") != "" {
		t.Parallel()
	}
}

func setHeadersPresets() {
	headers.verbose = HeadersPresets.Verbose
	headers.minimalmetadata = HeadersPresets.Minimalmetadata
	headers.nometadata = HeadersPresets.Nometadata
}
