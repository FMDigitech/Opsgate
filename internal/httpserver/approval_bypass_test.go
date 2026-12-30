package httpserver

import (
	"testing"

	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/users"
)

func TestIsAdminManualUI(t *testing.T) {
	admin := &users.User{ID: 1, Role: users.RoleAdmin}
	op := &users.User{ID: 2, Role: users.RoleOperator}
	ro := &users.User{ID: 3, Role: users.RoleReadonly}

	cases := []struct {
		name string
		u    *users.User
		via  string
		want bool
	}{
		{"admin ui", admin, "ui", true},
		{"admin chat", admin, "chat", false},
		{"admin mcp", admin, "mcp:claude", false},
		{"operator ui", op, "ui", false},
		{"readonly ui", ro, "ui", false},
		{"nil user ui", nil, "ui", false},
	}
	for _, c := range cases {
		if got := isAdminManualUI(c.u, c.via); got != c.want {
			t.Errorf("%s: isAdminManualUI = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFileClassOf(t *testing.T) {
	cases := []struct {
		op   fileOp
		want policy.Class
	}{
		{fileOp{Op: "list", Path: "/var/log"}, policy.Read},
		{fileOp{Op: "read", Path: "/etc/nginx/nginx.conf"}, policy.Read},
		{fileOp{Op: "mkdir", Path: "/tmp/a"}, policy.Write},
		{fileOp{Op: "rename", Path: "/tmp/a", To: "/tmp/b"}, policy.Write},
		{fileOp{Op: "write", Path: "/tmp/a"}, policy.Write},
		{fileOp{Op: "write", Path: "/tmp/a", Overwrite: true}, policy.Root},
		{fileOp{Op: "delete", Path: "/tmp/a"}, policy.Destructive},
		{fileOp{Op: "read", Path: "/etc/shadow"}, policy.Destructive},
		{fileOp{Op: "read", Path: "/etc/sudoers.d/ops"}, policy.Destructive},
		{fileOp{Op: "read", Path: "/root/.ssh/id_ed25519"}, policy.Destructive},
		{fileOp{Op: "write", Path: "/home/ops/.ssh/authorized_keys", Overwrite: true}, policy.Destructive},
		{fileOp{Op: "rename", Path: "/tmp/a", To: "/etc/ssh/sshd_config"}, policy.Destructive},
	}
	for _, c := range cases {
		if got := classOf(c.op); got != c.want {
			t.Errorf("classOf(%+v) = %v, want %v", c.op, got, c.want)
		}
	}
}

func TestUIClass(t *testing.T) {
	if got := uiClass(&users.User{Role: users.RoleAdmin}); got != policy.Destructive {
		t.Errorf("admin uiClass = %v, want Destructive", got)
	}
	if got := uiClass(&users.User{Role: users.RoleOperator}); got != policy.Write {
		t.Errorf("operator uiClass = %v, want Write", got)
	}
	if got := uiClass(&users.User{Role: users.RoleReadonly}); got != policy.Read {
		t.Errorf("readonly uiClass = %v, want Read", got)
	}
}
