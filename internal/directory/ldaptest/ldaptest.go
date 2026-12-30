// Package ldaptest is a small in-memory LDAP server over TLS (self-signed certificate) for tests.
// It understands just the searches OpsGate sends; the filter is matched as text, not parsed.
package ldaptest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/glauth/ldap"
)

type User struct {
	DN, SAM, UPN, Mail, Password string
	Groups                       []string // group DNs, written as the directory would (memberOf)
}

type Server struct {
	URL         string // ldaps://127.0.0.1:port
	Fingerprint string
	BaseDN      string
	ServiceDN   string
	ServicePW   string
	Users       []User
	Groups      map[string]string // cn -> DN
}

// New starts the server; it stops with the test.
func New(t *testing.T, base string, users []User, groups map[string]string) *Server {
	t.Helper()
	s := &Server{BaseDN: base, ServiceDN: "cn=svc-opsgate," + base, ServicePW: "service-secret", Users: users, Groups: groups}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "dc.test"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	s.Fingerprint = hex.EncodeToString(sum[:])
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := tls.NewListener(raw, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	s.URL = "ldaps://" + raw.Addr().String()
	srv := ldap.NewServer()
	srv.BindFunc("", s)
	srv.SearchFunc("", s)
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })
	return s
}

// Bind accepts the service account, any user with the right password, and (like many real servers) an empty password
// as an anonymous bind: OpsGate must never let that count as a successful sign-in.
func (s *Server) Bind(dn, pw string, _ net.Conn) (ldap.LDAPResultCode, error) {
	if pw == "" {
		return ldap.LDAPResultSuccess, nil
	}
	if strings.EqualFold(dn, s.ServiceDN) && pw == s.ServicePW {
		return ldap.LDAPResultSuccess, nil
	}
	for _, u := range s.Users {
		if strings.EqualFold(dn, u.DN) && pw == u.Password {
			return ldap.LDAPResultSuccess, nil
		}
	}
	return ldap.LDAPResultInvalidCredentials, nil
}

func (s *Server) Search(_ string, req ldap.SearchRequest, _ net.Conn) (ldap.ServerSearchResult, error) {
	res := ldap.ServerSearchResult{ResultCode: ldap.LDAPResultSuccess}
	f := req.Filter
	switch {
	case req.BaseDN == "": // the root entry, readable without signing in: this server says it is Active Directory
		res.Entries = []*ldap.Entry{{Attributes: []*ldap.EntryAttribute{{Name: "defaultNamingContext", Values: []string{s.BaseDN}},
			{Name: "namingContexts", Values: []string{"CN=Configuration," + s.BaseDN, s.BaseDN}},
			{Name: "supportedCapabilities", Values: []string{"1.2.840.113556.1.4.800"}}}}}
	case req.Scope == ldap.ScopeBaseObject:
		res.Entries = []*ldap.Entry{{DN: s.BaseDN}}
	case strings.Contains(f, "objectClass=group"):
		for cn, dn := range s.Groups {
			res.Entries = append(res.Entries, &ldap.Entry{DN: dn, Attributes: []*ldap.EntryAttribute{{Name: "cn", Values: []string{cn}}}})
		}
	default: // a user search: it matches when the filter names this user's account name, UPN or mail
		for _, u := range s.Users {
			if strings.Contains(f, "(sAMAccountName="+u.SAM+")") || strings.Contains(f, "(userPrincipalName="+u.UPN+")") || (u.Mail != "" && strings.Contains(f, "(mail="+u.Mail+")")) {
				res.Entries = append(res.Entries, &ldap.Entry{DN: u.DN, Attributes: []*ldap.EntryAttribute{
					{Name: "userPrincipalName", Values: []string{u.UPN}}, {Name: "sAMAccountName", Values: []string{u.SAM}}, {Name: "memberOf", Values: u.Groups}}})
			}
		}
	}
	return res, nil
}
