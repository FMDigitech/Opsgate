package directory

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
	"github.com/jcmturner/gokrb5/v8/client"
	"github.com/jcmturner/gokrb5/v8/config"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/iana/flags"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/iana/nametype"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/spnego"
	"github.com/jcmturner/gokrb5/v8/types"
)

// Kerberos mode is for a domain controller without a certificate: the service account's ticket proves the server and
// gives the keys that encrypt the whole LDAP conversation. No password ever crosses the network.

// IsKerberos says whether a directory is reached with Kerberos instead of TLS.
func IsKerberos(rawURL string) bool { return strings.HasPrefix(rawURL, "krb5://") }

// ticket is a signed-in Kerberos account.
type ticket struct {
	cl    *client.Client
	realm string
	tgt   messages.Ticket
	key   types.EncryptionKey
}

func (r *Realm) krbRealm() (string, error) {
	if d := domainOf(r.BaseDN); d != "" {
		return strings.ToUpper(d), nil
	}
	return "", errors.New("Kerberos needs a search base with the domain, like DC=corp,DC=example,DC=com")
}

// kinit signs an account in with the domain controller (which is also the Kerberos server, port 88).
func (r *Realm) kinit(name, password string) (*ticket, error) {
	realm, err := r.krbRealm()
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	aes := []int32{etypeID.AES256_CTS_HMAC_SHA1_96, etypeID.AES128_CTS_HMAC_SHA1_96}
	cfg := config.New()
	cfg.LibDefaults.DefaultRealm = realm
	cfg.LibDefaults.DefaultTktEnctypeIDs, cfg.LibDefaults.DefaultTGSEnctypeIDs, cfg.LibDefaults.PermittedEnctypeIDs = aes, aes, aes
	cfg.LibDefaults.UDPPreferenceLimit = 1 // TCP only: tickets with many groups do not fit in UDP
	cfg.Realms = []config.Realm{{Realm: realm, KDC: []string{net.JoinHostPort(u.Hostname(), "88")}}}
	cl := client.NewWithPassword(name, realm, password, cfg, client.DisablePAFXFAST(true)) // Active Directory does not answer that negotiation
	req, err := messages.NewASReqForTGT(realm, cfg, cl.Credentials.CName())
	if err != nil {
		return nil, err
	}
	rep, err := cl.ASExchange(realm, req, 0)
	if err != nil {
		return nil, krbError(err)
	}
	return &ticket{cl: cl, realm: realm, tgt: rep.Ticket, key: rep.DecryptedEncPart.Key}, nil
}

// krbError turns the answers people can act on into words; the library only returns text.
func krbError(err error) error {
	has := func(codes ...string) bool {
		for _, c := range codes {
			if strings.Contains(err.Error(), c) {
				return true
			}
		}
		return false
	}
	switch {
	case has("KDC_ERR_PREAUTH_FAILED", "KDC_ERR_C_PRINCIPAL_UNKNOWN", "KDC_ERR_CLIENT_REVOKED", "KDC_ERR_KEY_EXPIRED", "Decrypting_Error"):
		return fmt.Errorf("%w, or the account is disabled, locked or must change it", ErrBadPassword)
	case has("KRB_AP_ERR_SKEW", "clock skew"):
		return errors.New("the clocks of OpsGate and the domain controller differ by more than 5 minutes")
	case has("KDC_ERR_ETYPE_NOSUPP"):
		return errors.New("the account has no AES keys: change its password once, then try again")
	case has("KDC_ERR_S_PRINCIPAL_UNKNOWN"):
		return errors.New("the domain does not know this server: use the domain controller's full name")
	}
	return fmt.Errorf("Kerberos sign-in failed: %w", err)
}

// serviceName is the Kerberos name of the service account: svc, svc@domain and DOMAIN\svc are accepted, a DN is not.
func (r *Realm) serviceName() (string, error) {
	name := r.BindDN
	if i := strings.IndexByte(name, '\\'); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.LastIndexByte(name, '@'); i >= 0 && strings.EqualFold(name[i+1:], domainOf(r.BaseDN)) {
		name = name[:i]
	}
	if name == "" || strings.ContainsAny(name, "=@/") {
		return "", errors.New("with Kerberos the service account must be a name of this domain (svc-opsgate), not a DN or another domain")
	}
	return name, nil
}

func (r *Realm) serviceTicket() (*ticket, error) {
	name, err := r.serviceName()
	if err != nil {
		return nil, err
	}
	t, err := r.kinit(name, r.BindSecret)
	if err != nil {
		return nil, fmt.Errorf("the service account cannot sign in: %w", hideBadPassword(err))
	}
	return t, nil
}

// hideBadPassword keeps the text but not the identity: a wrong service password must never look like a person's.
func hideBadPassword(err error) error { return errors.New(err.Error()) }

// openKerberos connects and signs in as the service account; from then on everything is encrypted.
func (r *Realm) openKerberos() (*ldap.Conn, error) {
	t, err := r.serviceTicket()
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	raw, err := net.DialTimeout("tcp", u.Host, netTimeout)
	if err != nil {
		return nil, err
	}
	sc := &sealedConn{Conn: raw, final: make(chan struct{})}
	c := ldap.NewConn(sc, false)
	c.Start()
	c.SetTimeout(netTimeout)
	if err := c.GSSAPIBind(&handshake{t: t, conn: sc}, "ldap/"+u.Hostname(), ""); err != nil {
		c.Close()
		return nil, fmt.Errorf("the domain controller refused the Kerberos connection: %w", hideBadPassword(err))
	}
	return c, nil
}

// handshake is the client side of the SASL GSSAPI bind (RFC 4752). Unlike the library's own, it insists on encryption.
type handshake struct {
	t       *ticket
	conn    *sealedConn
	session types.EncryptionKey
	auth    types.Authenticator
	seal    *sealer
}

// bindRequest is the first message of the bind. The server must prove itself too: Windows wants that asked both in the
// GSS flags and in the Kerberos options, and answers "Invalid Credentials ... data 57" to one without the other.
func bindRequest(cl *client.Client, tkt messages.Ticket, key types.EncryptionKey) (spnego.KRB5Token, error) {
	return spnego.NewKRB5TokenAPREQ(cl, tkt, key, []int{gssapi.ContextFlagMutual, gssapi.ContextFlagReplay,
		gssapi.ContextFlagSequence, gssapi.ContextFlagConf, gssapi.ContextFlagInteg}, []int{flags.APOptionMutualRequired})
}

func (h *handshake) DeleteSecContext() error { return nil }

func (h *handshake) InitSecContext(target string, token []byte) ([]byte, bool, error) {
	return h.InitSecContextWithOptions(target, token, nil)
}

func (h *handshake) InitSecContextWithOptions(target string, token []byte, _ []int) ([]byte, bool, error) {
	if token == nil {
		_, rep, err := h.t.cl.TGSREQGenerateAndExchange(types.NewPrincipalName(nametype.KRB_NT_SRV_INST, target), h.t.realm, h.t.tgt, h.t.key, false)
		if err != nil {
			return nil, false, krbError(err)
		}
		h.session = rep.DecryptedEncPart.Key
		req, err := bindRequest(h.t.cl, rep.Ticket, h.session)
		if err != nil {
			return nil, false, err
		}
		out, err := req.Marshal()
		if err != nil {
			return nil, false, err
		}
		err = req.APReq.DecryptAuthenticator(h.session) // the library does not hand over the values it chose
		h.auth = req.APReq.Authenticator
		return out, true, err
	}
	var rep spnego.KRB5Token
	if err := rep.Unmarshal(token); err != nil {
		return nil, false, err
	}
	if rep.IsKRBError() {
		return nil, false, krbError(rep.KRBError)
	}
	if !rep.IsAPRep() {
		return nil, false, errToken
	}
	b, err := crypto.DecryptEncPart(rep.APRep.EncPart, h.session, keyusage.AP_REP_ENCPART)
	if err != nil {
		return nil, false, errToken
	}
	var part messages.EncAPRepPart
	if err := part.Unmarshal(b); err != nil {
		return nil, false, err
	}
	if !part.CTime.Equal(h.auth.CTime.Truncate(time.Second)) || part.Cusec != h.auth.Cusec { // proves it answers this request
		return nil, false, errToken
	}
	key, sub := h.session, byte(0)
	if len(part.Subkey.KeyValue) > 0 {
		key, sub = part.Subkey, flagSubkey
	}
	h.seal, err = newSealer(key, sub, uint64(h.auth.SeqNumber))
	return []byte{}, false, err
}

// NegotiateSaslAuth picks full encryption among what the server offers, or gives up.
func (h *handshake) NegotiateSaslAuth(token []byte, _ string) ([]byte, error) {
	if h.seal == nil {
		return nil, errToken
	}
	offer, err := h.seal.open(token, false)
	if err != nil {
		return nil, err
	}
	const encrypt = 4
	if len(offer) != 4 || offer[0]&encrypt == 0 {
		return nil, errors.New("the domain controller does not offer encryption with Kerberos")
	}
	limit := int(binary.BigEndian.Uint32(offer) & 0xffffff)
	if h.conn.maxSend = limit - 128; h.conn.maxSend < 1024 { // room for the token around each message
		return nil, errToken
	}
	out, err := h.seal.sign(binary.BigEndian.AppendUint32(nil, encrypt<<24|maxFrame))
	if err != nil {
		return nil, err
	}
	h.conn.seal = h.seal
	close(h.conn.final)
	return out, nil
}

// verifyKerberos proves a person's password. A successful sign-in alone is not proof: someone on the network could play
// the Kerberos server and accept anything. So the person's ticket must also buy one for the service account
// (user-to-user), encrypted with a key that only the real domain and OpsGate know.
func (r *Realm) verifyKerberos(sam, password string) error {
	if sam == "" || strings.ContainsAny(sam, "/@") {
		return errors.New("the directory entry has no usable sAMAccountName")
	}
	svc, err := r.serviceTicket() // a fresh one, so that an old answer cannot be replayed
	if err != nil {
		return err
	}
	who, err := r.kinit(sam, password)
	if err != nil {
		return err
	}
	// Unless told otherwise, Windows takes an account that is not a computer to know only RC4, and refuses a request that
	// does not list it. RC4 may then be the type of the new session key, which nobody uses: the ticket itself is still
	// encrypted with svc.key, and that is the proof.
	who.cl.Config.LibDefaults.DefaultTGSEnctypeIDs = append(who.cl.Config.LibDefaults.DefaultTGSEnctypeIDs, etypeID.RC4_HMAC)
	req, err := messages.NewUser2UserTGSReq(who.cl.Credentials.CName(), who.realm, who.cl.Config, who.tgt, who.key, svc.cl.Credentials.CName(), false, svc.tgt)
	if err != nil {
		return err
	}
	_, rep, err := who.cl.TGSExchange(req, who.realm, who.tgt, who.key, 0)
	if err != nil && strings.Contains(err.Error(), "KDC_ERR_ETYPE_NOSUPP") {
		return errors.New("the password is right, but the domain controller refused to confirm it: on the service account tick \"This account supports Kerberos AES 256 bit encryption\"")
	}
	if err != nil {
		return fmt.Errorf("confirming the password with the service account: %w", krbError(err))
	}
	if err := rep.Ticket.Decrypt(svc.key); err != nil {
		return errToken
	}
	if p := rep.Ticket.DecryptedEncPart; !strings.EqualFold(p.CName.PrincipalNameString(), sam) || p.CRealm != who.realm {
		return errToken
	}
	return nil
}
