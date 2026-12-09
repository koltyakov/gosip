package templates

import (
	"encoding/xml"
	"strings"
	"testing"
)

const trickyPassword = "  p&ss<w>rd\"'\n  second line\r\n\tthird  "

func TestFbaWsTemplateKeepsCredentials(t *testing.T) {
	body, err := FbaWsTemplate("contoso\\user", trickyPassword)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(body, "\r\n") {
		t.Error("template should be compacted to a single line")
	}
	res := struct {
		Username string `xml:"Body>Login>username"`
		Password string `xml:"Body>Login>password"`
	}{}
	if err := xml.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("invalid XML: %s", err)
	}
	if res.Username != "contoso\\user" {
		t.Errorf("unexpected username: %q", res.Username)
	}
	if res.Password != trickyPassword {
		t.Errorf("password is altered: %q", res.Password)
	}
}

func TestOnlineSamlWsfedTemplateEscaping(t *testing.T) {
	endpoint := "https://contoso.sharepoint.com/_forms/default.aspx?wa=wsignin1.0&x=<y>"
	body, err := OnlineSamlWsfedTemplate(endpoint, "user@contoso.com", trickyPassword)
	if err != nil {
		t.Fatal(err)
	}
	res := struct {
		Password string `xml:"Header>Security>UsernameToken>Password"`
		Endpoint string `xml:"Body>RequestSecurityToken>AppliesTo>EndpointReference>Address"`
	}{}
	if err := xml.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("invalid XML: %s", err)
	}
	if res.Password != trickyPassword {
		t.Errorf("password is altered: %q", res.Password)
	}
	if res.Endpoint != endpoint {
		t.Errorf("endpoint is altered: %q", res.Endpoint)
	}
}

func TestOnlineSamlWsfedAdfsTemplateKeepsToken(t *testing.T) {
	token := "<saml:Assertion xmlns:saml=\"urn:oasis:names:tc:SAML:1.0:assertion\">\n  <v>1</v>\n</saml:Assertion>"
	body, err := OnlineSamlWsfedAdfsTemplate("https://contoso.sharepoint.com?a=1&b=2", token)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, token) {
		t.Error("token assertion should be passed as is")
	}
	if !strings.Contains(body, "?a=1&amp;b=2") {
		t.Error("endpoint should be XML escaped")
	}
}

func TestAdfsTemplatesEscaping(t *testing.T) {
	to := "https://adfs.contoso.com/adfs/services/trust/13/usernamemixed?a=1&b=2"
	rp := "urn:sharepoint:<www>&co"
	body, err := AdfsSamlWsfedTemplate(to, "user@contoso.com", trickyPassword, rp)
	if err != nil {
		t.Fatal(err)
	}
	res := struct {
		To           string `xml:"Header>To"`
		Password     string `xml:"Header>Security>UsernameToken>Password"`
		RelyingParty string `xml:"Body>RequestSecurityToken>AppliesTo>EndpointReference>Address"`
	}{}
	if err := xml.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("invalid XML: %s", err)
	}
	if res.To != to || res.RelyingParty != rp || res.Password != trickyPassword {
		t.Errorf("values are altered: %+v", res)
	}

	tokenBody, err := AdfsSamlTokenTemplate([]byte("<a>token</a>"), "2020-01-01T00:00:00Z", "2020-01-01T01:00:00Z&", rp)
	if err != nil {
		t.Fatal(err)
	}
	tokenRes := struct {
		Created string `xml:"Lifetime>Created"`
		Expires string `xml:"Lifetime>Expires"`
		Address string `xml:"AppliesTo>EndpointReference>Address"`
		Token   string `xml:"RequestedSecurityToken>a"`
	}{}
	if err := xml.Unmarshal([]byte(tokenBody), &tokenRes); err != nil {
		t.Fatalf("invalid XML: %s", err)
	}
	if tokenRes.Created != "2020-01-01T00:00:00Z" || tokenRes.Expires != "2020-01-01T01:00:00Z&" ||
		tokenRes.Address != rp || tokenRes.Token != "token" {
		t.Errorf("values are altered: %+v", tokenRes)
	}
}
