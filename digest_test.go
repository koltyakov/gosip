package gosip

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestDigest(t *testing.T) {
	// Digests are cached per site URL, a unique sub path keeps the test independent
	// of other tests and repeated runs (-count)
	subPath := fmt.Sprintf("/digest-%d", time.Now().UnixNano())
	digestTriggered := false
	closer, err := startFakeServer("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// faking digest response
		if r.RequestURI == subPath+"/_api/ContextInfo" {
			digestTriggered = true
			_, _ = fmt.Fprintf(w, `{"d":{"GetContextWebInformation":{"FormDigestValue":"FAKE","FormDigestTimeoutSeconds":120,"LibraryVersion":"FAKE"}}}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{ "result": "Cool alfter some retries" }`)
	}))
	if err != nil {
		t.Fatal(err)
	}
	siteURL := closer.URL + subPath
	defer func() { _ = closer.Close() }()

	t.Run("ShouldTriggerDigest", func(t *testing.T) {
		client := &SPClient{
			AuthCnfg: &AnonymousCnfg{SiteURL: siteURL},
		}

		req, err := http.NewRequest("POST", client.AuthCnfg.GetSiteURL()+"/_api/post", nil)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := client.Execute(req); err != nil {
			t.Error(err)
		}

		if !digestTriggered {
			t.Error("digest is not retrieved")
		}
	})

}
