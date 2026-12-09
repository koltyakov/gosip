package spmock

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// AuthMode is a SharePoint farm authentication configuration
type AuthMode int

const (
	// AuthSPO SharePoint Online: SAML cookies (FedAuth/rtFa) and OAuth bearer tokens
	AuthSPO AuthMode = iota
	// AuthNTLM on-premises Windows authentication
	AuthNTLM
	// AuthADFS on-premises claims with ADFS (FedAuth cookie via /_trust/)
	AuthADFS
	// AuthWAP Web Application Proxy pre-authentication (EdgeAccessCookie)
	AuthWAP
	// AuthWAPADFS Web Application Proxy in front of ADFS claims site
	AuthWAPADFS
	// AuthFBA forms based authentication (authentication.asmx)
	AuthFBA
	// AuthTMG forms authentication at Forefront TMG
	AuthTMG
)

const tmgCookie = "cadata8A6C1E3D9F2B4A7C"

// Site is an emulated SharePoint site collection served on a virtual host
type Site struct {
	srv  *Server
	Host string
	Path string
	Mode AuthMode

	// Model lock, REST and CSOM requests are processed sequentially per site
	mu sync.Mutex
	m  *model
}

// AddSite registers a SharePoint site collection on a virtual host
func (s *Server) AddSite(host, sitePath string, mode AuthMode) *Site {
	site := &Site{srv: s, Host: strings.ToLower(host), Path: sitePath, Mode: mode}
	site.m = newModel(site)
	s.sitesMu.Lock()
	s.sites[site.Host] = site
	s.sitesMu.Unlock()
	s.Handle(host, site)
	return site
}

// Site returns a site collection registered on a host
func (s *Server) Site(host string) *Site {
	s.sitesMu.RLock()
	defer s.sitesMu.RUnlock()
	return s.sites[strings.ToLower(host)]
}

// URL returns the absolute site collection URL
func (site *Site) URL() string { return "https://" + site.Host + site.Path }

func (site *Site) relyingParty() string {
	if site.Mode == AuthWAPADFS {
		return RelyingPartyWAPADFS
	}
	return RelyingPartySP
}

// ServeHTTP handles authentication endpoints, the auth gate and API dispatch
func (site *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	lp := strings.ToLower(r.URL.Path)

	switch {
	case site.Mode == AuthSPO && lp == "/_forms/default.aspx":
		site.serveSPOSignIn(w, r)
		return
	case (site.Mode == AuthADFS || site.Mode == AuthWAPADFS) && strings.TrimSuffix(lp, "/") == "/_trust":
		site.serveTrust(w, r)
		return
	case site.Mode == AuthFBA && lp == "/_vti_bin/authentication.asmx":
		site.serveFBALogin(w, r)
		return
	case site.Mode == AuthTMG && lp == "/cookieauth.dll":
		site.serveTMGLogon(w, r)
		return
	case (site.Mode == AuthWAP || site.Mode == AuthWAPADFS) && r.URL.Query().Get("authToken") != "":
		site.serveWAPToken(w, r)
		return
	}

	principal := site.authenticate(w, r)
	if principal == nil {
		return // challenge is written
	}

	switch {
	case site.Mode == AuthWAPADFS && strings.HasSuffix(lp, "/_layouts/15/authenticate.aspx") && !site.hasFedAuth(r):
		// Claims sign in, redirect to ADFS WS-Federation
		q := url.Values{}
		q.Set("wa", "wsignin1.0")
		q.Set("wtrealm", site.relyingParty())
		q.Set("wctx", site.URL()+"/_layouts/15/Authenticate.aspx?Source=%2F")
		w.Header().Set("Location", ADFSURL+"/adfs/ls/?"+q.Encode())
		w.WriteHeader(http.StatusFound)
	case strings.Contains(lp, "/_api/"):
		site.serveREST(w, r, principal)
	case strings.HasSuffix(lp, "/_vti_bin/client.svc/processquery"):
		site.serveCSOM(w, r, principal)
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<html><head><title>%s</title></head><body>Mock SharePoint</body></html>", site.m.rootWeb.title)
	}
}

// authenticate resolves the request principal or writes an auth challenge
func (site *Site) authenticate(w http.ResponseWriter, r *http.Request) *Principal {
	d := site.srv.Directory

	cookieValid := func(name string) (*Principal, bool) {
		c, err := r.Cookie(name)
		if err != nil {
			return nil, false
		}
		v, ok := d.lookupCookie(c.Value)
		if !ok || v.resource != site.Host {
			return nil, false
		}
		return v.principal, true
	}

	switch site.Mode {
	case AuthSPO:
		if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && token != "" {
			if v, ok := d.lookupToken(token); ok && strings.EqualFold(strings.TrimSuffix(v.resource, "/"), "https://"+site.Host) {
				return v.principal
			}
		}
		if p, ok := cookieValid("FedAuth"); ok {
			return p
		}
		if p, ok := cookieValid("rtFa"); ok {
			return p
		}
		site.challengeSPO(w, r)
	case AuthNTLM:
		return site.authenticateNTLM(w, r)
	case AuthADFS:
		if p, ok := cookieValid("FedAuth"); ok {
			return p
		}
		writeForbidden(w)
	case AuthWAP:
		if p, ok := cookieValid("EdgeAccessCookie"); ok {
			return p
		}
		site.challengeWAP(w, r)
	case AuthWAPADFS:
		edge, ok := cookieValid("EdgeAccessCookie")
		if !ok {
			site.challengeWAP(w, r)
			return nil
		}
		if strings.HasSuffix(strings.ToLower(r.URL.Path), "/_layouts/15/authenticate.aspx") {
			return edge
		}
		if p, ok := cookieValid("FedAuth"); ok {
			return p
		}
		writeForbidden(w)
	case AuthFBA:
		if p, ok := cookieValid("FedAuth"); ok {
			return p
		}
		writeForbidden(w)
	case AuthTMG:
		if p, ok := cookieValid(tmgCookie); ok {
			return p
		}
		q := url.Values{}
		q.Set("curl", strings.ReplaceAll(site.Path, "/", "Z2F"))
		q.Set("reason", "0")
		q.Set("formdir", "3")
		w.Header().Set("Location", "https://"+site.Host+"/CookieAuth.dll?GetLogon?"+q.Encode())
		w.WriteHeader(http.StatusFound)
	}
	return nil
}

func (site *Site) hasFedAuth(r *http.Request) bool {
	c, err := r.Cookie("FedAuth")
	if err != nil {
		return false
	}
	_, ok := site.srv.Directory.lookupCookie(c.Value)
	return ok
}

func (site *Site) challengeSPO(w http.ResponseWriter, r *http.Request) {
	// Browsers navigating to pages are sent to the sign in page
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") && !strings.Contains(strings.ToLower(r.URL.Path), "/_api/") {
		q := url.Values{}
		q.Set("wa", "wsignin1.0")
		q.Set("wreply", "https://"+site.Host+"/_forms/default.aspx")
		q.Set("ru", r.URL.String())
		w.Header().Set("Location", "https://"+LoginHost+"/login.srf?"+q.Encode())
		w.WriteHeader(http.StatusFound)
		return
	}
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(
		`Bearer realm="%s",client_id="%s",trusted_issuers="%s@*,D3776938-3DBA-481F-A652-4BEDFCAB7CD8@*,https://sts.windows.net/*/,https://login.microsoftonline.com/*/v2.0,00000003-0000-0ff1-ce00-000000000000@90140122-8516-11e1-8eff-49304924019b",authorization_uri="https://login.windows.net/common/oauth2/authorize"`,
		TenantID, SPOPrincipal, "00000001-0000-0000-c000-000000000000",
	))
	w.Header().Set("X-Forms_Based_Auth_Required", "https://"+site.Host+"/_forms/default.aspx?ReturnUrl=/_layouts/15/error.aspx&Source=%2f_vti_bin%2fclient.svc")
	w.Header().Set("X-MSDAVEXT_Error", "917656; Access+denied.")
	writeJSON(w, http.StatusUnauthorized, map[string]string{
		"error_description": "Invalid JWT token. No certificate thumbprint specified in token header.",
	})
}

func (site *Site) challengeWAP(w http.ResponseWriter, r *http.Request) {
	returnURL := "https://" + site.Host + r.URL.RequestURI()
	q := url.Values{}
	q.Set("version", "1.0")
	q.Set("action", "signin")
	q.Set("realm", RelyingPartyWAP)
	q.Set("appRealm", newGUID())
	q.Set("returnUrl", returnURL)
	q.Set("client-request-id", newGUID())
	w.Header().Set("Location", ADFSURL+"/adfs/ls/?"+q.Encode())
	w.WriteHeader(http.StatusFound)
}

func writeForbidden(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, "403 FORBIDDEN")
}

// serveSPOSignIn exchanges a Microsoft Online binary token for SPO cookies
func (site *Site) serveSPOSignIn(w http.ResponseWriter, r *http.Request) {
	d := site.srv.Directory
	var token string
	if r.Method == http.MethodPost {
		body, _ := io.ReadAll(r.Body)
		token = string(body)
	} else {
		token = r.URL.Query().Get("t")
	}
	token = strings.TrimSuffix(strings.TrimPrefix(token, "t="), "&p=")
	bt, ok := d.lookup(d.binaryTokens, token)
	if !ok || bt.resource != site.Host {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "<html><body>Sign in failed</body></html>")
		return
	}
	expires := time.Now().Add(tokenTTL)
	http.SetCookie(w, &http.Cookie{Name: "rtFa", Value: d.issueCookie(bt.principal, site.Host, tokenTTL), Path: "/", Domain: site.Host, Expires: expires, Secure: true, HttpOnly: true})
	http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: d.issueCookie(bt.principal, site.Host, tokenTTL), Path: "/", Expires: expires, Secure: true, HttpOnly: true})
	location := r.URL.Query().Get("ru")
	if location == "" {
		location = "/_layouts/15/landing.aspx"
	}
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}

// serveTrust consumes an ADFS WS-Federation response and issues FedAuth
func (site *Site) serveTrust(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	a, ok := site.srv.Directory.consumeAssertion(r.PostForm.Get("wresult"), site.relyingParty())
	if r.PostForm.Get("wa") != "wsignin1.0" || !ok {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "<html><body>The security token could not be authenticated</body></html>")
		return
	}
	if site.Mode == AuthWAPADFS {
		// The site is published by WAP, which still requires edge access
		c, err := r.Cookie("EdgeAccessCookie")
		if err != nil {
			site.challengeWAP(w, r)
			return
		}
		if _, ok := site.srv.Directory.lookupCookie(c.Value); !ok {
			site.challengeWAP(w, r)
			return
		}
	}
	fedAuth := site.srv.Directory.issueCookie(a.principal, site.Host, tokenTTL)
	http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: fedAuth, Path: "/", Secure: true, HttpOnly: true})
	location := r.PostForm.Get("wctx")
	if location == "" {
		location = site.URL()
	}
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}

// serveWAPToken exchanges WAP authToken (JWT) for EdgeAccessCookie
func (site *Site) serveWAPToken(w http.ResponseWriter, r *http.Request) {
	d := site.srv.Directory
	v, ok := d.lookupToken(r.URL.Query().Get("authToken"))
	if !ok || v.resource != site.Host {
		writeForbidden(w)
		return
	}
	edge := d.issueCookie(v.principal, site.Host, 30*time.Minute)
	http.SetCookie(w, &http.Cookie{Name: "EdgeAccessCookie", Value: edge, Path: "/", Secure: true, HttpOnly: true})
	target := *r.URL
	q := target.Query()
	q.Del("authToken")
	q.Del("client-request-id")
	target.RawQuery = q.Encode()
	location := "https://" + site.Host + target.RequestURI()
	if site.Mode == AuthWAPADFS {
		location = site.URL() + "/_layouts/15/Authenticate.aspx?Source=" + url.QueryEscape(target.RequestURI())
	}
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}

// serveFBALogin implements authentication.asmx Login method
func (site *Site) serveFBALogin(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	env := &struct {
		Username string `xml:"Body>Login>username"`
		Password string `xml:"Body>Login>password"`
	}{}
	errorCode := "NoError"
	if err := xml.Unmarshal(body, env); err != nil {
		errorCode = "NotInFormsAuthenticationMode"
	}
	var principal *Principal
	if errorCode == "NoError" {
		p, ok := site.srv.Directory.authenticate(env.Username, env.Password)
		if !ok {
			errorCode = "PasswordNotMatch"
		}
		principal = p
	}
	if principal != nil {
		value := site.srv.Directory.issueCookie(principal, site.Host, 30*time.Minute)
		http.SetCookie(w, &http.Cookie{Name: "FedAuth", Value: value, Path: "/", HttpOnly: true})
	}
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>`+
		`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">`+
		`<soap:Body><LoginResponse xmlns="http://schemas.microsoft.com/sharepoint/soap/"><LoginResult>`+
		`<CookieName>FedAuth</CookieName><ErrorCode>%s</ErrorCode><TimeoutSeconds>1800</TimeoutSeconds>`+
		`</LoginResult></LoginResponse></soap:Body></soap:Envelope>`, errorCode)
}

// serveTMGLogon implements TMG forms logon (CookieAuth.dll?Logon)
func (site *Site) serveTMGLogon(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.RawQuery, "Logon") || r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<html><body><form action="/CookieAuth.dll?Logon" method="post"></form></body></html>`)
		return
	}
	_ = r.ParseForm()
	principal, ok := site.srv.Directory.authenticate(r.PostForm.Get("username"), r.PostForm.Get("password"))
	if !ok {
		w.Header().Set("Location", "/CookieAuth.dll?GetLogon?reason=2&formdir=3")
		w.WriteHeader(http.StatusFound)
		return
	}
	value := site.srv.Directory.issueCookie(principal, site.Host, time.Hour)
	http.SetCookie(w, &http.Cookie{Name: tmgCookie, Value: value, Path: "/", Secure: true, HttpOnly: true})
	curl := strings.ReplaceAll(r.PostForm.Get("curl"), "Z2F", "/")
	if curl == "" {
		curl = "/"
	}
	w.Header().Set("Location", curl)
	w.WriteHeader(http.StatusFound)
}
