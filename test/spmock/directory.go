package spmock

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// Mock environment constants
const (
	TenantID = "7d6a2b8f-3c4e-4f1a-9b2d-5e8f0a1c3d4e"

	SPOHost    = "contoso.sharepoint.com"
	SPOSiteURL = "https://" + SPOHost + "/sites/test"

	LoginHost = "login.microsoftonline.com"
	ACSHost   = "accounts.accesscontrol.windows.net"
	ADFSHost  = "adfs.contoso.com"
	ADFSURL   = "https://" + ADFSHost

	NTLMHost     = "sp-ntlm.contoso.local"
	ADFSSPHost   = "sp-adfs.contoso.local"
	WAPHost      = "sp-wap.contoso.local"
	WAPADFSHost  = "sp-wapadfs.contoso.local"
	FBAHost      = "sp-fba.contoso.local"
	TMGHost      = "sp-tmg.contoso.local"
	OnPremSiteRe = "/sites/test"

	// ADFS relying party identifiers
	RelyingPartySP      = "urn:sharepoint:contoso"
	RelyingPartyWAP     = "urn:AppProxy:com"
	RelyingPartyWAPADFS = "urn:sharepoint:wapadfs"
	RelyingPartyMSO     = "urn:federation:MicrosoftOnline"

	// SharePoint Online principal (ACS) ID
	SPOPrincipal = "00000003-0000-0ff1-ce00-000000000000"
)

// Mock identities
const (
	Password = "mock-Passw0rd!"

	// Managed (cloud) SPO user
	SPOUser = "john.doe@contoso.onmicrosoft.com"
	// Federated SPO user, authenticated by ADFS
	FederatedUser = "jane.doe@contoso.com"
	// On-premises domain user
	OnPremDomain = "CONTOSO"
	OnPremUser   = "john.doe"
	OnPremUPN    = "john.doe@contoso.com"

	AddinClientID     = "e2763c6d-7ee6-41d6-b15c-dd1f75f90b8f"
	AddinClientSecret = "mock-addin-secret"

	AzureAppClientID     = "628cc712-c9a4-48f0-a059-af64bdbb4be5"
	AzureAppClientSecret = "mock-azure-secret"
	AzurePublicClientID  = "61367a97-562c-4372-a9ee-b35307abdd26"
)

// Principal is an authenticated identity
type Principal struct {
	LoginName string
	Title     string
	Email     string
	IsApp     bool
}

// UserAccount is a directory user
type UserAccount struct {
	Principal
	Password string
}

// Directory holds identities, registered apps and issued credentials
type Directory struct {
	mu sync.Mutex

	users map[string]*UserAccount // by lowercased sign-in name

	tokens       map[string]*issued // bearer tokens
	cookies      map[string]*issued // auth cookie values
	assertions   map[string]*assertion
	binaryTokens map[string]*issued
	deviceCodes  map[string]*issued
	refresh      map[string]*issued
	digests      map[string]time.Time
}

type issued struct {
	principal *Principal
	resource  string
	expires   time.Time
}

type assertion struct {
	principal *Principal
	audience  string
}

func newDirectory() *Directory {
	d := &Directory{
		users:        map[string]*UserAccount{},
		tokens:       map[string]*issued{},
		cookies:      map[string]*issued{},
		assertions:   map[string]*assertion{},
		binaryTokens: map[string]*issued{},
		deviceCodes:  map[string]*issued{},
		refresh:      map[string]*issued{},
		digests:      map[string]time.Time{},
	}
	spoUser := &UserAccount{
		Principal: Principal{LoginName: "i:0#.f|membership|" + SPOUser, Title: "John Doe", Email: SPOUser},
		Password:  Password,
	}
	fedUser := &UserAccount{
		Principal: Principal{LoginName: "i:0#.f|membership|" + FederatedUser, Title: "Jane Doe", Email: FederatedUser},
		Password:  Password,
	}
	onPremUser := &UserAccount{
		Principal: Principal{LoginName: "i:0#.w|" + strings.ToLower(OnPremDomain) + "\\" + OnPremUser, Title: "John Doe", Email: OnPremUPN},
		Password:  Password,
	}
	d.users[strings.ToLower(SPOUser)] = spoUser
	d.users[strings.ToLower(FederatedUser)] = fedUser
	d.users[strings.ToLower(OnPremDomain+"\\"+OnPremUser)] = onPremUser
	d.users[strings.ToLower(OnPremUPN)] = onPremUser
	d.users[strings.ToLower(OnPremUser)] = onPremUser
	return d
}

// authenticate checks user credentials
func (d *Directory) authenticate(login, password string) (*Principal, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	u, ok := d.users[strings.ToLower(login)]
	if !ok || u.Password != password {
		return nil, false
	}
	p := u.Principal
	return &p, true
}

// lookupUser returns a user account without checking credentials
func (d *Directory) lookupUser(login string) (*UserAccount, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	u, ok := d.users[strings.ToLower(login)]
	return u, ok
}

func appPrincipal(clientID string) *Principal {
	return &Principal{
		LoginName: "i:0i.t|ms.sp.ext|" + clientID + "@" + TenantID,
		Title:     "App " + clientID,
		IsApp:     true,
	}
}

func (d *Directory) issueToken(p *Principal, resource string, ttl time.Duration) string {
	token := newJWT(p, resource, ttl)
	d.mu.Lock()
	d.tokens[token] = &issued{principal: p, resource: resource, expires: time.Now().Add(ttl)}
	d.mu.Unlock()
	return token
}

func (d *Directory) issueOpaque(store map[string]*issued, p *Principal, resource string, ttl time.Duration) string {
	value := randomString(32)
	d.mu.Lock()
	store[value] = &issued{principal: p, resource: resource, expires: time.Now().Add(ttl)}
	d.mu.Unlock()
	return value
}

func (d *Directory) issueCookie(p *Principal, resource string, ttl time.Duration) string {
	return d.issueOpaque(d.cookies, p, resource, ttl)
}

func (d *Directory) lookup(store map[string]*issued, value string) (*issued, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v, ok := store[value]
	if !ok || time.Now().After(v.expires) {
		return nil, false
	}
	return v, true
}

func (d *Directory) lookupToken(token string) (*issued, bool) { return d.lookup(d.tokens, token) }

func (d *Directory) lookupCookie(value string) (*issued, bool) { return d.lookup(d.cookies, value) }

func (d *Directory) issueDigest() string {
	digest := "0x" + strings.ToUpper(randomHex(64)) + "," + time.Now().UTC().Format("02 Jan 2006 15:04:05 -0000")
	d.mu.Lock()
	d.digests[digest] = time.Now().Add(30 * time.Minute)
	d.mu.Unlock()
	return digest
}

func (d *Directory) validDigest(digest string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	exp, ok := d.digests[digest]
	return ok && time.Now().Before(exp)
}

// RevokeAll invalidates every issued credential, as if sessions expired server side
func (d *Directory) RevokeAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tokens = map[string]*issued{}
	d.cookies = map[string]*issued{}
	d.binaryTokens = map[string]*issued{}
	d.refresh = map[string]*issued{}
}

/* helpers */

func randomHex(n int) string {
	b := make([]byte, n/2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)[:n]
}

func newGUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// newJWT creates an unsigned JWT shaped access token carrying exp claim
func newJWT(p *Principal, resource string, ttl time.Duration) string {
	header, _ := json.Marshal(map[string]any{"typ": "JWT", "alg": "none"})
	now := time.Now()
	claims, _ := json.Marshal(map[string]any{
		"aud":  resource,
		"iss":  "https://sts.windows.net/" + TenantID + "/",
		"iat":  now.Unix(),
		"nbf":  now.Unix(),
		"exp":  now.Add(ttl).Unix(),
		"sub":  p.LoginName,
		"name": p.Title,
		"upn":  p.Email,
		"tid":  TenantID,
		"jti":  randomString(16),
	})
	sig := randomString(32)
	return base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(claims) + "." + sig
}
