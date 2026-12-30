package agentapi

import (
	"net/netip"
	"net/url"
	"regexp"

	"github.com/FMDigitech/opsgate/internal/docker"
)

// The channel is a WebSocket that the agent opens and keeps open, only on hosts where the person who installed it
// allowed the management of containers. OpsGate sends a Request, the agent answers with a Response of the same ID.
// Op is one of the below or a docker action (start, stop, restart, kill): nothing else can be asked.
const (
	OpSnapshot = "snapshot"
	OpLogs     = "logs"
	OpTerminal = "terminal" // the agent opens another WebSocket for it: binary = bytes, text = Resize
)

type Request struct {
	ID        string `json:"id"`
	Op        string `json:"op"`
	Container string `json:"container,omitempty"`
	Quick     bool   `json:"quick,omitempty"` // a snapshot without statistics
	Tail      int    `json:"tail,omitempty"`
	Shell     string `json:"shell,omitempty"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
}

type Response struct {
	ID        string           `json:"id"`
	Snapshot  *docker.Snapshot `json:"snapshot,omitempty"`
	Stdout    string           `json:"stdout,omitempty"`
	Stderr    string           `json:"stderr,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
	Error     string           `json:"error,omitempty"`
}

// Resize is what the terminal of the browser sends too.
type Resize struct {
	Type string `json:"type"` // "resize"
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

var reSafeURL = regexp.MustCompile(`^(https://|http://(localhost|127\.[0-9.]+|\[::1\])([:/]|$))`)

// SafeURL tells whether nobody on the way can read or change what OpsGate and the agent say to each other.
func SafeURL(url string) bool { return reSafeURL.MatchString(url) }

var sharedNet = netip.MustParsePrefix("100.64.0.0/10") // Tailscale and the like

// ContainersURL tells whether containers may be managed through this address: a safe one, or plain http to a private
// IP address, i.e. a local network or a VPN. There the orders and the token can be read by whoever is on that network.
// A name over http is refused: it could lead anywhere.
func ContainersURL(raw string) bool {
	if SafeURL(raw) {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	ip = ip.Unmap()
	return err == nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || sharedNet.Contains(ip))
}
