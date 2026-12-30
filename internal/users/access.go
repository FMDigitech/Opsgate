package users

import "slices"

// Sections are the areas of OpsGate a directory group can be limited to. Overview, approvals (one's own requests) and
// the own account are always reachable; tokens, users and directories need the admin role.
var Sections = []string{"hosts", "monitoring", "containers", "kubernetes", "proxmox", "backups", "audit", "ai", "credentials"}

// noFolder are the sections whose resources live in no host folder: a group limited to some folders gets them only
// when they are listed explicitly.
var noFolder = []string{"kubernetes", "proxmox"}

// Access limits what a person reaches. nil = no limit, empty = nothing.
type Access struct {
	FolderIDs []int64  `json:"folder_ids"` // host folders, with everything below them
	Sections  []string `json:"sections"`
}

// Explicit spells out the sections of a folder-limited access, so that "all" never includes what has no folder.
func (a Access) Explicit() Access {
	if a.FolderIDs != nil && a.Sections == nil {
		a.Sections = slices.DeleteFunc(slices.Clone(Sections), func(s string) bool { return slices.Contains(noFolder, s) })
	}
	return a
}

// Union allows what either allows.
func (a Access) Union(b Access) Access {
	return Access{FolderIDs: union(a.FolderIDs, b.FolderIDs), Sections: union(a.Sections, b.Sections)}
}

func union[T comparable](a, b []T) []T {
	if a == nil || b == nil {
		return nil
	}
	out := slices.Clone(a)
	for _, v := range b {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// CanUse tells whether the person may use a section. Administrators have no limits.
func (u *User) CanUse(section string) bool {
	return u.Role == RoleAdmin || u.Sections == nil || slices.Contains(u.Sections, section)
}

// FolderLimited tells whether the person sees only the hosts of some folders.
func (u *User) FolderLimited() bool { return u.Role != RoleAdmin && u.FolderIDs != nil }

// Limited tells whether any limit applies.
func (u *User) Limited() bool { return u.FolderLimited() || (u.Role != RoleAdmin && u.Sections != nil) }
