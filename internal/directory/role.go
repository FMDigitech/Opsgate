package directory

import (
	"strings"

	"github.com/FMDigitech/opsgate/internal/users"
)

// NormDN makes two spellings of the same DN comparable: DNs are case-insensitive and spaces after commas do not count.
// shortcut: it does not parse escaped commas or multi-valued RDNs; real group DNs in Active Directory are written the
// same way every time. Replace with a DN parser if a directory shows otherwise.
func NormDN(dn string) string {
	parts := strings.Split(strings.TrimSpace(dn), ",")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(p)
	}
	return strings.ToLower(strings.Join(parts, ","))
}

// ResolveRole gives the highest role among the groups a person is in, with its limits. Only the groups that give that
// role count for the limits, joined together: being an operator on one folder and a reader everywhere must not add up
// to an operator everywhere. ok is false when none of their groups is mapped: they are then refused, nobody gets a
// role by default.
// shortcut: folders and sections of same-role groups are joined separately, so {folder A, backups} + {folder B, hosts}
// also gives backups on B; keep a list of pairs per person if that is ever too wide.
func ResolveRole(groups []string, mapping []Mapping) (role users.Role, access users.Access, ok bool) {
	in := map[string]bool{}
	for _, g := range groups {
		in[NormDN(g)] = true
	}
	for _, m := range mapping {
		switch {
		case !in[NormDN(m.GroupDN)] || m.Role.Rank() < role.Rank():
		case m.Role.Rank() > role.Rank():
			role, access, ok = m.Role, m.Access.Explicit(), true
		default:
			access = access.Union(m.Access.Explicit())
		}
	}
	return
}

// normAll is what is stored about a person's groups.
func normAll(groups []string) []string {
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = NormDN(g)
	}
	return out
}
