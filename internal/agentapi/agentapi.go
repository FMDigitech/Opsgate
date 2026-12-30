// Package agentapi is what OpsGate and its agent agree on. The agent is a separate program: keep this small.
package agentapi

import "strconv"

// Version goes with every report: a whole number, raised when the agent changes. Hosts are offered higher ones only.
const Version = "4"

// The parts of a report that can be switched on and off from OpsGate; CPU, memory, disks and network are always sent.
const (
	Systemd = "systemd"
	Ports   = "ports"
	Docker  = "docker"
	Raid    = "raid"
	Smart   = "smart"
)

var Modules = []string{Systemd, Ports, Docker, Raid, Smart}

const (
	PostgreSQL = "postgres"
	MySQL      = "mysql" // MariaDB too
)

// Config is what OpsGate tells the agent, at start and in answer to every report. It can only choose among what the
// agent already knows: there is no way to make it run anything else. What it can do with containers is in channel.go.
type Config struct {
	IntervalSec int        `json:"interval_sec"`
	Modules     []string   `json:"modules"`
	Databases   []Database `json:"databases,omitempty"`
	Update      string     `json:"update,omitempty"` // the version to move to, see Verify
}

type Database struct {
	Name     string `json:"name"`
	Engine   string `json:"engine"`
	Host     string `json:"host"` // a path is a Unix socket
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	DBName   string `json:"dbname"`
	TLS      bool   `json:"tls"` // require a valid certificate; otherwise TLS is used when the server has it
}

// Newer tells whether version a comes after b.
func Newer(a, b string) bool {
	x, err := strconv.Atoi(a)
	y, _ := strconv.Atoi(b)
	return err == nil && x > y
}
