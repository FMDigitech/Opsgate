// Package directory signs people in with a company directory (Active Directory or any LDAP server) and
// turns their group membership into an OpsGate role. Nothing is written to the directory.
package directory

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
)

// Defaults for the user search; %s is replaced by the escaped login name wherever it appears.
const (
	FilterAD   = `(&(objectClass=user)(objectCategory=person)(|(sAMAccountName=%s)(userPrincipalName=%s)(mail=%s)))`
	FilterLDAP = `(&(objectClass=inetOrgPerson)(|(uid=%s)(mail=%s)))`
	// chainMatch is Active Directory's "in chain" rule: all groups a user belongs to, directly or through other groups.
	chainMatch = "1.2.840.113556.1.4.1941"
	netTimeout = 10 * time.Second
)

var (
	ErrUserNotFound = errors.New("no such user in the directory")
	ErrBadPassword  = errors.New("wrong password")
)

// Realm is one directory, with the service account secret in clear (only ever held in memory).
type Realm struct {
	ID          int64
	Name        string
	URL         string // ldaps://host:636, ldap://host:389 (StartTLS is then required) or krb5://host:389 (Kerberos encrypts)
	Fingerprint string // SHA-256 of the server certificate, hex; empty with Kerberos
	BaseDN      string
	BindDN      string
	BindSecret  string
	UserFilter  string
	Nested      bool
	Enabled     bool
}

// Identity is what the directory says about one person.
type Identity struct {
	DN     string
	Login  string   // what becomes the OpsGate account name (the UPN, else the mail, else uid@realm)
	Groups []string // group DNs, lower-case
	sam    string   // sAMAccountName, the Kerberos name
}

// NormalizeURL accepts ldaps://host[:636], ldap://host[:389] or krb5://host[:389]; plain ldap is only ever used with StartTLS.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "ldaps" && u.Scheme != "ldap" && u.Scheme != "krb5") || u.Hostname() == "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("URL must be ldaps://host[:port] (or ldap://host[:port], which uses StartTLS, or krb5://host[:port] for Active Directory with Kerberos)")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"ldaps": "636", "ldap": "389", "krb5": "389"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(u.Hostname(), port), nil
}

func tlsConfig(fingerprint string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // chain validation replaced by the fingerprint check below (internal CAs, self-signed certificates)
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if fingerprint == "" { // probing: the caller is about to pin what it sees
				return nil
			}
			sum := sha256.Sum256(raw[0])
			if hex.EncodeToString(sum[:]) != fingerprint {
				return errors.New("the directory certificate changed: check it and add the directory again")
			}
			return nil
		},
	}
}

// startTLSError explains the usual reason a domain controller refuses encryption: Windows installs no certificate for it.
func startTLSError(err error) error {
	if ldap.IsErrorWithCode(err, ldap.LDAPResultUnavailable) {
		return fmt.Errorf("the server has no usable certificate for encrypted connections: install one on it, or use Kerberos (see docs/users-and-directory.md): %w", err)
	}
	return fmt.Errorf("the server does not offer StartTLS: %w", err)
}

// dial opens a connection that is always encrypted: ldaps from the start, or ldap upgraded with StartTLS.
func dial(rawURL, fingerprint string) (*ldap.Conn, error) {
	cfg := tlsConfig(fingerprint)
	d := &net.Dialer{Timeout: netTimeout}
	var c *ldap.Conn
	var err error
	if strings.HasPrefix(rawURL, "ldaps://") {
		c, err = ldap.DialURL(rawURL, ldap.DialWithDialer(d), ldap.DialWithTLSConfig(cfg))
	} else if c, err = ldap.DialURL(rawURL, ldap.DialWithDialer(d)); err == nil {
		if err = c.StartTLS(cfg); err != nil {
			c.Close()
			return nil, startTLSError(err)
		}
	}
	if err != nil {
		return nil, err
	}
	c.SetTimeout(netTimeout)
	return c, nil
}

// Probe returns the fingerprint of the certificate the directory presents (trust on first use, as for Proxmox).
func Probe(rawURL string) (string, error) {
	c, err := dial(rawURL, "")
	if err != nil {
		return "", err
	}
	defer c.Close()
	return peerFingerprint(c)
}

func peerFingerprint(c *ldap.Conn) (string, error) {
	st, ok := c.TLSConnectionState()
	if !ok || len(st.PeerCertificates) == 0 {
		return "", errors.New("no certificate presented")
	}
	sum := sha256.Sum256(st.PeerCertificates[0].Raw)
	return hex.EncodeToString(sum[:]), nil
}

// open connects and binds with the service account.
func (r *Realm) open() (*ldap.Conn, error) {
	if r.BindSecret == "" { // an empty password would be an anonymous bind, which "succeeds"
		return nil, errors.New("the service account needs a password")
	}
	if IsKerberos(r.URL) {
		return r.openKerberos()
	}
	c, err := dial(r.URL, r.Fingerprint)
	if err != nil {
		return nil, err
	}
	if err := c.Bind(r.BindDN, r.BindSecret); err != nil {
		c.Close()
		return nil, fmt.Errorf("the service account cannot sign in: %w", err)
	}
	return c, nil
}

// Check says whether the service account can sign in and read the base DN.
func (r *Realm) Check() error {
	c, err := r.open()
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Search(ldap.NewSearchRequest(r.BaseDN, ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, 10, false, "(objectClass=*)", []string{"1.1"}, nil))
	if err != nil {
		return fmt.Errorf("cannot read the base DN: %w", err)
	}
	return nil
}

func (r *Realm) filter(login string) string {
	return strings.ReplaceAll(r.UserFilter, "%s", ldap.EscapeFilter(login))
}

func first(e *ldap.Entry, attrs ...string) string {
	for _, a := range attrs {
		if v := strings.TrimSpace(e.GetAttributeValue(a)); v != "" {
			return v
		}
	}
	return ""
}

// find looks the person up with the service account (on c) and collects their groups.
func (r *Realm) find(c *ldap.Conn, login string) (*Identity, error) {
	res, err := c.Search(ldap.NewSearchRequest(r.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, 10, false, r.filter(login),
		[]string{"userPrincipalName", "mail", "sAMAccountName", "uid", "memberOf"}, nil))
	if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return nil, err
	}
	if res == nil || len(res.Entries) != 1 { // none, or ambiguous: never guess who is signing in
		return nil, ErrUserNotFound
	}
	e := res.Entries[0]
	id := &Identity{DN: e.DN, Login: strings.ToLower(first(e, "userPrincipalName", "mail")), sam: first(e, "sAMAccountName")}
	if id.Login == "" {
		if short := first(e, "sAMAccountName", "uid"); short != "" {
			id.Login = strings.ToLower(short + "@" + r.Name)
		}
	}
	if id.Login == "" {
		return nil, errors.New("the directory entry has no userPrincipalName, mail, sAMAccountName or uid")
	}
	seen := map[string]bool{}
	add := func(dn string) {
		if dn = NormDN(dn); dn != "" && !seen[dn] {
			seen[dn] = true
			id.Groups = append(id.Groups, dn)
		}
	}
	for _, g := range e.GetAttributeValues("memberOf") {
		add(g)
	}
	if r.Nested {
		res, err := c.Search(ldap.NewSearchRequest(r.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 1000, 10, false,
			"(member:"+chainMatch+":="+ldap.EscapeFilter(e.DN)+")", []string{"1.1"}, nil))
		if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
			return nil, fmt.Errorf("cannot read nested groups: %w", err)
		}
		for _, g := range res.Entries {
			add(g.DN)
		}
	}
	return id, nil
}

// Lookup finds a person and their groups without a password (used to test a role mapping).
func (r *Realm) Lookup(login string) (*Identity, error) {
	c, err := r.open()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return r.find(c, login)
}

// Authenticate finds the person, then proves the password by signing in as them.
func (r *Realm) Authenticate(login, password string) (*Identity, error) {
	if password == "" { // LDAP treats a bind with an empty password as anonymous and accepts it
		return nil, ErrBadPassword
	}
	c, err := r.open()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	id, err := r.find(c, login)
	if err != nil {
		return nil, err
	}
	if IsKerberos(r.URL) {
		if err := r.verifyKerberos(id.sam, password); err != nil {
			return nil, err
		}
		return id, nil
	}
	if err := c.Bind(id.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return nil, ErrBadPassword
		}
		return nil, err
	}
	return id, nil
}

// Group is a directory group, to pick from when mapping groups to roles.
type Group struct {
	DN   string `json:"dn"`
	Name string `json:"name"`
}

// Groups searches groups by (part of) their name; at most 50.
func (r *Realm) Groups(q string) ([]Group, error) {
	c, err := r.open()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	f := "(|(objectClass=group)(objectClass=groupOfNames)(objectClass=groupOfUniqueNames)(objectClass=posixGroup))"
	if q = strings.TrimSpace(q); q != "" {
		f = "(&" + f + "(cn=*" + ldap.EscapeFilter(q) + "*))"
	}
	res, err := c.Search(ldap.NewSearchRequest(r.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 50, 10, false, f, []string{"cn"}, nil))
	if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return nil, err
	}
	out := []Group{}
	if res != nil {
		for _, e := range res.Entries {
			out = append(out, Group{DN: e.DN, Name: e.GetAttributeValue("cn")})
		}
	}
	return out, nil
}
