package docker

import (
	"strings"
	"testing"
)

func TestParseJoinsStatsAndStacks(t *testing.T) {
	out := "abc123|web|nginx:1|running|Up 2 hours|0.0.0.0:80->80/tcp|shop\n" +
		"def456|old|redis:7|exited|Exited (0) 1 day ago||\n@@@\n" +
		"abc123|0.50%|12MiB / 1GiB\n@@@\nnginx:1|1a2b|190MB\n@@@\ndata|local\ngarbage line\n"
	s := Parse(out)
	if len(s.Containers) != 2 || len(s.Images) != 1 || len(s.Volumes) != 1 {
		t.Fatalf("unexpected snapshot: %+v", s)
	}
	if c := s.Containers[0]; c.Stack != "shop" || c.CPU != "0.50%" || c.Memory != "12MiB / 1GiB" {
		t.Errorf("web: %+v", c)
	}
	if c := s.Containers[1]; c.State != "exited" || c.CPU != "" || c.Stack != "" {
		t.Errorf("old: %+v", c)
	}
	if e := Parse(""); e.Containers == nil || e.Images == nil || e.Volumes == nil {
		t.Error("empty snapshot must have empty slices, not null")
	}
}

func TestCommandsRejectInjection(t *testing.T) {
	if cmd, err := ActionCommand("restart", "web-1"); err != nil || cmd != "docker restart web-1" {
		t.Errorf("%q %v", cmd, err)
	}
	for _, name := range []string{"", "a b", "a;rm -rf /", "$(id)", "-f", "a\nb", strings.Repeat("a", 200)} {
		if _, err := ActionCommand("stop", name); err == nil {
			t.Errorf("name %q accepted", name)
		}
		if _, err := LogsCommand(name, 10); err == nil {
			t.Errorf("logs name %q accepted", name)
		}
	}
	if cmd, err := ActionCommand("kill", "web"); err != nil || cmd != "docker kill web" {
		t.Errorf("kill: %q %v", cmd, err)
	}
	if _, err := ActionCommand("rm", "web"); err == nil {
		t.Error("rm must not be an action")
	}
	if cmd, _ := LogsCommand("web", 99999); !strings.Contains(cmd, "--tail 1000 ") {
		t.Errorf("tail not clamped: %q", cmd)
	}
}

func TestParseCommand(t *testing.T) {
	restart, _ := ActionCommand("restart", "web-1")
	logs, _ := LogsCommand("web", 0)
	if a, n, _, ok := ParseCommand(restart); !ok || a != "restart" || n != "web-1" {
		t.Errorf("%s: %s %s %v", restart, a, n, ok)
	}
	if a, n, tail, ok := ParseCommand(logs); !ok || a != "logs" || n != "web" || tail != 200 {
		t.Errorf("%s: %s %s %d %v", logs, a, n, tail, ok)
	}
	for _, cmd := range []string{"docker rm web", "docker restart a b", "docker restart web; id", "docker restart web\n", "docker restart -t0 web", "sudo docker restart web", "docker logs web"} {
		if _, _, _, ok := ParseCommand(cmd); ok {
			t.Errorf("%q accepted", cmd)
		}
	}
}

func TestQuickCommandLeavesOutOnlyTheStatistics(t *testing.T) {
	if strings.Contains(QuickCommand, "docker stats") || strings.Count(QuickCommand, "@@@") != strings.Count(SnapshotCommand, "@@@") {
		t.Fatal(QuickCommand)
	}
}
