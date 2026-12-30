package directory

import (
	"encoding/binary"
	"testing"

	"github.com/jcmturner/gokrb5/v8/client"
	"github.com/jcmturner/gokrb5/v8/config"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/iana/flags"
	"github.com/jcmturner/gokrb5/v8/iana/nametype"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/spnego"
	"github.com/jcmturner/gokrb5/v8/types"
)

// Samba accepts a request that asks for mutual authentication in only one of the two places, Windows does not.
func TestBindRequestAsksForMutualAuthenticationTwice(t *testing.T) {
	cl := client.NewWithPassword("svc", "CORP.TEST", "x", config.New())
	key := types.EncryptionKey{KeyType: etypeID.AES256_CTS_HMAC_SHA1_96, KeyValue: make([]byte, 32)}
	tkt := messages.Ticket{TktVNO: 5, Realm: "CORP.TEST", SName: types.NewPrincipalName(nametype.KRB_NT_SRV_INST, "ldap/dc.corp.test"),
		EncPart: types.EncryptedData{EType: key.KeyType, Cipher: []byte{1}}}
	req, err := bindRequest(cl, tkt, key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := req.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var got spnego.KRB5Token // what is on the wire
	if err := got.Unmarshal(b); err != nil {
		t.Fatal(err)
	}
	if !types.IsFlagSet(&got.APReq.APOptions, flags.APOptionMutualRequired) {
		t.Error("the Kerberos options do not ask for mutual authentication")
	}
	if err := got.APReq.DecryptAuthenticator(key); err != nil {
		t.Fatal(err)
	}
	if f := binary.LittleEndian.Uint32(got.APReq.Authenticator.Cksum.Checksum[20:24]); f&gssapi.ContextFlagMutual == 0 {
		t.Error("the GSS flags do not ask for mutual authentication")
	}
}
