package spmock

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // x5t thumbprints are SHA-1 by definition
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/pkcs12"
)

// Azure AD app certificate fixture (legacy PKCS#12 encryption, as adal expects)
var (
	//go:embed testdata/app.pfx
	appCertPFX []byte
	appCert    *x509.Certificate
)

// AppCertPassword is the export password of the embedded app certificate
const AppCertPassword = "mock-cert-password"

// AppCertPFX returns the Azure AD app certificate (.pfx) registered in the mock directory
func AppCertPFX() []byte { return append([]byte(nil), appCertPFX...) }

func init() {
	_, cert, err := pkcs12.Decode(appCertPFX, AppCertPassword)
	if err != nil {
		panic(fmt.Sprintf("spmock: can't decode app certificate fixture: %s", err))
	}
	appCert = cert
}

const tokenTTL = time.Hour

func (s *Server) registerDefaults() {
	s.Handle(LoginHost, http.HandlerFunc(s.serveLogin))
	s.Handle(ACSHost, http.HandlerFunc(s.serveACS))
	s.Handle(ADFSHost, http.HandlerFunc(s.serveADFS))
	s.Handle(WebhookHost, s.Webhooks)

	s.AddSite(SPOHost, OnPremSiteRe, AuthSPO)
	s.AddSite(NTLMHost, OnPremSiteRe, AuthNTLM)
	s.AddSite(ADFSSPHost, OnPremSiteRe, AuthADFS)
	s.AddSite(WAPHost, OnPremSiteRe, AuthWAP)
	s.AddSite(WAPADFSHost, OnPremSiteRe, AuthWAPADFS)
	s.AddSite(FBAHost, OnPremSiteRe, AuthFBA)
	s.AddSite(TMGHost, OnPremSiteRe, AuthTMG)
}

/* login.microsoftonline.com */

func (s *Server) serveLogin(w http.ResponseWriter, r *http.Request) {
	p := strings.ToLower(r.URL.Path)
	switch {
	case p == "/getuserrealm.srf":
		s.serveUserRealm(w, r)
	case p == "/extsts.srf":
		s.serveExtSTS(w, r)
	case strings.HasSuffix(p, "/oauth2/token"):
		s.serveAADToken(w, r)
	case strings.HasSuffix(p, "/oauth2/devicecode"):
		s.serveDeviceCode(w, r)
	case p == "/login.srf":
		s.serveBrowserSignIn(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveUserRealm(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	login := r.Form.Get("login")
	res := map[string]any{
		"State":               4,
		"UserState":           1,
		"Login":               login,
		"NameSpaceType":       "Unknown",
		"DomainName":          "",
		"FederationBrandName": "Contoso",
		"CloudInstanceName":   "microsoftonline.com",
	}
	switch domain := strings.ToLower(login[strings.LastIndex(login, "@")+1:]); domain {
	case "contoso.onmicrosoft.com":
		res["NameSpaceType"] = "Managed"
		res["DomainName"] = domain
	case "contoso.com":
		res["NameSpaceType"] = "Federated"
		res["DomainName"] = domain
		res["AuthURL"] = ADFSURL + "/adfs/ls/?username=" + url.QueryEscape(login) + "&wa=wsignin1.0&wtrealm=urn%3afederation%3aMicrosoftOnline"
	}
	writeJSON(w, http.StatusOK, res)
}

// serveExtSTS issues SPO binary security tokens for user credentials or ADFS assertions
func (s *Server) serveExtSTS(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	env := &struct {
		Username  string `xml:"Header>Security>UsernameToken>Username"`
		Password  string `xml:"Header>Security>UsernameToken>Password"`
		AppliesTo string `xml:"Body>RequestSecurityToken>AppliesTo>EndpointReference>Address"`
	}{}
	security := &struct {
		Security struct {
			Inner string `xml:",innerxml"`
		} `xml:"Header>Security"`
	}{}
	if err := xml.Unmarshal(body, env); err != nil {
		writeSOAPFault(w, "Invalid request")
		return
	}
	if err := xml.Unmarshal(body, security); err != nil {
		writeSOAPFault(w, "Invalid request")
		return
	}

	var principal *Principal
	if env.Username != "" {
		p, ok := s.Directory.authenticate(env.Username, env.Password)
		if !ok {
			writeSOAPFault(w, "Authentication Failure")
			return
		}
		u, _ := s.Directory.lookupUser(env.Username)
		if strings.HasSuffix(strings.ToLower(u.Email), "@contoso.com") {
			// Federated users can't sign in with a password at Microsoft Online
			writeSOAPFault(w, "Authentication Failure")
			return
		}
		principal = p
	} else {
		a, ok := s.Directory.consumeAssertion(security.Security.Inner, RelyingPartyMSO)
		if !ok {
			writeSOAPFault(w, "Invalid SAML assertion")
			return
		}
		principal = a.principal
	}

	appliesTo, err := url.Parse(env.AppliesTo)
	if err != nil || appliesTo.Host == "" {
		writeSOAPFault(w, "Invalid AppliesTo")
		return
	}

	token := "t=" + s.Directory.issueOpaque(s.Directory.binaryTokens, principal, appliesTo.Host, tokenTTL) + "&p="
	created := time.Now().UTC()
	expires := created.Add(tokenTTL)

	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>`+
		`<S:Envelope xmlns:S="http://www.w3.org/2003/05/soap-envelope" xmlns:wst="http://schemas.xmlsoap.org/ws/2005/02/trust" xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd" xmlns:wsu="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd" xmlns:wsa="http://www.w3.org/2005/08/addressing">`+
		`<S:Body><wst:RequestSecurityTokenResponse>`+
		`<wst:TokenType>urn:passport:compact</wst:TokenType>`+
		`<wsp:AppliesTo xmlns:wsp="http://schemas.xmlsoap.org/ws/2004/09/policy"><wsa:EndpointReference><wsa:Address>%s</wsa:Address></wsa:EndpointReference></wsp:AppliesTo>`+
		`<wst:Lifetime><wsu:Created>%s</wsu:Created><wsu:Expires>%s</wsu:Expires></wst:Lifetime>`+
		`<wst:RequestedSecurityToken><wsse:BinarySecurityToken Id="Compact0">%s</wsse:BinarySecurityToken></wst:RequestedSecurityToken>`+
		`</wst:RequestSecurityTokenResponse></S:Body></S:Envelope>`,
		html.EscapeString(env.AppliesTo), samlTime(created), samlTime(expires), html.EscapeString(token),
	)
}

// serveAADToken implements Azure AD v1 token endpoint grants used by adal
func (s *Server) serveAADToken(w http.ResponseWriter, r *http.Request) {
	tenant := strings.Split(strings.Trim(r.URL.Path, "/"), "/")[0]
	if tenant != TenantID {
		aadError(w, http.StatusBadRequest, "invalid_tenant", "AADSTS90002: Tenant '"+tenant+"' not found.")
		return
	}
	_ = r.ParseForm()
	f := r.PostForm
	resource := f.Get("resource")
	clientID := f.Get("client_id")

	var principal *Principal
	switch grant := f.Get("grant_type"); grant {
	case "client_credentials":
		if clientID != AzureAppClientID {
			aadError(w, http.StatusBadRequest, "unauthorized_client", "AADSTS700016: Application not found in the directory.")
			return
		}
		if secret := f.Get("client_secret"); secret != "" {
			if secret != AzureAppClientSecret {
				aadError(w, http.StatusUnauthorized, "invalid_client", "AADSTS7000215: Invalid client secret provided.")
				return
			}
		} else if err := verifyClientAssertion(f.Get("client_assertion"), clientID); err != nil {
			aadError(w, http.StatusUnauthorized, "invalid_client", "AADSTS700027: Client assertion failed signature validation. "+err.Error())
			return
		}
		principal = appPrincipal(clientID)
	case "password":
		if clientID != AzurePublicClientID {
			aadError(w, http.StatusBadRequest, "unauthorized_client", "AADSTS700016: Application not found in the directory.")
			return
		}
		p, ok := s.Directory.authenticate(f.Get("username"), f.Get("password"))
		if !ok {
			aadError(w, http.StatusBadRequest, "invalid_grant", "AADSTS50126: Error validating credentials due to invalid username or password.")
			return
		}
		principal = p
	case "device_code":
		code, ok := s.Directory.lookup(s.Directory.deviceCodes, f.Get("code"))
		if !ok {
			aadError(w, http.StatusBadRequest, "code_expired", "AADSTS70019: Verification code expired.")
			return
		}
		principal, resource = code.principal, code.resource
	case "refresh_token":
		rt, ok := s.Directory.lookup(s.Directory.refresh, f.Get("refresh_token"))
		if !ok {
			aadError(w, http.StatusBadRequest, "invalid_grant", "AADSTS70000: Provided grant is invalid or malformed.")
			return
		}
		principal = rt.principal
		if resource == "" {
			resource = rt.resource
		}
	default:
		aadError(w, http.StatusBadRequest, "unsupported_grant_type", "AADSTS70003: The app requested an unsupported grant type '"+grant+"'.")
		return
	}

	if !strings.HasPrefix(resource, "https://") {
		aadError(w, http.StatusBadRequest, "invalid_resource", "AADSTS500011: The resource principal named "+resource+" was not found.")
		return
	}

	now := time.Now()
	res := map[string]string{
		"token_type":     "Bearer",
		"scope":          "AllSites.FullControl",
		"expires_in":     strconv.Itoa(int(tokenTTL.Seconds())),
		"ext_expires_in": strconv.Itoa(int(tokenTTL.Seconds())),
		"expires_on":     strconv.FormatInt(now.Add(tokenTTL).Unix(), 10),
		"not_before":     strconv.FormatInt(now.Unix(), 10),
		"resource":       resource,
		"access_token":   s.Directory.issueToken(principal, resource, tokenTTL),
	}
	if !principal.IsApp {
		res["refresh_token"] = s.Directory.issueOpaque(s.Directory.refresh, principal, resource, 24*time.Hour)
	}
	writeJSON(w, http.StatusOK, res)
}

// serveDeviceCode starts a device flow which the mock user approves at once
func (s *Server) serveDeviceCode(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if r.PostForm.Get("client_id") != AzurePublicClientID {
		aadError(w, http.StatusBadRequest, "unauthorized_client", "AADSTS700016: Application not found in the directory.")
		return
	}
	u, _ := s.Directory.lookupUser(SPOUser)
	p := u.Principal
	code := s.Directory.issueOpaque(s.Directory.deviceCodes, &p, r.PostForm.Get("resource"), 15*time.Minute)
	writeJSON(w, http.StatusOK, map[string]string{
		"user_code":        "MOCKCODE",
		"device_code":      code,
		"verification_url": "https://microsoft.com/devicelogin",
		"expires_in":       "900",
		"interval":         "1",
		"message":          "To sign in, use a web browser to open the page https://microsoft.com/devicelogin and enter the code MOCKCODE to authenticate.",
	})
}

// serveBrowserSignIn emulates interactive sign in, the mock user signs in at once
func (s *Server) serveBrowserSignIn(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	reply, err := url.Parse(q.Get("wreply"))
	if err != nil || reply.Host == "" {
		http.Error(w, "AADSTS50011: The reply URL specified in the request is not valid.", http.StatusBadRequest)
		return
	}
	u, _ := s.Directory.lookupUser(SPOUser)
	p := u.Principal
	token := s.Directory.issueOpaque(s.Directory.binaryTokens, &p, reply.Host, tokenTTL)
	rq := reply.Query()
	rq.Set("t", token)
	rq.Set("ru", q.Get("ru"))
	reply.RawQuery = rq.Encode()
	w.Header().Set("Location", reply.String())
	w.WriteHeader(http.StatusFound)
}

// BrowserSignIn performs the interactive sign in flow as a browser would,
// returning SharePoint Online session cookies of the mock user
func (s *Server) BrowserSignIn(siteURL string) ([]*http.Cookie, error) {
	client := &http.Client{
		Transport:     s.transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var cookies []*http.Cookie
	next := siteURL
	for range 5 {
		req, err := http.NewRequest(http.MethodGet, next, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "text/html")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		_ = resp.Body.Close()
		cookies = append(cookies, resp.Cookies()...)
		loc, err := resp.Location()
		if err != nil {
			if resp.StatusCode == http.StatusOK && len(cookies) > 0 {
				return cookies, nil
			}
			return nil, fmt.Errorf("sign in flow stopped with status %d", resp.StatusCode)
		}
		next = loc.String()
	}
	return nil, fmt.Errorf("too many redirects")
}

// verifyClientAssertion checks a certificate signed client assertion JWT (RS256)
func verifyClientAssertion(assertion, clientID string) error {
	parts := strings.Split(assertion, ".")
	if len(parts) != 3 {
		return fmt.Errorf("malformed assertion")
	}
	header := struct {
		Alg string `json:"alg"`
		X5t string `json:"x5t"`
	}{}
	claims := struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}{}
	if err := decodeJWTPart(parts[0], &header); err != nil {
		return err
	}
	if err := decodeJWTPart(parts[1], &claims); err != nil {
		return err
	}
	thumbprint := sha1.Sum(appCert.Raw) //nolint:gosec // x5t thumbprint
	if header.Alg != "RS256" || header.X5t != base64.URLEncoding.EncodeToString(thumbprint[:]) {
		return fmt.Errorf("unknown signing certificate")
	}
	if claims.Iss != clientID || claims.Sub != clientID || time.Now().Unix() > claims.Exp {
		return fmt.Errorf("invalid assertion claims")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	pub, ok := appCert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return fmt.Errorf("unexpected key type")
	}
	return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig)
}

func decodeJWTPart(part string, v any) error {
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(part, "="))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func aadError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]any{
		"error":             code,
		"error_description": description,
		"error_codes":       []int{0},
		"timestamp":         time.Now().UTC().Format("2006-01-02 15:04:05Z"),
	})
}

/* accounts.accesscontrol.windows.net (ACS, SharePoint Add-in only auth) */

func (s *Server) serveACS(w http.ResponseWriter, r *http.Request) {
	p := strings.ToLower(r.URL.Path)
	switch {
	case p == "/metadata/json/1":
		realm := r.URL.Query().Get("realm")
		writeJSON(w, http.StatusOK, map[string]any{
			"version": "web_1.0",
			"realm":   realm,
			"name":    "Microsoft Access Control Service",
			"keys":    []any{},
			"endpoints": []map[string]string{
				{"location": "https://" + ACSHost + "/" + realm + "/tokens/OAuth/2", "protocol": "OAuth2", "usage": "issuance"},
			},
		})
	case strings.HasSuffix(p, "/tokens/oauth/2"):
		s.serveACSToken(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveACSToken(w http.ResponseWriter, r *http.Request) {
	realm := strings.Split(strings.Trim(r.URL.Path, "/"), "/")[0]
	_ = r.ParseForm()
	f := r.PostForm
	acsError := func(code, description string) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code, "error_description": description})
	}
	if realm != TenantID {
		acsError("invalid_request", "ACS50001: Realm '"+realm+"' is not found.")
		return
	}
	if f.Get("grant_type") != "client_credentials" {
		acsError("unsupported_grant_type", "ACS90011: The grant type is not supported.")
		return
	}
	if f.Get("client_id") != AddinClientID+"@"+realm || f.Get("client_secret") != AddinClientSecret {
		acsError("invalid_client", "ACS50012: Authentication failed.")
		return
	}
	// resource = 00000003-0000-0ff1-ce00-000000000000/<host>@<realm>
	res := f.Get("resource")
	host := strings.TrimSuffix(strings.TrimPrefix(res, SPOPrincipal+"/"), "@"+realm)
	if host == res || host == "" {
		acsError("invalid_resource", "ACS50001: The relying party principal identified by '"+res+"' was not found.")
		return
	}
	now := time.Now()
	writeJSON(w, http.StatusOK, map[string]string{
		"token_type":   "Bearer",
		"expires_in":   strconv.Itoa(int(tokenTTL.Seconds())),
		"not_before":   strconv.FormatInt(now.Unix(), 10),
		"expires_on":   strconv.FormatInt(now.Add(tokenTTL).Unix(), 10),
		"resource":     res,
		"access_token": s.Directory.issueToken(appPrincipal(AddinClientID), "https://"+host, tokenTTL),
	})
}

/* adfs.contoso.com (ADFS + Web Application Proxy) */

func (s *Server) serveADFS(w http.ResponseWriter, r *http.Request) {
	p := strings.ToLower(r.URL.Path)
	switch {
	case p == "/adfs/services/trust/13/usernamemixed":
		s.serveUsernameMixed(w, r)
	case strings.HasPrefix(p, "/adfs/ls"):
		s.serveADFSLogin(w, r)
	default:
		http.NotFound(w, r)
	}
}

var knownRelyingParties = map[string]bool{
	RelyingPartySP:      true,
	RelyingPartyWAPADFS: true,
	RelyingPartyMSO:     true,
}

// serveUsernameMixed implements WS-Trust 1.3 issue with username/password
func (s *Server) serveUsernameMixed(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	env := &struct {
		Username     string `xml:"Header>Security>UsernameToken>Username"`
		Password     string `xml:"Header>Security>UsernameToken>Password"`
		RelyingParty string `xml:"Body>RequestSecurityToken>AppliesTo>EndpointReference>Address"`
	}{}
	if err := xml.Unmarshal(body, env); err != nil {
		writeSOAPFault(w, "MSIS7065: There are no registered protocol handlers on path /adfs/services/trust/13/usernamemixed to process the incoming request.")
		return
	}
	principal, ok := s.Directory.authenticate(env.Username, env.Password)
	if !ok {
		writeSOAPFault(w, "ID3242: The security token could not be authenticated or authorized.")
		return
	}
	if !knownRelyingParties[env.RelyingParty] {
		writeSOAPFault(w, "MSIS7012: An error occurred while processing the request. Relying party trust '"+env.RelyingParty+"' is not found.")
		return
	}

	assertionID := "_" + newGUID()
	s.Directory.mu.Lock()
	s.Directory.assertions[assertionID] = &assertion{principal: principal, audience: env.RelyingParty}
	s.Directory.mu.Unlock()

	created := time.Now().UTC()
	expires := created.Add(tokenTTL)
	samlAssertion := fmt.Sprintf(
		`<saml:Assertion MajorVersion="1" MinorVersion="1" AssertionID="%s" Issuer="http://%s/adfs/services/trust" IssueInstant="%s" xmlns:saml="urn:oasis:names:tc:SAML:1.0:assertion">`+
			`<saml:Conditions NotBefore="%s" NotOnOrAfter="%s"><saml:AudienceRestrictionCondition><saml:Audience>%s</saml:Audience></saml:AudienceRestrictionCondition></saml:Conditions>`+
			`<saml:AttributeStatement><saml:Subject><saml:NameIdentifier>%s</saml:NameIdentifier></saml:Subject>`+
			`<saml:Attribute AttributeName="upn" AttributeNamespace="http://schemas.xmlsoap.org/claims"><saml:AttributeValue>%s</saml:AttributeValue></saml:Attribute></saml:AttributeStatement>`+
			`</saml:Assertion>`,
		assertionID, ADFSHost, samlTime(created), samlTime(created), samlTime(expires),
		html.EscapeString(env.RelyingParty), html.EscapeString(principal.Email), html.EscapeString(principal.Email),
	)

	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:u="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">`+
		`<s:Header><a:Action s:mustUnderstand="1">http://docs.oasis-open.org/ws-sx/ws-trust/200512/RSTRC/IssueFinal</a:Action></s:Header>`+
		`<s:Body><trust:RequestSecurityTokenResponseCollection xmlns:trust="http://docs.oasis-open.org/ws-sx/ws-trust/200512"><trust:RequestSecurityTokenResponse>`+
		`<trust:Lifetime><wsu:Created xmlns:wsu="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">%s</wsu:Created><wsu:Expires xmlns:wsu="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">%s</wsu:Expires></trust:Lifetime>`+
		`<wsp:AppliesTo xmlns:wsp="http://schemas.xmlsoap.org/ws/2004/09/policy"><wsa:EndpointReference xmlns:wsa="http://www.w3.org/2005/08/addressing"><wsa:Address>%s</wsa:Address></wsa:EndpointReference></wsp:AppliesTo>`+
		`<trust:RequestedSecurityToken>%s</trust:RequestedSecurityToken>`+
		`<trust:TokenType>urn:oasis:names:tc:SAML:1.0:assertion</trust:TokenType><trust:RequestType>http://docs.oasis-open.org/ws-sx/ws-trust/200512/Issue</trust:RequestType><trust:KeyType>http://docs.oasis-open.org/ws-sx/ws-trust/200512/Bearer</trust:KeyType>`+
		`</trust:RequestSecurityTokenResponse></trust:RequestSecurityTokenResponseCollection></s:Body></s:Envelope>`,
		samlTime(created), samlTime(expires), html.EscapeString(env.RelyingParty), samlAssertion,
	)
}

var assertionIDRe = regexp.MustCompile(`AssertionID="([^"]+)"`)

// consumeAssertion validates a SAML assertion issued by the mock ADFS for an audience
func (d *Directory) consumeAssertion(xmlText string, audience string) (*assertion, bool) {
	m := assertionIDRe.FindStringSubmatch(html.UnescapeString(xmlText))
	if m == nil {
		return nil, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := d.assertions[m[1]]
	if !ok || a.audience != audience {
		return nil, false
	}
	return a, true
}

// serveADFSLogin emulates ADFS forms sign in as used by Web Application Proxy
func (s *Server) serveADFSLogin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	// WS-Federation passive sign in page (WAP + ADFS SharePoint flow)
	if q.Get("wa") == "wsignin1.0" {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<html><body><form method="post"><input name="UserName"/><input name="Password" type="password"/></form></body></html>`)
		return
	}

	returnURL := q.Get("returnUrl")
	switch r.Method {
	case http.MethodPost:
		_ = r.ParseForm()
		principal, ok := s.Directory.authenticate(r.PostForm.Get("UserName"), r.PostForm.Get("Password"))
		if !ok || r.PostForm.Get("AuthMethod") != "FormsAuthentication" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, `<html><body><span id="errorText">Incorrect user ID or password.</span></body></html>`)
			return
		}
		msis := s.Directory.issueCookie(principal, ADFSHost, tokenTTL)
		http.SetCookie(w, &http.Cookie{Name: "MSISAuth", Value: msis, Path: "/adfs", Secure: true, HttpOnly: true})
		w.Header().Set("Location", r.URL.String())
		w.WriteHeader(http.StatusFound)
	default:
		if c, err := r.Cookie("MSISAuth"); err == nil {
			if v, ok := s.Directory.lookupCookie(c.Value); ok && returnURL != "" {
				target, err := url.Parse(returnURL)
				if err != nil {
					http.Error(w, "bad returnUrl", http.StatusBadRequest)
					return
				}
				jwt := s.Directory.issueToken(v.principal, target.Host, 5*time.Minute)
				tq := target.Query()
				tq.Set("authToken", jwt)
				tq.Set("client-request-id", newGUID())
				target.RawQuery = tq.Encode()
				w.Header().Set("Location", target.String())
				w.WriteHeader(http.StatusFound)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<html><body><form method="post"><input name="UserName"/><input name="Password" type="password"/></form></body></html>`)
	}
}

/* shared helpers */

func samlTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func writeSOAPFault(w http.ResponseWriter, reason string) {
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><s:Fault>`+
		`<s:Code><s:Value>s:Sender</s:Value></s:Code><s:Reason><s:Text xml:lang="en-US">%s</s:Text></s:Reason>`+
		`</s:Fault></s:Body></s:Envelope>`, html.EscapeString(reason))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
