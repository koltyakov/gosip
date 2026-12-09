package ondemand

import (
	"net/http"
	"net/url"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/koltyakov/lorca"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/test/spmock"
)

// TestBrowserFlow runs the actual on-demand flow in headless Chrome against
// the SharePoint mock (Chrome host resolution is mapped to the mock listener).
// Opt-in with GOSIP_BROWSER_TESTS=true as the flow starts Chrome processes.
func TestBrowserFlow(t *testing.T) {
	if os.Getenv("GOSIP_BROWSER_TESTS") != "true" {
		t.Skip("set GOSIP_BROWSER_TESTS=true to run the Chrome based on-demand flow")
	}
	if mockSrv == nil {
		t.Skip("browser flow is tested against the SharePoint mock only")
	}
	if lorca.LocateChrome() == "" {
		t.Skip("Chrome/Chromium is not installed")
	}

	// A dedicated host, so no cached cookies exist for it
	const host = "fabrikam.sharepoint.com"
	mockSrv.AddSite(host, "/sites/test", spmock.AuthSPO)
	siteURL := "https://" + host + "/sites/test"

	_, port, _ := splitPort(mockSrv.TLSAddr())
	cnfg := &AuthCnfg{
		SiteURL: siteURL,
		ChromeArgs: &map[string]string{
			"headless":                  "new",
			"host-resolver-rules":       "MAP * 127.0.0.1:" + port,
			"ignore-certificate-errors": "true",
		},
	}
	if runtime.GOOS == "linux" {
		// CI runners and containers often can't use Chrome's sandbox (root, AppArmor userns restrictions);
		// the browser only talks to the loopback mock here
		(*cnfg.ChromeArgs)["no-sandbox"] = "true"
	}

	type result struct {
		cookie string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		cookie, _, err := cnfg.GetAuth()
		done <- result{cookie, err}
	}()

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.cookie == "" {
			t.Fatal("no auth cookies received from browser flow")
		}
	case <-time.After(60 * time.Second):
		t.Fatal("browser flow timed out")
	}

	// Received cookies authenticate API requests
	if err := checkRequest(cnfg); err != nil {
		t.Error(err)
	}

	if err := cnfg.CleanCookieCache(); err != nil {
		t.Error(err)
	}
}

func checkRequest(cnfg *AuthCnfg) error {
	client := &gosip.SPClient{AuthCnfg: cnfg}
	req, err := http.NewRequest("GET", cnfg.SiteURL+"/_api/web?$select=Title", nil)
	if err != nil {
		return err
	}
	resp, err := client.Execute(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func splitPort(addr string) (string, string, error) {
	u, err := url.Parse("//" + addr)
	if err != nil {
		return "", "", err
	}
	return u.Hostname(), u.Port(), nil
}
