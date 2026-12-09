package ntlm

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"

	"github.com/koltyakov/gosip"
)

// fakeNTLMServer emulates the server side of an NTLM handshake.
// It records the user and domain from each AUTHENTICATE message
// and whether a Basic Authorization header was ever received.
type fakeNTLMServer struct {
	offer string // WWW-Authenticate value sent with anonymous 401 responses

	mu        sync.Mutex
	logins    []ntlmLogin
	basicSeen bool
}

type ntlmLogin struct {
	Domain string
	User   string
}

// Server-side domain sent in the CHALLENGE message. The client must not
// use it in place of the user's domain.
const challengeTargetName = "SERVERDOM"

func newFakeNTLMServer(t *testing.T, offer string) (*fakeNTLMServer, string) {
	t.Helper()
	f := &fakeNTLMServer{offer: offer}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeNTLMServer) handle(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")

	if strings.HasPrefix(auth, "Basic ") {
		f.mu.Lock()
		f.basicSeen = true
		f.mu.Unlock()
		f.unauthorized(w, f.offer)
		return
	}

	if strings.HasPrefix(auth, "NTLM ") {
		msg, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "NTLM "))
		if err != nil || len(msg) < 12 {
			f.unauthorized(w, f.offer)
			return
		}
		switch binary.LittleEndian.Uint32(msg[8:12]) {
		case 1: // NEGOTIATE -> CHALLENGE
			f.unauthorized(w, "NTLM "+base64.StdEncoding.EncodeToString(ntlmChallenge()))
			return
		case 3: // AUTHENTICATE
			login, err := parseAuthenticate(msg)
			if err != nil {
				f.unauthorized(w, f.offer)
				return
			}
			f.mu.Lock()
			f.logins = append(f.logins, login)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"d":{"Title":"OK"}}`))
			return
		}
	}

	f.unauthorized(w, f.offer)
}

func (f *fakeNTLMServer) unauthorized(w http.ResponseWriter, offer string) {
	if offer != "" {
		w.Header().Set("WWW-Authenticate", offer)
	}
	w.WriteHeader(http.StatusUnauthorized)
}

func (f *fakeNTLMServer) result() ([]ntlmLogin, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ntlmLogin(nil), f.logins...), f.basicSeen
}

// ntlmChallenge builds a minimal NTLM CHALLENGE message (MS-NLMP 2.2.1.2)
// with a Unicode TargetName and no TargetInfo.
func ntlmChallenge() []byte {
	const (
		flagUnicode    = 1 << 0
		flagReqTarget  = 1 << 2
		flagNTLM       = 1 << 9
		flagAlwaysSign = 1 << 15
		flagTypeDomain = 1 << 16
		flagESS        = 1 << 19
		flag128        = 1 << 29
		flag56         = 1 << 31
		headerLen      = 48
	)
	target := utf16le(challengeTargetName)

	b := make([]byte, headerLen, headerLen+len(target))
	copy(b[0:8], "NTLMSSP\x00")
	binary.LittleEndian.PutUint32(b[8:12], 2)
	binary.LittleEndian.PutUint16(b[12:14], uint16(len(target)))
	binary.LittleEndian.PutUint16(b[14:16], uint16(len(target)))
	binary.LittleEndian.PutUint32(b[16:20], headerLen)
	binary.LittleEndian.PutUint32(b[20:24], flagUnicode|flagReqTarget|flagNTLM|flagAlwaysSign|flagTypeDomain|flagESS|flag128|flag56)
	copy(b[24:32], []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef})
	// b[32:40] reserved, b[40:48] empty TargetInfo
	return append(b, target...)
}

// parseAuthenticate extracts DomainName and UserName from an NTLM
// AUTHENTICATE message (MS-NLMP 2.2.1.3).
func parseAuthenticate(msg []byte) (ntlmLogin, error) {
	field := func(at int) (string, error) {
		if len(msg) < at+8 {
			return "", errors.New("message too short")
		}
		l := int(binary.LittleEndian.Uint16(msg[at : at+2]))
		off := int(binary.LittleEndian.Uint32(msg[at+4 : at+8]))
		if off+l > len(msg) || l%2 != 0 {
			return "", errors.New("field out of bounds")
		}
		return fromUTF16le(msg[off : off+l]), nil
	}
	domain, err := field(28)
	if err != nil {
		return ntlmLogin{}, err
	}
	user, err := field(36)
	if err != nil {
		return ntlmLogin{}, err
	}
	return ntlmLogin{Domain: domain, User: user}, nil
}

func utf16le(s string) []byte {
	var b bytes.Buffer
	for _, r := range utf16.Encode([]rune(s)) {
		_ = binary.Write(&b, binary.LittleEndian, r)
	}
	return b.Bytes()
}

func fromUTF16le(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func TestQualifyUsername(t *testing.T) {
	cases := []struct {
		domain, username, want string
	}{
		{"", "john", "john"},
		{"contoso", "john", `contoso\john`},
		{"contoso", `CONTOSO\john`, `CONTOSO\john`},
		{"other", `CONTOSO\john`, `CONTOSO\john`},
		{"contoso", "john@contoso.com", "john@contoso.com"},
		{"", "john@contoso.com", "john@contoso.com"},
	}
	for _, c := range cases {
		if got := qualifyUsername(c.domain, c.username); got != c.want {
			t.Errorf("qualifyUsername(%q, %q) = %q, want %q", c.domain, c.username, got, c.want)
		}
	}
}

func TestNTLMHandshakeUserAndDomain(t *testing.T) {
	cases := []struct {
		name   string
		cnfg   func(siteURL string) (*AuthCnfg, error)
		domain string
		user   string
	}{
		{
			name: "code-built Domain and bare Username",
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				return &AuthCnfg{SiteURL: siteURL, Domain: "contoso", Username: "john", Password: "pass"}, nil
			},
			domain: "contoso", user: "john",
		},
		{
			name: "parsed domain and bare username",
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				c := &AuthCnfg{}
				err := c.ParseConfig([]byte(`{"siteUrl":"` + siteURL + `","domain":"contoso","username":"john","password":"pass"}`))
				return c, err
			},
			domain: "contoso", user: "john",
		},
		{
			name: `code-built DOMAIN\user`,
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				return &AuthCnfg{SiteURL: siteURL, Username: `CONTOSO\john`, Password: "pass"}, nil
			},
			domain: "CONTOSO", user: "john",
		},
		{
			name: `parsed DOMAIN\user`,
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				c := &AuthCnfg{}
				err := c.ParseConfig([]byte(`{"siteUrl":"` + siteURL + `","username":"CONTOSO\\john","password":"pass"}`))
				return c, err
			},
			domain: "CONTOSO", user: "john",
		},
		{
			name: `DOMAIN\user takes precedence over Domain`,
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				return &AuthCnfg{SiteURL: siteURL, Domain: "other", Username: `CONTOSO\john`, Password: "pass"}, nil
			},
			domain: "CONTOSO", user: "john",
		},
		{
			name: "code-built UPN",
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				return &AuthCnfg{SiteURL: siteURL, Username: "john@contoso.com", Password: "pass"}, nil
			},
			domain: "", user: "john@contoso.com",
		},
		{
			name: "UPN ignores Domain",
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				return &AuthCnfg{SiteURL: siteURL, Domain: "contoso", Username: "john@contoso.com", Password: "pass"}, nil
			},
			domain: "", user: "john@contoso.com",
		},
		{
			name: "parsed UPN ignores domain",
			cnfg: func(siteURL string) (*AuthCnfg, error) {
				c := &AuthCnfg{}
				err := c.ParseConfig([]byte(`{"siteUrl":"` + siteURL + `","domain":"contoso","username":"john@contoso.com","password":"pass"}`))
				return c, err
			},
			domain: "", user: "john@contoso.com",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, siteURL := newFakeNTLMServer(t, "NTLM")
			cnfg, err := tc.cnfg(siteURL)
			if err != nil {
				t.Fatal(err)
			}
			username := cnfg.Username

			client := &gosip.SPClient{AuthCnfg: cnfg, RetryPolicies: map[int]int{401: 0}}
			req, err := http.NewRequest("GET", siteURL+"/_api/web?$select=Title", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Execute(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			_ = resp.Body.Close()

			logins, basicSeen := srv.result()
			if basicSeen {
				t.Error("credentials were sent as Basic auth")
			}
			if len(logins) != 1 {
				t.Fatalf("expected 1 NTLM login, got %d", len(logins))
			}
			if logins[0].Domain != tc.domain || logins[0].User != tc.user {
				t.Errorf("NTLM login = %+v, want domain %q user %q", logins[0], tc.domain, tc.user)
			}
			if logins[0].Domain == challengeTargetName {
				t.Error("server challenge TargetName was used as the user's domain")
			}
			if cnfg.Username != username {
				t.Errorf("SetAuth changed Username from %q to %q", username, cnfg.Username)
			}
		})
	}
}

func TestNTLMDoesNotSendBasicCredentials(t *testing.T) {
	offers := map[string]string{
		"Basic only":       `Basic realm="SharePoint"`,
		"no auth offered":  "",
		"unsupported only": `Bearer realm="SharePoint"`,
	}
	for name, offer := range offers {
		t.Run(name, func(t *testing.T) {
			srv, siteURL := newFakeNTLMServer(t, offer)
			cnfg := &AuthCnfg{SiteURL: siteURL, Domain: "contoso", Username: "john", Password: "pass"}
			client := &gosip.SPClient{AuthCnfg: cnfg, RetryPolicies: map[int]int{401: 0}}

			req, err := http.NewRequest("GET", siteURL+"/_api/web?$select=Title", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Execute(req)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}

			var spErr *gosip.SPError
			if !errors.As(err, &spErr) || spErr.StatusCode != http.StatusUnauthorized {
				t.Errorf("expected a 401 SPError, got %v", err)
			}
			if _, basicSeen := srv.result(); basicSeen {
				t.Error("credentials were sent as Basic auth")
			}
		})
	}
}
