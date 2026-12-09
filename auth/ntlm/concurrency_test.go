package ntlm

import (
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/koltyakov/gosip"
	h "github.com/koltyakov/gosip/test/helpers"
	u "github.com/koltyakov/gosip/test/utils"
)

// TestConcurrentRequests sends many parallel requests through one client.
// NTLM authenticates connections: a handshake must complete on the connection
// it was started on, concurrent requests must not break each other's handshakes.
// 401 retries are disabled, so a single broken handshake fails the test.
func TestConcurrentRequests(t *testing.T) {
	if h.LiveMode() || !h.ConfigExists(cnfgPath) {
		t.Skip("runs against the SharePoint mock only")
	}
	cnfg := &AuthCnfg{}
	if err := cnfg.ReadConfig(u.ResolveCnfgPath(cnfgPath)); err != nil {
		t.Fatal(err)
	}
	client := &gosip.SPClient{AuthCnfg: cnfg, RetryPolicies: map[int]int{401: 0}}

	const workers, perWorker = 16, 20
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range perWorker {
				req, err := http.NewRequest("GET", fmt.Sprintf("%s/_api/web?$select=Title&w=%d&i=%d", cnfg.SiteURL, w, i), nil)
				if err != nil {
					errs <- err
					return
				}
				req.Header.Set("Accept", "application/json;odata=verbose")
				resp, err := client.Execute(req)
				if err != nil {
					errs <- err
					continue
				}
				_ = resp.Body.Close()
			}
		}()
	}
	wg.Wait()
	close(errs)

	failed := 0
	for err := range errs {
		if failed < 3 {
			t.Error(err)
		}
		failed++
	}
	if failed > 0 {
		t.Errorf("%d of %d concurrent requests failed", failed, workers*perWorker)
	}
}
