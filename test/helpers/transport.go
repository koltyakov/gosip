package helpers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/koltyakov/gosip"
	u "github.com/koltyakov/gosip/test/utils"
)

func CheckTransport(auth gosip.AuthCnfg, cnfgPath string) error {
	err := auth.ReadConfig(u.ResolveCnfgPath(cnfgPath))
	if err != nil {
		return err
	}

	client := &gosip.SPClient{
		AuthCnfg: auth,
		Client: http.Client{
			Transport: customTransport(25 * time.Second),
		},
	}

	if _, err := gosip.GetDigest(context.Background(), client); err != nil {
		return fmt.Errorf("unable to get digest: %w", err)
	}

	// Digests are cached, a request makes sure auth middleware is applied to the client
	req, err := http.NewRequest("GET", auth.GetSiteURL()+"/_api/web?$select=Title", nil)
	if err != nil {
		return err
	}
	resp, err := client.Execute(req)
	if err != nil {
		return fmt.Errorf("unable to request api: %w", err)
	}
	_ = resp.Body.Close()

	if _, _, err := client.AuthCnfg.GetAuth(); err != nil {
		return err
	}

	if auth.GetStrategy() == "ntlm" {
		// NTLM wraps the client transport, which must remain the negotiation base
		n, ok := client.Transport.(interface{ BaseTransport() http.RoundTripper })
		if !ok {
			return fmt.Errorf("transport configuration leak")
		}

		tr, ok := n.BaseTransport().(*http.Transport)
		if !ok {
			return fmt.Errorf("transport configuration leak")
		}

		if tr.TLSHandshakeTimeout != 25*time.Second {
			return fmt.Errorf("transport configuration leak")
		}

		return nil
	}

	// None NTLM strategies

	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		return fmt.Errorf("transport configuration leak")
	}

	if tr.TLSHandshakeTimeout != 25*time.Second {
		return fmt.Errorf("transport configuration leak")
	}

	return nil
}

// customTransport creates a transport with a custom setting derived from the
// default one (so tests stay routed to the SharePoint mock when it's installed)
func customTransport(tlsHandshakeTimeout time.Duration) *http.Transport {
	tr := &http.Transport{}
	if def, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = def.Clone()
	}
	tr.TLSHandshakeTimeout = tlsHandshakeTimeout
	return tr
}
