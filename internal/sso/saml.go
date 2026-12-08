package sso

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crewjam/saml"
)

// rsaSHA256 is the XML-DSig identifier of RSA with SHA-256, used to sign
// AuthnRequests (when enabled) and every logout message.
const rsaSHA256 = "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256"

// maxMetadataSize bounds the IdP metadata document read from a URL.
const maxMetadataSize = 10 << 20

// Attribute names tried when SAMLConfig leaves the corresponding field
// empty. Each is matched against the attribute Name and FriendlyName.
var (
	defaultSAMLEmailAttributes = []string{
		"email", "mail", "emailaddress",
		"urn:oid:0.9.2342.19200300.100.1.3",
		"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress",
	}
	defaultSAMLNameAttributes = []string{
		"displayName", "name", "cn",
		"urn:oid:2.16.840.1.113730.3.1.241",
		"urn:oid:2.5.4.3",
		"http://schemas.microsoft.com/identity/claims/displayname",
	}
	defaultSAMLGroupsAttributes = []string{
		"groups", "memberOf",
		"http://schemas.microsoft.com/ws/2008/06/identity/claims/groups",
	}
)

// SAMLConfig configures a SAML 2.0 service provider for one identity
// provider.
type SAMLConfig struct {
	// IDPMetadataURL or IDPMetadataXML provides the IdP metadata; the XML
	// takes precedence when both are set.
	IDPMetadataURL, IDPMetadataXML string
	// EntityID, ACSURL and SLOURL are the SP's entity ID and endpoints
	// (absolute URLs). SLOURL is required when SingleLogout is set.
	EntityID, ACSURL, SLOURL string
	// UsernameAttribute names the attribute holding the username; "" uses
	// the NameID.
	UsernameAttribute string
	// EmailAttribute, NameAttribute and GroupsAttribute name the
	// attributes holding the email, display name and groups. When empty, a
	// few common names are tried (e.g. "email"/"mail", "displayName"/"cn",
	// "groups"/"memberOf").
	EmailAttribute, NameAttribute string
	GroupsAttribute               string
	// AttributeMap maps an attribute name to the SAML attribute Name or
	// FriendlyName it is read from.
	AttributeMap map[string]string
	// SignRequests signs AuthnRequests. Logout messages are always signed.
	SignRequests bool
	// SingleLogout enables SP- and IdP-initiated single logout.
	SingleLogout bool
	// KeyPEM and CertPEM are the SP key pair (see GenerateSPKeyPair).
	KeyPEM, CertPEM []byte
}

// SAML is a SAML 2.0 service provider for one identity provider. It is safe
// for concurrent use.
type SAML struct {
	cfg SAMLConfig
	hc  *http.Client
	sp  *saml.ServiceProvider
}

// GenerateSPKeyPair returns a new PEM-encoded RSA 2048 private key (PKCS #8)
// and a self-signed certificate for it valid for 10 years.
func GenerateSPKeyPair(commonName string) (keyPEM, certPEM []byte, err error) {
	if commonName == "" {
		commonName = "webtopUI SAML SP"
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: generate key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("saml: generate serial: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		BasicConstraintsValid: true,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: create certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: marshal key: %w", err)
	}
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	return keyPEM, certPEM, nil
}

// NewSAML loads the IdP metadata (fetching it when configured by URL) and
// returns a service provider.
func NewSAML(ctx context.Context, cfg SAMLConfig, hc *http.Client) (*SAML, error) {
	hc = httpClient(hc)
	if cfg.EntityID == "" {
		return nil, errors.New("saml: SP entity ID is required")
	}
	acsURL, err := absoluteURL("ACS URL", cfg.ACSURL)
	if err != nil {
		return nil, err
	}
	var sloURL url.URL
	if cfg.SLOURL != "" || cfg.SingleLogout {
		u, err := absoluteURL("SLO URL", cfg.SLOURL)
		if err != nil {
			return nil, err
		}
		sloURL = *u
	}
	key, cert, err := parseKeyPair(cfg.KeyPEM, cfg.CertPEM)
	if err != nil {
		return nil, err
	}
	idp, err := loadIDPMetadata(ctx, cfg, hc)
	if err != nil {
		return nil, err
	}

	sp := &saml.ServiceProvider{
		EntityID:    cfg.EntityID,
		Key:         key,
		Certificate: cert,
		AcsURL:      *acsURL,
		SloURL:      sloURL,
		IDPMetadata: idp,
		HTTPClient:  hc,
		// Let the IdP pick the NameID format it is configured with rather
		// than crewjam's default, transient.
		AuthnNameIDFormat:                saml.UnspecifiedNameIDFormat,
		AssertionConsumerServiceBindings: []string{saml.HTTPPostBinding},
		// Admins paste the metadata into the IdP once; a validUntil
		// (crewjam's default is 48 h) would make that copy expire.
		MetadataOmitValidUntil: true,
	}
	if cfg.SignRequests {
		sp.SignatureMethod = rsaSHA256
	}
	if cfg.SingleLogout {
		// saml-profiles §4.4.3.1: logout messages must be signed.
		sp.LogoutSignatureMethod = rsaSHA256
		sp.LogoutBindings = []string{saml.HTTPRedirectBinding, saml.HTTPPostBinding}
	}
	return &SAML{cfg: cfg, hc: hc, sp: sp}, nil
}

// Metadata returns the SP metadata XML to register at the IdP.
func (s *SAML) Metadata() ([]byte, error) {
	buf, err := xml.MarshalIndent(s.sp.Metadata(), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("saml: marshal metadata: %w", err)
	}
	return append([]byte(xml.Header), buf...), nil
}

// AuthnRequestURL returns the URL that sends an AuthnRequest to the IdP's
// SSO endpoint with the HTTP-Redirect binding, and the request's ID, which
// the caller must keep to pass to ParseResponse.
func (s *SAML) AuthnRequestURL(relayState string) (redirectURL, requestID string, err error) {
	ssoURL := s.sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
	if ssoURL == "" {
		return "", "", errors.New("saml: IdP metadata has no HTTP-Redirect SingleSignOnService")
	}
	req, err := s.sp.MakeAuthenticationRequest(ssoURL, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", fmt.Errorf("saml: make AuthnRequest: %w", err)
	}
	u, err := req.Redirect(relayState, s.sp)
	if err != nil {
		return "", "", fmt.Errorf("saml: encode AuthnRequest: %w", err)
	}
	return u.String(), req.ID, nil
}

// ParseResponse validates a Response posted to the ACS endpoint (HTTP-POST
// binding): signature, issuer, audience, destination, time window and
// InResponseTo, which must be one of possibleRequestIDs. Unsolicited
// (IdP-initiated) responses are refused.
func (s *SAML) ParseResponse(r *http.Request, possibleRequestIDs []string) (*Identity, error) {
	if err := r.ParseForm(); err != nil {
		return nil, fmt.Errorf("saml: parse form: %w", err)
	}
	if r.Form.Get("SAMLart") != "" {
		return nil, errors.New("saml: the artifact binding is not supported")
	}
	if r.PostForm.Get("SAMLResponse") == "" {
		return nil, errors.New("saml: request has no SAMLResponse")
	}
	assertion, err := s.sp.ParseResponse(r, possibleRequestIDs)
	if err != nil {
		return nil, samlError("invalid response", err)
	}
	return s.identityFromAssertion(assertion)
}

// identityFromAssertion maps a validated assertion to an Identity.
func (s *SAML) identityFromAssertion(a *saml.Assertion) (*Identity, error) {
	attrs := assertionAttributes{}
	for _, stmt := range a.AttributeStatements {
		attrs = append(attrs, stmt.Attributes...)
	}
	id := &Identity{
		Email:       attrs.first(orDefault(s.cfg.EmailAttribute, defaultSAMLEmailAttributes)...),
		DisplayName: attrs.first(orDefault(s.cfg.NameAttribute, defaultSAMLNameAttributes)...),
	}
	for _, name := range orDefault(s.cfg.GroupsAttribute, defaultSAMLGroupsAttributes) {
		id.Groups = appendUnique(id.Groups, attrs.values(name)...)
	}
	if len(s.cfg.AttributeMap) > 0 {
		id.Attributes = make(map[string]string, len(s.cfg.AttributeMap))
		for attr, samlName := range s.cfg.AttributeMap {
			if v := attrs.values(samlName); len(v) > 0 {
				id.Attributes[attr] = strings.Join(v, ",")
			}
		}
	}

	transient := true
	if a.Subject != nil && a.Subject.NameID != nil {
		id.NameID = strings.TrimSpace(a.Subject.NameID.Value)
		id.NameIDFormat = a.Subject.NameID.Format
		transient = id.NameID == "" || id.NameIDFormat == string(saml.TransientNameIDFormat)
	}
	if s.cfg.UsernameAttribute != "" {
		id.Username = attrs.first(s.cfg.UsernameAttribute)
	}
	if id.Username == "" && !transient {
		id.Username = id.NameID
	}
	if id.Username == "" {
		id.Username = id.Email
	}
	if id.Username == "" {
		return nil, errors.New("saml: assertion carries no username")
	}
	id.Subject = id.NameID
	if transient {
		id.Subject = id.Username
	}
	for _, stmt := range a.AuthnStatements {
		if stmt.SessionIndex != "" {
			id.SessionID = stmt.SessionIndex
			break
		}
	}
	return id, nil
}

// LogoutRequestURL returns the URL that sends a signed LogoutRequest for the
// given NameID and session to the IdP with the HTTP-Redirect binding. It
// returns "" when single logout is disabled or the IdP has no HTTP-Redirect
// SingleLogoutService.
func (s *SAML) LogoutRequestURL(nameID, nameIDFormat, sessionIndex, relayState string) (string, error) {
	if !s.cfg.SingleLogout || s.sp.GetSLOBindingLocation(saml.HTTPRedirectBinding) == "" {
		return "", nil
	}
	if nameID == "" {
		return "", errors.New("saml: logout needs the NameID")
	}
	withFormat := func(req *saml.LogoutRequest) {
		if req.NameID != nil {
			req.NameID.Format = nameIDFormat
		}
	}
	u, err := s.sp.MakeRedirectLogoutRequest(nameID, relayState, saml.WithSessionIndex(sessionIndex), withFormat)
	if err != nil {
		return "", fmt.Errorf("saml: make LogoutRequest: %w", err)
	}
	return u.String(), nil
}

// HandleSLO processes a request at the SP SLO endpoint (HTTP-Redirect or
// HTTP-POST binding). It is either the IdP's LogoutResponse to an earlier
// LogoutRequest (isResponse is true; its signature, issuer, destination and
// status are checked, InResponseTo is not), or an IdP-initiated
// LogoutRequest, which must be signed by the IdP: its NameID and first
// SessionIndex are returned with responseRedirect, the URL that carries our
// signed LogoutResponse back to the IdP. The caller ends the matching local
// sessions and then redirects to responseRedirect.
func (s *SAML) HandleSLO(r *http.Request) (isResponse bool, nameID, sessionIndex, responseRedirect string, err error) {
	if !s.cfg.SingleLogout {
		return false, "", "", "", errors.New("saml: single logout is disabled")
	}
	if err := r.ParseForm(); err != nil {
		return false, "", "", "", fmt.Errorf("saml: parse form: %w", err)
	}
	switch {
	case r.Form.Get("SAMLResponse") != "":
		// The handler keeps no record of the LogoutRequests it sent, so
		// InResponseTo cannot be matched; a replayed LogoutResponse only
		// ends a logout that already happened locally.
		if err := s.sp.ValidateLogoutResponseRequest(r); err != nil { //nolint:staticcheck // see above
			return true, "", "", "", samlError("invalid LogoutResponse", err)
		}
		return true, "", "", "", nil

	case r.Form.Get("SAMLRequest") != "":
		req, err := s.sp.ValidateLogoutRequest(r)
		if err != nil {
			return false, "", "", "", samlError("invalid LogoutRequest", err)
		}
		if req.NameID != nil {
			nameID = req.NameID.Value
		}
		if indexes := req.AllSessionIndexes(); len(indexes) > 0 {
			sessionIndex = indexes[0].Value
		}
		if s.sp.GetSLOBindingLocation(saml.HTTPRedirectBinding) == "" {
			return false, nameID, sessionIndex, "", errors.New("saml: IdP metadata has no HTTP-Redirect SingleLogoutService to answer to")
		}
		u, err := s.sp.MakeRedirectLogoutResponse(req.ID, r.Form.Get("RelayState"))
		if err != nil {
			return false, nameID, sessionIndex, "", fmt.Errorf("saml: make LogoutResponse: %w", err)
		}
		return false, nameID, sessionIndex, u.String(), nil
	}
	return false, "", "", "", errors.New("saml: request has no SAMLRequest or SAMLResponse")
}

// Test reloads the IdP metadata and checks that it has an HTTP-Redirect
// SSO endpoint and a signing certificate.
func (s *SAML) Test(ctx context.Context) error {
	idp, err := loadIDPMetadata(ctx, s.cfg, s.hc)
	if err != nil {
		return err
	}
	probe := saml.ServiceProvider{IDPMetadata: idp}
	if probe.GetSSOBindingLocation(saml.HTTPRedirectBinding) == "" {
		return errors.New("saml: IdP metadata has no HTTP-Redirect SingleSignOnService")
	}
	for _, d := range idp.IDPSSODescriptors {
		for _, kd := range d.KeyDescriptors {
			if kd.Use != "encryption" && len(kd.KeyInfo.X509Data.X509Certificates) > 0 {
				return nil
			}
		}
	}
	return errors.New("saml: IdP metadata has no signing certificate")
}

// samlError unwraps crewjam's InvalidResponseError, whose Error method hides
// the cause, so that logs say what failed.
func samlError(what string, err error) error {
	var ire *saml.InvalidResponseError
	if errors.As(err, &ire) && ire.PrivateErr != nil {
		return fmt.Errorf("saml: %s: %w", what, ire.PrivateErr)
	}
	return fmt.Errorf("saml: %s: %w", what, err)
}

// assertionAttributes is the flattened list of an assertion's attributes.
type assertionAttributes []saml.Attribute

// values returns the non-empty values of every attribute whose Name or
// FriendlyName is name.
func (aa assertionAttributes) values(name string) []string {
	if name == "" {
		return nil
	}
	var out []string
	for _, a := range aa {
		if a.Name != name && a.FriendlyName != name {
			continue
		}
		for _, v := range a.Values {
			if s := strings.TrimSpace(v.Value); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// first returns the first value of the first of names that has one.
func (aa assertionAttributes) first(names ...string) string {
	for _, name := range names {
		if v := aa.values(name); len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// orDefault returns []string{name}, or defaults when name is empty.
func orDefault(name string, defaults []string) []string {
	if name != "" {
		return []string{name}
	}
	return defaults
}

// absoluteURL parses an absolute http(s) URL.
func absoluteURL(what, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("saml: %s must be an absolute http(s) URL, got %q", what, raw)
	}
	return u, nil
}

// parseKeyPair parses the PEM-encoded RSA key (PKCS #8 or PKCS #1) and
// certificate and checks that they match.
func parseKeyPair(keyPEM, certPEM []byte) (*rsa.PrivateKey, *x509.Certificate, error) {
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return nil, nil, errors.New("saml: SP key is not PEM encoded")
	}
	var key *rsa.PrivateKey
	switch keyBlock.Type {
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
		if err != nil {
			return nil, nil, fmt.Errorf("saml: parse SP key: %w", err)
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, nil, fmt.Errorf("saml: SP key must be RSA, got %T", k)
		}
		key = rk
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
		if err != nil {
			return nil, nil, fmt.Errorf("saml: parse SP key: %w", err)
		}
		key = k
	default:
		return nil, nil, fmt.Errorf("saml: unsupported SP key PEM type %q", keyBlock.Type)
	}

	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil || certBlock.Type != "CERTIFICATE" {
		return nil, nil, errors.New("saml: SP certificate is not a PEM CERTIFICATE")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: parse SP certificate: %w", err)
	}
	if !key.PublicKey.Equal(cert.PublicKey) {
		return nil, nil, errors.New("saml: SP certificate does not match the SP key")
	}
	return key, cert, nil
}

// loadIDPMetadata returns the IdP metadata from cfg.IDPMetadataXML or, when
// that is empty, fetched from cfg.IDPMetadataURL.
func loadIDPMetadata(ctx context.Context, cfg SAMLConfig, hc *http.Client) (*saml.EntityDescriptor, error) {
	if strings.TrimSpace(cfg.IDPMetadataXML) != "" {
		return parseIDPMetadata([]byte(cfg.IDPMetadataXML))
	}
	if cfg.IDPMetadataURL == "" {
		return nil, errors.New("saml: IdP metadata URL or XML is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.IDPMetadataURL, nil)
	if err != nil {
		return nil, fmt.Errorf("saml: IdP metadata request: %w", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("saml: fetch IdP metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("saml: fetch IdP metadata: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataSize+1))
	if err != nil {
		return nil, fmt.Errorf("saml: read IdP metadata: %w", err)
	}
	if len(data) > maxMetadataSize {
		return nil, errors.New("saml: IdP metadata is too large")
	}
	return parseIDPMetadata(data)
}

// parseIDPMetadata parses an EntityDescriptor, or an EntitiesDescriptor
// holding exactly one entity with an IDPSSODescriptor.
func parseIDPMetadata(data []byte) (*saml.EntityDescriptor, error) {
	root, err := xmlRootName(data)
	if err != nil {
		return nil, fmt.Errorf("saml: parse IdP metadata: %w", err)
	}
	var entity *saml.EntityDescriptor
	switch root.Local {
	case "EntityDescriptor":
		entity = &saml.EntityDescriptor{}
		if err := xml.Unmarshal(data, entity); err != nil {
			return nil, fmt.Errorf("saml: parse IdP metadata: %w", err)
		}
	case "EntitiesDescriptor":
		var entities saml.EntitiesDescriptor
		if err := xml.Unmarshal(data, &entities); err != nil {
			return nil, fmt.Errorf("saml: parse IdP metadata: %w", err)
		}
		idps := idpEntities(&entities, nil)
		if len(idps) != 1 {
			return nil, fmt.Errorf("saml: IdP metadata holds %d identity providers, expected 1", len(idps))
		}
		entity = &idps[0]
	default:
		return nil, fmt.Errorf("saml: IdP metadata root is <%s>, expected <EntityDescriptor>", root.Local)
	}
	if len(entity.IDPSSODescriptors) == 0 {
		return nil, errors.New("saml: metadata has no IDPSSODescriptor")
	}
	return entity, nil
}

// idpEntities appends to dst the entities of e (recursively) that have an
// IDPSSODescriptor.
func idpEntities(e *saml.EntitiesDescriptor, dst []saml.EntityDescriptor) []saml.EntityDescriptor {
	for _, ed := range e.EntityDescriptors {
		if len(ed.IDPSSODescriptors) > 0 {
			dst = append(dst, ed)
		}
	}
	for i := range e.EntitiesDescriptors {
		dst = idpEntities(&e.EntitiesDescriptors[i], dst)
	}
	return dst
}

// xmlRootName returns the name of the root element of an XML document.
func xmlRootName(data []byte) (xml.Name, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.Name{}, err
		}
		if start, ok := tok.(xml.StartElement); ok {
			return start.Name, nil
		}
	}
}
