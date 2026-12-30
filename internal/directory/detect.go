package directory

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/go-ldap/ldap/v3"
)

// capAD is what Active Directory (and Samba AD) announces in supportedCapabilities.
const capAD = "1.2.840.113556.1.4.800"

// Detection is what a directory server says about itself before anyone signs in.
type Detection struct {
	Kind        string   `json:"kind"` // ad or ldap
	URL         string   `json:"url"`
	Fingerprint string   `json:"fingerprint"` // empty with Kerberos
	Domain      string   `json:"domain"`      // corp.example.com, empty when the base is not made of DC parts
	BaseDNs     []string `json:"base_dns"`    // best guess first; empty when the server does not say
}

// Detect works out the settings from a server name, an AD domain name or a full URL: ldaps first, then ldap
// with StartTLS, then Kerberos (Active Directory without a certificate).
func Detect(host string) (*Detection, error) {
	host = strings.TrimSpace(host)
	tries := []string{host}
	if !strings.Contains(host, "://") {
		tries = []string{"ldaps://" + host, "ldap://" + host, "krb5://" + host}
	}
	var failed []string
	for _, raw := range tries {
		u, err := NormalizeURL(raw)
		if err != nil {
			return nil, err
		}
		d, dc, err := readRoot(u)
		if err != nil {
			failed = append(failed, u+": "+err.Error())
			continue
		}
		// A domain name answers from any domain controller, each with its own certificate: pin the one that replied.
		if p, _ := url.Parse(u); dc != "" && strings.EqualFold(p.Hostname(), d.Domain) {
			if one, _, err := readRoot(withHost(u, dc)); err == nil {
				d = one
			}
		}
		return d, nil
	}
	return nil, fmt.Errorf("no directory found (%s)", strings.Join(failed, "; "))
}

// readRoot reads the root entry, which directories show without signing in, and returns the server's own DNS name too.
func readRoot(rawURL string) (*Detection, string, error) {
	c, err := dialRoot(rawURL)
	if err != nil {
		return nil, "", err
	}
	defer c.Close()
	d := &Detection{Kind: "ldap", URL: rawURL, BaseDNs: []string{}}
	if !IsKerberos(rawURL) {
		if d.Fingerprint, err = peerFingerprint(c); err != nil {
			return nil, "", err
		}
	}
	res, err := c.Search(ldap.NewSearchRequest("", ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, 10, false, "(objectClass=*)",
		[]string{"defaultNamingContext", "namingContexts", "supportedCapabilities", "dnsHostName"}, nil))
	if err != nil {
		return nil, "", fmt.Errorf("cannot read the server description: %w", err)
	}
	if len(res.Entries) == 0 {
		return d, "", nil
	}
	e := res.Entries[0]
	if base := first(e, "defaultNamingContext"); base != "" {
		d.BaseDNs = append(d.BaseDNs, base)
	}
	if slices.Contains(e.GetAttributeValues("supportedCapabilities"), capAD) {
		d.Kind = "ad" // its other naming contexts are configuration, schema and DNS: no people there
	} else {
		for _, dn := range e.GetAttributeValues("namingContexts") {
			if dn != "" && !slices.Contains(d.BaseDNs, dn) {
				d.BaseDNs = append(d.BaseDNs, dn)
			}
		}
	}
	if len(d.BaseDNs) > 0 {
		d.Domain = domainOf(d.BaseDNs[0])
	}
	dc := first(e, "dnsHostName")
	if IsKerberos(rawURL) {
		if d.Kind != "ad" || dc == "" {
			return nil, "", errors.New("Kerberos sign-in needs Active Directory")
		}
		d.URL = withHost(rawURL, dc) // tickets are issued for the server's own name, never for an alias or an address
	}
	return d, dc, nil
}

// dialRoot connects to read the root entry. For Kerberos that happens before anyone signs in, so in clear: the entry is
// public, no password is sent, and a false answer only leads to a server that cannot prove itself later.
func dialRoot(rawURL string) (*ldap.Conn, error) {
	if !IsKerberos(rawURL) {
		return dial(rawURL, "")
	}
	c, err := ldap.DialURL("ldap"+strings.TrimPrefix(rawURL, "krb5"), ldap.DialWithDialer(&net.Dialer{Timeout: netTimeout}))
	if err == nil {
		c.SetTimeout(netTimeout)
	}
	return c, err
}

// withHost changes the server name of a normalized URL and keeps scheme and port.
func withHost(rawURL, host string) string {
	u, _ := url.Parse(rawURL)
	return u.Scheme + "://" + net.JoinHostPort(host, u.Port())
}

// domainOf turns DC=corp,DC=example,DC=com into corp.example.com.
func domainOf(baseDN string) string {
	dn, err := ldap.ParseDN(baseDN)
	if err != nil {
		return ""
	}
	var parts []string
	for _, rdn := range dn.RDNs {
		for _, a := range rdn.Attributes {
			if strings.EqualFold(a.Type, "DC") {
				parts = append(parts, a.Value)
			}
		}
	}
	return strings.ToLower(strings.Join(parts, "."))
}

// QualifyLogin completes a short Active Directory account name (svc-opsgate) with the domain; a DN, user@domain or
// DOMAIN\user stays as typed.
func QualifyLogin(login, baseDN string) string {
	if d := domainOf(baseDN); login != "" && d != "" && !strings.ContainsAny(login, `=@\`) {
		return login + "@" + d
	}
	return login
}
