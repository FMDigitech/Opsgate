package httpserver

import (
	"os"
	"regexp"
	"testing"

	"github.com/FMDigitech/opsgate/internal/users"
)

var openToAll = regexp.MustCompile(`^/api/(auth|dashboard|approvals)`)

// A new route or tool must be given a section: until then it is closed to limited people, and this fails.
func TestEveryRouteAndToolHasASection(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`mux\.Handle\("([A-Z]+ )(/api/[^"]*)"`).FindAllStringSubmatch(string(src), -1)
	if len(found) < 100 {
		t.Fatalf("only %d routes read from server.go: update the expression", len(found))
	}
	for _, m := range found {
		if section, known := routeSection(m[1] + m[2]); !known {
			t.Errorf("%s%s has no section in routeSections", m[1], m[2])
		} else if section == "" && !openToAll.MatchString(m[2]) {
			t.Errorf("%s%s is open to everybody", m[1], m[2])
		}
	}
	valid := map[string]bool{"": true}
	for _, s := range users.Sections {
		valid[s] = true
	}
	for _, rs := range routeSections {
		if !valid[rs.section] && rs.section != adminOnly {
			t.Errorf("%s: %q is not in users.Sections", rs.prefix, rs.section)
		}
	}
	for _, tool := range mcpTools {
		if s, ok := toolSections[tool.Name]; !ok || !valid[s] {
			t.Errorf("tool %s has no valid section", tool.Name)
		}
	}
	nobody := &users.User{Role: users.RoleOperator, Access: users.Access{Sections: []string{}}}
	if canUseRoute(nobody, "GET /api/something-new") || canUseTool(nobody, "something_new") {
		t.Error("an unclassified route or tool is open to limited people")
	}
}
