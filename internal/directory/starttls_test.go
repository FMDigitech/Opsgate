package directory

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-ldap/ldap/v3"
)

func TestStartTLSError(t *testing.T) {
	noCert := startTLSError(ldap.NewError(ldap.LDAPResultUnavailable, errors.New("Error initializing SSL/TLS")))
	other := startTLSError(ldap.NewError(ldap.LDAPResultProtocolError, errors.New("unsupported")))
	if !strings.Contains(noCert.Error(), "no usable certificate") || strings.Contains(other.Error(), "certificate") {
		t.Errorf("%v / %v", noCert, other)
	}
}
