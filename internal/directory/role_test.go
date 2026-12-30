package directory

import (
	"reflect"
	"testing"

	"github.com/FMDigitech/opsgate/internal/users"
)

func TestResolveRoleTakesTheHighestAndDeniesByDefault(t *testing.T) {
	m := []Mapping{
		{GroupDN: "CN=OpsGate Readers, OU=Groups,DC=corp,DC=local", Role: users.RoleReadonly},
		{GroupDN: "CN=OpsGate Ops,OU=Groups,DC=corp,DC=local", Role: users.RoleOperator},
		{GroupDN: "CN=OpsGate Admins,OU=Groups,DC=corp,DC=local", Role: users.RoleAdmin},
	}
	cases := []struct {
		name   string
		groups []string
		want   users.Role
		ok     bool
	}{
		{"no groups", nil, "", false},
		{"unmapped group", []string{"cn=sales,dc=corp,dc=local"}, "", false},
		{"one group, other spelling", []string{"cn=opsgate readers,ou=groups,dc=corp,dc=local"}, users.RoleReadonly, true},
		{"highest wins", []string{"CN=OpsGate Readers,OU=Groups,DC=corp,DC=local", "CN=OpsGate Admins,OU=Groups,DC=corp,DC=local", "CN=OpsGate Ops,OU=Groups,DC=corp,DC=local"}, users.RoleAdmin, true},
		{"operator over readonly", []string{"CN=OpsGate Readers,OU=Groups,DC=corp,DC=local", "CN=OpsGate Ops,OU=Groups,DC=corp,DC=local"}, users.RoleOperator, true},
	}
	for _, c := range cases {
		got, _, ok := ResolveRole(c.groups, m)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %q,%v want %q,%v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestResolveRoleLimits(t *testing.T) {
	limit := func(f []int64, s ...string) users.Access { return users.Access{FolderIDs: f, Sections: s} }
	m := []Mapping{
		{GroupDN: "cn=read-all", Role: users.RoleReadonly},
		{GroupDN: "cn=read-1", Role: users.RoleReadonly, Access: limit([]int64{1}, "hosts")},
		{GroupDN: "cn=ops-1", Role: users.RoleOperator, Access: limit([]int64{1}, "hosts")},
		{GroupDN: "cn=ops-2", Role: users.RoleOperator, Access: limit([]int64{2}, "hosts", "proxmox")},
		{GroupDN: "cn=folder-only", Role: users.RoleReadonly, Access: limit([]int64{3})},
	}
	for _, c := range []struct {
		groups []string
		want   users.Access
	}{
		{[]string{"cn=read-all"}, users.Access{}},
		{[]string{"cn=read-all", "cn=read-1"}, users.Access{}},                                                                        // same role: the wider wins
		{[]string{"cn=read-all", "cn=ops-1"}, limit([]int64{1}, "hosts")},                                                             // never operator everywhere
		{[]string{"cn=ops-1", "cn=ops-2"}, limit([]int64{1, 2}, "hosts", "proxmox")},                                                  // same role: joined
		{[]string{"cn=folder-only"}, limit([]int64{3}, "hosts", "monitoring", "containers", "backups", "audit", "ai", "credentials")}, // no Kubernetes or Proxmox unless listed
	} {
		if _, got, ok := ResolveRole(c.groups, m); !ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: got %+v want %+v", c.groups, got, c.want)
		}
	}
}

func TestNormalizeURLAndFilter(t *testing.T) {
	for in, want := range map[string]string{"ldaps://dc.corp.local": "ldaps://dc.corp.local:636", "ldap://dc:389/": "ldap://dc:389"} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("%s -> %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"http://dc", "dc.corp.local", "ldaps://", "ldaps://dc/ou=x"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// what a person types can never add a clause to the search
	r := &Realm{UserFilter: FilterAD}
	got := r.filter("*)(uid=*))(|(x=")
	if want := `(&(objectClass=user)(objectCategory=person)(|(sAMAccountName=\2a\29\28uid=\2a\29\29\28|\28x=)(userPrincipalName=\2a\29\28uid=\2a\29\29\28|\28x=)(mail=\2a\29\28uid=\2a\29\29\28|\28x=)))`; got != want {
		t.Errorf("filter not escaped:\n got %s\nwant %s", got, want)
	}
}
