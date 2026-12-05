package api

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
)

// SAMLConfig configures single sign-on with a SAML 2.0 identity provider (Okta, Entra ID, Google Workspace,
// OneLogin, ADFS, Keycloak, …). ErrorLens is the service provider; assertions must be signed by the IdP.
type SAMLConfig struct {
	MetadataURL    string // the IdP's metadata URL, or
	MetadataFile   string // a file holding it
	Name           string
	AllowedDomains []string
	AutoJoinOrg    string
	DefaultRole    string
	CertFile       string // optional SP certificate and key: signs requests, decrypts encrypted assertions
	KeyFile        string
}

// SAMLFromEnv reads ERRORLENS_SAML_* variables; nil when not configured.
func SAMLFromEnv(getenv func(string) string) *SAMLConfig {
	if getenv == nil {
		getenv = os.Getenv
	}
	c := &SAMLConfig{
		MetadataURL:  getenv("ERRORLENS_SAML_IDP_METADATA_URL"),
		MetadataFile: getenv("ERRORLENS_SAML_IDP_METADATA_FILE"),
		Name:         getenv("ERRORLENS_SAML_NAME"),
		AutoJoinOrg:  getenv("ERRORLENS_SAML_AUTO_JOIN_ORG"),
		DefaultRole:  getenv("ERRORLENS_SAML_DEFAULT_ROLE"),
		CertFile:     getenv("ERRORLENS_SAML_SP_CERT_FILE"),
		KeyFile:      getenv("ERRORLENS_SAML_SP_KEY_FILE"),
	}
	if c.MetadataURL == "" && c.MetadataFile == "" {
		return nil
	}
	if c.Name == "" {
		c.Name = "SSO"
	}
	if !roles[c.DefaultRole] || c.DefaultRole == "owner" {
		c.DefaultRole = "member"
	}
	for _, d := range strings.Split(getenv("ERRORLENS_SAML_ALLOWED_DOMAINS"), ",") {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
			c.AllowedDomains = append(c.AllowedDomains, d)
		}
	}
	return c
}

type samlProvider struct {
	cfg *SAMLConfig
	mu  sync.Mutex
	sp  *saml.ServiceProvider
	at  time.Time
}

// WithSAML enables SAML sign-in.
func (s *Server) WithSAML(c *SAMLConfig) *Server {
	if c != nil {
		s.saml = &samlProvider{cfg: c}
	}
	return s
}

// provider loads the IdP metadata lazily and refreshes it daily (IdPs rotate signing certificates).
func (s *Server) samlSP(ctx context.Context) (*saml.ServiceProvider, error) {
	p := s.saml
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sp != nil && time.Since(p.at) < 24*time.Hour {
		return p.sp, nil
	}
	var md *saml.EntityDescriptor
	var err error
	if p.cfg.MetadataFile != "" {
		var b []byte
		if b, err = os.ReadFile(p.cfg.MetadataFile); err == nil {
			md, err = samlsp.ParseMetadata(b)
		}
	} else {
		var u *url.URL
		if u, err = url.Parse(p.cfg.MetadataURL); err == nil {
			if u.Scheme != "https" && !s.cfg.AllowPrivateWebhooks {
				return nil, errors.New("the SAML metadata URL must use https")
			}
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			md, err = samlsp.FetchMetadata(c, &http.Client{Timeout: 10 * time.Second}, *u)
		}
	}
	if err != nil {
		if p.sp != nil {
			return p.sp, nil // keep the last good metadata if a refresh fails
		}
		return nil, err
	}
	base := *s.cfg.PublicURL
	acs, meta := base, base
	acs.Path = strings.TrimSuffix(base.Path, "/") + "/auth/saml/acs"
	meta.Path = strings.TrimSuffix(base.Path, "/") + "/auth/saml/metadata"
	sp := &saml.ServiceProvider{
		EntityID:    meta.String(),
		MetadataURL: meta,
		AcsURL:      acs,
		IDPMetadata: md,
		// NameID format left to the IdP; the email comes from attributes or an email NameID.
		AuthnNameIDFormat: saml.UnspecifiedNameIDFormat,
	}
	if p.cfg.CertFile != "" && p.cfg.KeyFile != "" {
		kp, err := tls.LoadX509KeyPair(p.cfg.CertFile, p.cfg.KeyFile)
		if err != nil {
			return nil, err
		}
		cert, err := x509.ParseCertificate(kp.Certificate[0])
		if err != nil {
			return nil, err
		}
		sp.Certificate = cert
		if k, ok := kp.PrivateKey.(crypto.Signer); ok {
			sp.Key = k
		}
	}
	p.sp, p.at = sp, time.Now()
	return sp, nil
}

const samlCookie = "errorlens_saml"

func (s *Server) samlRoutes(r chiRouter) {
	r.Get("/metadata", s.samlMetadata)
	r.Get("/start", s.samlStart)
	r.Post("/acs", s.samlACS)
}

// chiRouter is the subset of chi.Router used here.
type chiRouter interface {
	Get(string, http.HandlerFunc)
	Post(string, http.HandlerFunc)
}

func (s *Server) samlMetadata(w http.ResponseWriter, r *http.Request) {
	if s.saml == nil {
		http.NotFound(w, r)
		return
	}
	sp, err := s.samlSP(r.Context())
	if err != nil {
		s.log.Error("saml metadata", "err", err)
		http.Error(w, "the identity provider's metadata could not be loaded", http.StatusBadGateway)
		return
	}
	b, err := xmlMarshal(sp.Metadata())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	w.Write(b)
}

func (s *Server) samlStart(w http.ResponseWriter, r *http.Request) {
	if s.saml == nil {
		http.NotFound(w, r)
		return
	}
	sp, err := s.samlSP(r.Context())
	if err != nil {
		s.log.Error("saml metadata", "err", err)
		s.oidcFail(w, r, "The identity provider is unreachable.")
		return
	}
	bindingURL := sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
	if bindingURL == "" {
		s.oidcFail(w, r, "The identity provider has no redirect sign-in endpoint.")
		return
	}
	req, err := sp.MakeAuthenticationRequest(bindingURL, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		s.oidcFail(w, r, "Sign-in failed.")
		return
	}
	u, err := req.Redirect("", sp)
	if err != nil {
		s.oidcFail(w, r, "Sign-in failed.")
		return
	}
	// The IdP posts back cross-site, so the cookie must be SameSite=None (which needs Secure); without
	// HTTPS (local development) Lax is the best available.
	same := http.SameSiteLaxMode
	if s.cfg.SecureCookies() {
		same = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{Name: samlCookie, Value: req.ID, Path: "/auth/saml", MaxAge: 600, HttpOnly: true,
		Secure: s.cfg.SecureCookies(), SameSite: same})
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// samlAttr returns the first value of any of the named attributes.
func samlAttr(a *saml.Assertion, names ...string) string {
	for _, st := range a.AttributeStatements {
		for _, at := range st.Attributes {
			for _, n := range names {
				if (strings.EqualFold(at.Name, n) || strings.EqualFold(at.FriendlyName, n)) && len(at.Values) > 0 {
					return strings.TrimSpace(at.Values[0].Value)
				}
			}
		}
	}
	return ""
}

func (s *Server) samlACS(w http.ResponseWriter, r *http.Request) {
	if s.saml == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	c, cerr := r.Cookie(samlCookie)
	http.SetCookie(w, &http.Cookie{Name: samlCookie, Path: "/auth/saml", MaxAge: -1})
	if cerr != nil || c.Value == "" {
		// Only sign-ins started here are accepted: unsolicited (IdP-initiated) responses can be replayed
		// or injected into someone else's browser.
		s.oidcFail(w, r, "Sign-in expired. Start it from the ErrorLens sign-in page.")
		return
	}
	sp, err := s.samlSP(r.Context())
	if err != nil {
		s.oidcFail(w, r, "The identity provider is unreachable.")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.oidcFail(w, r, "Sign-in failed.")
		return
	}
	a, err := sp.ParseResponse(r, []string{c.Value})
	if err != nil {
		var ie *saml.InvalidResponseError
		if errors.As(err, &ie) {
			s.log.Warn("saml response", "err", ie.PrivateErr)
		}
		s.oidcFail(w, r, "Sign-in failed (invalid SAML response).")
		return
	}
	if a.Subject == nil || a.Subject.NameID == nil || a.Subject.NameID.Value == "" {
		s.oidcFail(w, r, "The identity provider sent no user identifier.")
		return
	}
	raw := samlAttr(a, "email", "mail", "emailaddress", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress", "urn:oid:0.9.2342.19200300.100.1.3")
	if raw == "" && a.Subject.NameID.Format == string(saml.EmailAddressNameIDFormat) {
		raw = a.Subject.NameID.Value
	}
	email, ok := normalizeEmail(raw)
	if !ok {
		s.oidcFail(w, r, "Your identity provider did not supply an email address.")
		return
	}
	name := samlAttr(a, "displayName", "name", "http://schemas.microsoft.com/identity/claims/displayname", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name")
	if name == "" {
		name = strings.TrimSpace(samlAttr(a, "givenName", "firstName", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/givenname") + " " +
			samlAttr(a, "sn", "surname", "lastName", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/surname"))
	}
	cfg := s.saml.cfg
	// A transient NameID changes on every sign-in, so the email identifies the person instead.
	id := a.Subject.NameID.Value
	if a.Subject.NameID.Format == string(saml.TransientNameIDFormat) {
		id = email
	}
	userID, err := s.ssoUser(r.Context(), ssoIdentity{subject: "saml:" + a.Issuer.Value + "|" + id, email: email, name: clip(name, 200),
		ip: clientIP(r), autoJoinOrg: cfg.AutoJoinOrg, allowedDomains: cfg.AllowedDomains, defaultRole: cfg.DefaultRole})
	if err != nil {
		var he *httpError
		if errors.As(err, &he) {
			s.oidcFail(w, r, he.msg)
		} else {
			s.log.Error("saml user", "err", err)
			s.oidcFail(w, r, "Sign-in failed.")
		}
		return
	}
	if err := s.startSession(w, r, userID); err != nil {
		s.oidcFail(w, r, "Sign-in failed.")
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func xmlMarshal(v any) ([]byte, error) {
	b, err := xml.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), b...), nil
}
