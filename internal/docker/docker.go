// Package docker discovers containers, images and volumes on a host from the output of fixed,
// read-only docker commands run over SSH (the agent of a host fills the same Snapshot by itself), and builds the (validated) commands for logs and actions.
package docker

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// SnapshotCommand is not user input and only reads, so it skips the command policy (which would
// classify the Go templates as writes). One SSH round trip: containers, stats, images, volumes.
const SnapshotCommand = listCommand + `if command -v timeout >/dev/null 2>&1; then timeout 8 ` + statsCommand + `; else ` + statsCommand + `; fi; ` + restCommand

// QuickCommand is SnapshotCommand without the statistics, which take docker a couple of seconds.
const QuickCommand = listCommand + restCommand

const (
	listCommand = `docker ps -a --format '{{.ID}}|{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}|{{.Label "com.docker.compose.project"}}'; echo '@@@'; `
	restCommand = `echo '@@@'; docker images --format '{{.Repository}}:{{.Tag}}|{{.ID}}|{{.Size}}'; echo '@@@'; ` +
		`docker volume ls --format '{{.Name}}|{{.Driver}}'`
)

// One hung container blocks `docker stats` forever: bounded where possible, so the host still lists the rest.
const statsCommand = `docker stats --no-stream --format '{{.ID}}|{{.CPUPerc}}|{{.MemUsage}}|{{.NetIO}}|{{.BlockIO}}|{{.PIDs}}'`

type Container struct {
	Network string `json:"network"`
	Disk    string `json:"disk"`
	PIDs    string `json:"pids"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Ports   string `json:"ports"`
	Stack   string `json:"stack"`  // compose project, empty if none
	CPU     string `json:"cpu"`    // only for running containers
	Memory  string `json:"memory"` // idem
}

type Image struct {
	Name string `json:"name"`
	ID   string `json:"id"`
	Size string `json:"size"`
}

type Volume struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
}

type Snapshot struct {
	Containers []Container `json:"containers"`
	Images     []Image     `json:"images"`
	Volumes    []Volume    `json:"volumes"`
}

// Parse reads the stdout of SnapshotCommand. Malformed lines are skipped.
func Parse(stdout string) Snapshot {
	s := Snapshot{Containers: []Container{}, Images: []Image{}, Volumes: []Volume{}}
	parts := strings.Split(stdout, "@@@")
	for len(parts) < 4 {
		parts = append(parts, "")
	}
	stats := map[string][5]string{}
	for _, f := range rows(parts[1], 3) {
		stats[f[0]] = [5]string{f[1], f[2]}
	}
	for _, f := range rows(parts[1], 6) {
		stats[f[0]] = [5]string{f[1], f[2], f[3], f[4], f[5]}
	}
	for _, f := range rows(parts[0], 7) {
		st := stats[f[0]]
		s.Containers = append(s.Containers, Container{ID: f[0], Name: f[1], Image: f[2], State: f[3], Status: f[4], Ports: f[5], Stack: f[6], CPU: st[0], Memory: st[1], Network: st[2], Disk: st[3], PIDs: st[4]})
	}
	for _, f := range rows(parts[2], 3) {
		s.Images = append(s.Images, Image{f[0], f[1], f[2]})
	}
	for _, f := range rows(parts[3], 2) {
		s.Volumes = append(s.Volumes, Volume{f[0], f[1]})
	}
	return s
}

func rows(section string, n int) [][]string {
	var out [][]string
	for _, line := range strings.Split(section, "\n") {
		if f := strings.Split(strings.TrimSpace(line), "|"); len(f) == n {
			out = append(out, f)
		}
	}
	return out
}

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// ValidName accepts what Docker accepts for container names and ids; it is also what keeps the name
// safe to put in a shell command without quoting.
func ValidName(n string) bool { return nameRe.MatchString(n) }

var actions = map[string]bool{"start": true, "stop": true, "restart": true, "kill": true}

// ActionCommand builds `docker start|stop|restart|kill <name>`. The command policy then decides: start is
// a write, stop and restart are root, kill is destructive.
func ActionCommand(action, name string) (string, error) {
	if !actions[action] {
		return "", fmt.Errorf("action must be start, stop, restart or kill")
	}
	if !ValidName(name) {
		return "", fmt.Errorf("invalid container name")
	}
	return "docker " + action + " " + name, nil
}

var commandRe = regexp.MustCompile(`^docker (?:(start|stop|restart|kill)|logs --timestamps --tail ([0-9]{1,4})) ([a-zA-Z0-9][a-zA-Z0-9_.-]{0,127})$`)

// ParseCommand recognises the commands built by ActionCommand and LogsCommand (tail is 0 for an action), so that the
// agent of the host can do them in place of a shell. Policy, approvals and logs keep working on the command.
func ParseCommand(cmd string) (action, name string, tail int, ok bool) {
	m := commandRe.FindStringSubmatch(cmd)
	if m == nil {
		return "", "", 0, false
	}
	if m[1] == "" {
		tail, _ = strconv.Atoi(m[2])
		return "logs", m[3], tail, true
	}
	return m[1], m[3], 0, true
}

// ValidAction tells whether an action is one of start, stop, restart and kill.
func ValidAction(a string) bool { return actions[a] }

// LogsCommand builds a read-only `docker logs`; tail is clamped to 1-1000 (default 200).
func LogsCommand(name string, tail int) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("invalid container name")
	}
	if tail <= 0 {
		tail = 200
	}
	return fmt.Sprintf("docker logs --timestamps --tail %d %s", min(tail, 1000), name), nil
}
