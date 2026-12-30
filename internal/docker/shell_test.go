package docker

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// SnapshotCommand passa da una shell vera: ogni sezione deve ricevere intatto il suo --format.
func TestSnapshotCommandSurvivesTheShell(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in ps) echo \"ps|$4\";; stats) echo \"stats|$4\";; images) echo \"images|$3\";; volume) echo \"volume|$4\";; esac\n"
	if err := os.WriteFile(dir+"/docker", []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", SnapshotCommand)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{
		`ps|{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}|{{.Label "com.docker.compose.project"}}`,
		"stats|{{.ID}}|{{.CPUPerc}}|{{.MemUsage}}",
		"images|{{.Repository}}:{{.Tag}}|{{.ID}}|{{.Size}}",
		"volume|{{.Name}}|{{.Driver}}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "@@@"); n != 3 {
		t.Errorf("want 3 separators, got %d", n)
	}
}
