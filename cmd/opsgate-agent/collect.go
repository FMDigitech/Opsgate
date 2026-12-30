package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

// The report is plain text in sections, close to what the system says; internal/monitor/probe.go reads it.
var modules = map[string]func(context.Context, *bytes.Buffer){
	agentapi.Systemd: func(ctx context.Context, w *bytes.Buffer) {
		section(w, "SYSTEMD", firstLines(output(ctx, "systemctl", "list-units", "--type=service", "--all", "--no-pager", "--no-legend", "--plain"), 500))
	},
	agentapi.Ports: func(ctx context.Context, w *bytes.Buffer) {
		out := output(ctx, "ss", "-tlnpH")
		if out == "" {
			_, out, _ = strings.Cut(output(ctx, "netstat", "-tln"), "State")
		}
		section(w, "PORTS", firstLines(out, 300))
	},
	agentapi.Docker: func(ctx context.Context, w *bytes.Buffer) {
		section(w, "DOCKER", containers(ctx, dockerSocket))
	},
	agentapi.Raid: func(ctx context.Context, w *bytes.Buffer) {
		section(w, "MDSTAT", file("/proc/mdstat"))
		section(w, "ZPOOL", output(ctx, "zpool", "list", "-H", "-o", "name,health"))
	},
	agentapi.Smart: func(ctx context.Context, w *bytes.Buffer) { section(w, "SMART", smart(ctx)) },
}

func (a *agent) report(ctx context.Context) []byte {
	var w bytes.Buffer
	var on []string
	for _, name := range agentapi.Modules { // in a fixed order; names this version does not know are left out
		for _, want := range a.config.Modules {
			if name == want {
				on = append(on, name)
			}
		}
	}
	about := agentapi.Version + "\nmodules " + strings.Join(on, " ")
	if a.updateErr != "" {
		about += "\nupdate-error " + strings.Join(strings.Fields(a.updateErr), " ")
	}
	section(&w, "AGENT", about)

	host, _ := os.Hostname()
	var distro string
	for _, line := range strings.Split(file("/etc/os-release"), "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			distro = strings.Trim(v, `"'`)
		}
	}
	section(&w, "SYS", host+"\n"+strings.TrimSpace(file("/proc/sys/kernel/ostype"))+" "+strings.TrimSpace(file("/proc/sys/kernel/osrelease"))+"\n"+distro)

	stat := file("/proc/stat")
	cpus := 0
	for _, line := range strings.Split(stat, "\n") {
		if len(line) > 3 && strings.HasPrefix(line, "cpu") && line[3] >= '0' && line[3] <= '9' {
			cpus++
		}
	}
	section(&w, "CPUS", fmt.Sprint(cpus))
	section(&w, "CPU1", firstLines(stat, 1))
	time.Sleep(200 * time.Millisecond)
	section(&w, "CPU2", firstLines(file("/proc/stat"), 1))
	section(&w, "MEM", file("/proc/meminfo"))
	section(&w, "LOAD", file("/proc/loadavg"))
	section(&w, "UPTIME", file("/proc/uptime"))
	section(&w, "NET", file("/proc/net/dev"))
	section(&w, "DISK", output(ctx, "df", "-P", "-k"))
	section(&w, "INODES", output(ctx, "df", "-P", "-i"))
	section(&w, "DISKIO", file("/proc/diskstats"))
	var links strings.Builder
	states, _ := filepath.Glob("/sys/class/net/*/operstate")
	for _, path := range states {
		fmt.Fprintln(&links, filepath.Base(filepath.Dir(path)), strings.TrimSpace(file(path)))
	}
	section(&w, "LINKS", links.String())
	for _, name := range on {
		modules[name](ctx, &w)
	}
	if len(a.config.Databases) > 0 {
		section(&w, "DATABASES", databases(ctx, a.config.Databases))
	}
	return w.Bytes()
}

func section(w *bytes.Buffer, name, body string) {
	fmt.Fprintf(w, "===%s===\n%s\n", name, strings.TrimRight(body, "\n"))
}

func file(path string) string {
	b, _ := os.ReadFile(path) // what is missing stays out of the report
	return string(b)
}

func firstLines(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	return strings.Join(lines[:min(n, len(lines))], "\n")
}

// output runs a fixed command. The exit status does not count: df fails for one bad mount and still lists the others.
func output(ctx context.Context, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = time.Second
	b, _ := cmd.Output()
	return string(b)
}

// containers asks the Docker Engine for its list: name, state and status, one per line.
func containers(ctx context.Context, docker engine) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var list []engineContainer
	if docker.call(ctx, http.MethodGet, "/containers/json?all=1", nil, &list) != nil {
		return ""
	}
	var out strings.Builder
	for _, c := range list {
		// Swarm and Kubernetes give a new name at every start: as services they would only come and go.
		if len(c.Names) == 0 || c.Labels["com.docker.swarm.task.id"] != "" || c.Labels["io.kubernetes.pod.name"] != "" {
			continue
		}
		fmt.Fprintf(&out, "%s\t%s\t%s\n", strings.TrimPrefix(c.Names[0], "/"), c.State, strings.Join(strings.Fields(c.Status), " "))
	}
	return firstLines(out.String(), 500)
}

var lastSmart struct {
	at  time.Time
	out string
}

// smart gives name, health, temperature and model of each disk. Health changes slowly: the disks are asked every 5 minutes.
func smart(ctx context.Context) string {
	if time.Since(lastSmart.at) < 5*time.Minute {
		return lastSmart.out
	}
	var out strings.Builder
	for _, line := range strings.Split(output(ctx, "smartctl", "--scan"), "\n") {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line) // /dev/sda -d scsi
		if len(f) < 3 {
			continue
		}
		name := filepath.Base(f[0])
		if strings.Contains(f[2], ",") { // behind a RAID controller all disks share one device
			name = f[2]
		}
		// standby: a sleeping disk must not be woken up by its monitoring.
		if s := smartLine(name, output(ctx, "smartctl", "-n", "standby", "-j", "-i", "-H", "-A", "-d", f[2], f[0])); s != "" {
			fmt.Fprintln(&out, s)
		}
	}
	lastSmart.at, lastSmart.out = time.Now(), out.String()
	return lastSmart.out
}

func smartLine(name, report string) string {
	var r struct {
		Model  string `json:"model_name"`
		Status *struct {
			Passed bool `json:"passed"`
		} `json:"smart_status"`
		Temperature struct {
			Current int `json:"current"`
		} `json:"temperature"`
	}
	if json.Unmarshal([]byte(report), &r) != nil {
		return ""
	}
	health, temp := "failed", ""
	switch {
	case r.Status == nil && (strings.Contains(report, "STANDBY") || strings.Contains(report, "SLEEP")):
		health = "standby"
	case r.Status == nil: // virtual disks and card readers
		return ""
	case r.Status.Passed:
		health = "passed"
	}
	if r.Temperature.Current > 0 {
		temp = fmt.Sprint(r.Temperature.Current)
	}
	return strings.Join([]string{name, health, temp, strings.Join(strings.Fields(r.Model), " ")}, "\t")
}
