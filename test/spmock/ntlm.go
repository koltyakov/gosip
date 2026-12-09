package spmock

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5" //nolint:gosec // NTLMv2 is defined over HMAC-MD5
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"strings"
	"unicode/utf16"

	"golang.org/x/crypto/md4" //nolint:staticcheck // NTLM hashes are defined over MD4
)

// ntlmTargetName is the server domain sent in the CHALLENGE message
const ntlmTargetName = "SPFARM"

// authenticateNTLM runs the server side of NTLM (or Negotiate wrapping NTLM)
// verifying NTLMv2 responses against directory passwords. As with IIS, an
// authenticated connection stays authenticated for subsequent requests.
func (site *Site) authenticateNTLM(w http.ResponseWriter, r *http.Request) *Principal {
	cs := getConnState(r)
	auth := r.Header.Get("Authorization")

	scheme := ""
	token := ""
	for _, s := range []string{"NTLM ", "Negotiate "} {
		if after, ok := strings.CutPrefix(auth, s); ok {
			scheme, token = strings.TrimSpace(s), after
		}
	}

	if scheme != "" {
		msg, err := base64.StdEncoding.DecodeString(token)
		if err != nil || len(msg) < 12 || !bytes.HasPrefix(msg, []byte("NTLMSSP\x00")) {
			ntlmChallenge(w, "")
			return nil
		}
		switch binary.LittleEndian.Uint32(msg[8:12]) {
		case 1: // NEGOTIATE -> CHALLENGE
			challenge := make([]byte, 8)
			_, _ = rand.Read(challenge)
			cs.mu.Lock()
			cs.challenge = challenge
			cs.principal = nil
			cs.mu.Unlock()
			ntlmChallenge(w, scheme+" "+base64.StdEncoding.EncodeToString(ntlmChallengeMessage(challenge)))
			return nil
		case 3: // AUTHENTICATE
			cs.mu.Lock()
			challenge := cs.challenge
			cs.challenge = nil
			cs.mu.Unlock()
			p, err := site.verifyNTLM(msg, challenge)
			if err != nil {
				ntlmChallenge(w, "")
				return nil
			}
			cs.mu.Lock()
			cs.principal = p
			cs.mu.Unlock()
			return p
		}
	}

	cs.mu.Lock()
	p := cs.principal
	cs.mu.Unlock()
	if p != nil {
		return p
	}

	ntlmChallenge(w, "")
	return nil
}

func ntlmChallenge(w http.ResponseWriter, value string) {
	if value == "" {
		w.Header().Add("WWW-Authenticate", "Negotiate")
		w.Header().Add("WWW-Authenticate", "NTLM")
	} else {
		w.Header().Set("WWW-Authenticate", value)
	}
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte("401 UNAUTHORIZED"))
}

// verifyNTLM checks an AUTHENTICATE message NTLMv2 response
func (site *Site) verifyNTLM(msg, serverChallenge []byte) (*Principal, error) {
	if serverChallenge == nil {
		return nil, errors.New("no challenge issued on this connection")
	}
	field := func(at int) ([]byte, error) {
		if len(msg) < at+8 {
			return nil, errors.New("message too short")
		}
		l := int(binary.LittleEndian.Uint16(msg[at : at+2]))
		off := int(binary.LittleEndian.Uint32(msg[at+4 : at+8]))
		if off+l > len(msg) {
			return nil, errors.New("field out of bounds")
		}
		return msg[off : off+l], nil
	}
	ntResponse, err := field(20)
	if err != nil {
		return nil, err
	}
	domainRaw, err := field(28)
	if err != nil {
		return nil, err
	}
	userRaw, err := field(36)
	if err != nil {
		return nil, err
	}
	domain, user := fromUTF16le(domainRaw), fromUTF16le(userRaw)
	if len(ntResponse) < 16+28 {
		return nil, errors.New("NTLMv2 response is required")
	}

	login := user
	if domain != "" {
		login = domain + "\\" + user
	}
	account, ok := site.srv.Directory.lookupUser(login)
	if !ok {
		return nil, errors.New("unknown user")
	}

	hash := md4.New()
	hash.Write(toUTF16le(account.Password))
	v2Hash := hmacMD5(hash.Sum(nil), toUTF16le(strings.ToUpper(user)+domain))
	proof := hmacMD5(v2Hash, serverChallenge, ntResponse[16:])
	if !hmac.Equal(proof, ntResponse[:16]) {
		return nil, errors.New("wrong password")
	}
	p := account.Principal
	return &p, nil
}

// ntlmChallengeMessage builds a CHALLENGE message (MS-NLMP 2.2.1.2)
func ntlmChallengeMessage(challenge []byte) []byte {
	const (
		flagUnicode    = 1 << 0
		flagReqTarget  = 1 << 2
		flagNTLM       = 1 << 9
		flagAlwaysSign = 1 << 15
		flagTypeDomain = 1 << 16
		flagESS        = 1 << 19
		flagTargetInfo = 1 << 23
		flag128        = 1 << 29
		flag56         = 1 << 31
		headerLen      = 48
	)
	target := toUTF16le(ntlmTargetName)

	// AV pairs: MsvAvNbDomainName, MsvAvEOL
	var info bytes.Buffer
	_ = binary.Write(&info, binary.LittleEndian, uint16(2))
	_ = binary.Write(&info, binary.LittleEndian, uint16(len(target)))
	info.Write(target)
	_ = binary.Write(&info, binary.LittleEndian, uint32(0))

	b := make([]byte, headerLen)
	copy(b[0:8], "NTLMSSP\x00")
	binary.LittleEndian.PutUint32(b[8:12], 2)
	binary.LittleEndian.PutUint16(b[12:14], uint16(len(target)))
	binary.LittleEndian.PutUint16(b[14:16], uint16(len(target)))
	binary.LittleEndian.PutUint32(b[16:20], headerLen)
	binary.LittleEndian.PutUint32(b[20:24], flagUnicode|flagReqTarget|flagNTLM|flagAlwaysSign|flagTypeDomain|flagESS|flagTargetInfo|flag128|flag56)
	copy(b[24:32], challenge)
	binary.LittleEndian.PutUint16(b[40:42], uint16(info.Len()))
	binary.LittleEndian.PutUint16(b[42:44], uint16(info.Len()))
	binary.LittleEndian.PutUint32(b[44:48], uint32(headerLen+len(target)))
	b = append(b, target...)
	return append(b, info.Bytes()...)
}

func hmacMD5(key []byte, data ...[]byte) []byte {
	mac := hmac.New(md5.New, key)
	for _, d := range data {
		mac.Write(d)
	}
	return mac.Sum(nil)
}

func toUTF16le(s string) []byte {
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
