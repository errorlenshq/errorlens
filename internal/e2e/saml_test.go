package e2e

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"

	"github.com/errorlenshq/errorlens/internal/api"
)

type spFetcher struct{ url string }

func (f spFetcher) GetServiceProvider(_ *http.Request, _ string) (*saml.EntityDescriptor, error) {
	resp, err := http.Get(f.url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return samlsp.ParseMetadata(b)
}

func TestSAMLSignIn(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test idp"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	cert, _ := x509.ParseCertificate(der)
	idpSrv := httptest.NewServer(http.NotFoundHandler())
	defer idpSrv.Close()
	base, _ := url.Parse(idpSrv.URL)
	idp := &saml.IdentityProvider{Key: key, Signer: key, Certificate: cert,
		MetadataURL: *base.JoinPath("metadata"), SSOURL: *base.JoinPath("sso")}
	md, _ := xml.Marshal(idp.Metadata())
	mdFile := filepath.Join(t.TempDir(), "idp.xml")
	os.WriteFile(mdFile, md, 0o600)

	a := newCloudApp(t, map[string]string{}, func(s *api.Server) {
		s.WithSAML(&api.SAMLConfig{MetadataFile: mdFile, Name: "Okta", AutoJoinOrg: "acme", DefaultRole: "member"})
	})
	a.bootstrap("python")
	idp.ServiceProviderProvider = spFetcher{a.srv.URL + "/auth/saml/metadata"}

	_, cb := a.req("GET", "/api/0/auth/config", nil, nil)
	if !strings.Contains(string(cb), `"url":"/auth/saml/start"`) {
		t.Fatalf("auth config = %s", cb)
	}

	signIn := func(email string, tamper bool) (*http.Response, *http.Client) {
		t.Helper()
		jar := newJar()
		c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := c.Get(a.srv.URL + "/auth/saml/start")
		if err != nil || resp.StatusCode != 302 {
			t.Fatalf("start = %v %v", resp, err)
		}
		loc := resp.Header.Get("Location")
		if !strings.HasPrefix(loc, idpSrv.URL+"/sso?SAMLRequest=") {
			t.Fatalf("redirect = %s", loc)
		}
		idpReq, _ := http.NewRequest("GET", loc, nil)
		req, err := saml.NewIdpAuthnRequest(idp, idpReq)
		if err != nil {
			t.Fatal(err)
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("validate: %v", err)
		}
		if err := (saml.DefaultAssertionMaker{}).MakeAssertion(req, &saml.Session{ID: "s1", NameID: "user-42",
			UserEmail: email, UserGivenName: "Sam", UserSurname: "Lee", CreateTime: time.Now(), ExpireTime: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		form, err := req.PostBinding()
		if err != nil {
			t.Fatal(err)
		}
		samlResp := form.SAMLResponse
		if tamper {
			raw, _ := base64.StdEncoding.DecodeString(samlResp)
			samlResp = base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(string(raw), email, "attacker@example.com")))
		}
		resp, err = c.PostForm(form.URL, url.Values{"SAMLResponse": {samlResp}})
		if err != nil {
			t.Fatal(err)
		}
		return resp, c
	}

	resp, c := signIn("sam@example.com", false)
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "/" {
		t.Fatalf("acs = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	me, _ := c.Get(a.srv.URL + "/api/0/auth/me")
	b, _ := io.ReadAll(me.Body)
	if !strings.Contains(string(b), "sam@example.com") || !strings.Contains(string(b), `"slug":"acme"`) {
		t.Fatalf("me = %s", b)
	}

	// A modified assertion fails its signature check.
	resp, _ = signIn("sam@example.com", true)
	if !strings.Contains(resp.Header.Get("Location"), "sso_error") {
		t.Fatalf("tampered response accepted: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// An unsolicited response (no sign-in started here) is refused.
	plain := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, _ = plain.PostForm(a.srv.URL+"/auth/saml/acs", url.Values{"SAMLResponse": {"PHg+"}})
	if !strings.Contains(resp.Header.Get("Location"), "sso_error") {
		t.Fatalf("unsolicited = %s", resp.Header.Get("Location"))
	}
}

func newJar() http.CookieJar {
	j, _ := cookiejar.New(nil)
	return j
}
