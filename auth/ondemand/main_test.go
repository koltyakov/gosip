package ondemand

import (
	"fmt"
	"os"
	"testing"

	h "github.com/koltyakov/gosip/test/helpers"
	"github.com/koltyakov/gosip/test/spmock"
)

var mockSrv *spmock.Server

// TestMain runs the package tests against the SharePoint mock, unless live mode is enabled.
// The interactive browser sign in is emulated by seeding the cookie cache
// with session cookies obtained via the mock sign in flow.
func TestMain(m *testing.M) {
	os.Exit(h.RunMocked(m, func(srv *spmock.Server, configs map[string]string) {
		// RunMocked sets TMPDIR. Windows resolves os.TempDir using TMP.
		if err := os.Setenv("TMP", os.Getenv("TMPDIR")); err != nil {
			panic(err)
		}
		mockSrv = srv
		cnfgPath = configs["ondemand"]
		if err := seedCookieCache(srv, spmock.SPOSiteURL); err != nil {
			fmt.Fprintf(os.Stderr, "can't seed ondemand cookies: %s\n", err)
			os.Exit(1)
		}
	}))
}

func seedCookieCache(srv *spmock.Server, siteURL string) error {
	httpCookies, err := srv.BrowserSignIn(siteURL)
	if err != nil {
		return err
	}
	cookies := Cookies{}
	for _, c := range httpCookies {
		cookies = append(cookies, Cookie{
			Domain:  spmock.SPOHost,
			Name:    c.Name,
			Value:   c.Value,
			Expires: float64(c.Expires.Unix()),
		})
	}
	cnfg := &AuthCnfg{SiteURL: siteURL}
	return cnfg.cacheCookieToDisk(&cookies)
}
