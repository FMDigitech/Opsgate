// Package pve talks to the Proxmox VE API with API tokens (no agent, no root password).
// The TLS certificate is pinned by SHA-256 fingerprint: Proxmox is normally self-signed.
package pve

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var ErrInvalid = errors.New("invalid Proxmox settings")

const maxGuests = 2000

var reToken = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+![A-Za-z0-9._-]+=[A-Za-z0-9-]{8,}$`)

// Config is what is needed to reach one Proxmox VE server.
type Config struct {
	URL          string // https://host:8006
	Fingerprint  string // lowercase hex SHA-256 of the certificate
	MonitorToken string // read-only token, "user@realm!id=secret"
	OpsToken     string // optional token for actions
	SSHHostKey   string // pinned SSH host key fingerprint from onboarding (for permission refresh)
}

// NormalizeURL accepts "host", "host:8006" or "https://host:8006/anything" and returns https://host:port.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("%w: URL must be https://host[:port]", ErrInvalid)
	}
	port := u.Port()
	if port == "" {
		port = "8006"
	} else if n, perr := strconv.Atoi(port); perr != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%w: invalid port", ErrInvalid)
	}
	return "https://" + net.JoinHostPort(u.Hostname(), port), nil
}

func ValidToken(t string) error {
	if !reToken.MatchString(t) {
		return fmt.Errorf("%w: token must look like user@realm!tokenid=secret", ErrInvalid)
	}
	return nil
}

// NormalizeFingerprint accepts the colon-separated form Proxmox shows.
func NormalizeFingerprint(f string) (string, error) {
	f = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(f), ":", ""))
	if b, err := hex.DecodeString(f); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("%w: fingerprint must be a SHA-256 value", ErrInvalid)
	}
	return f, nil
}

// Probe returns the fingerprint of the certificate the server presents (trust on first use).
func Probe(ctx context.Context, baseURL string) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}} // the caller pins the fingerprint it gets here
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", errors.New("no certificate presented")
	}
	sum := sha256.Sum256(certs[0].Raw)
	return hex.EncodeToString(sum[:]), nil
}

func (c *Config) client() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, // chain validation replaced by the fingerprint check below
				VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
					sum := sha256.Sum256(raw[0])
					if hex.EncodeToString(sum[:]) != c.Fingerprint {
						return errors.New("certificate fingerprint changed: remove and add the server again if you replaced its certificate")
					}
					return nil
				},
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Config) do(ctx context.Context, method, path, token string, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+"/api2/json"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "PVEAPIToken="+token)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	cl := c.client()
	defer cl.CloseIdleConnections()
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("Proxmox answered %d: %s", resp.StatusCode, firstLine(string(b)))
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return errors.New("unexpected answer from Proxmox")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Check verifies the tokens before they are saved: monitoring must read the cluster, the operations token must authenticate.
func (c *Config) Check(ctx context.Context) error {
	if _, err := c.Overview(ctx); err != nil {
		return err
	}
	if c.OpsToken != "" {
		if err := c.do(ctx, "GET", "/version", c.OpsToken, nil, nil); err != nil {
			return fmt.Errorf("operations token: %w", err)
		}
	}
	return nil
}

type Node struct {
	Name   string  `json:"name"`
	Status string  `json:"status"`
	CPU    float64 `json:"cpu"`
	MaxCPU int     `json:"maxcpu"`
	Mem    int64   `json:"mem"`
	MaxMem int64   `json:"maxmem"`
	Uptime int64   `json:"uptime"`
}

// Guest is a QEMU VM or an LXC container.
type Guest struct {
	Kind     string  `json:"kind"` // qemu | lxc
	VMID     int     `json:"vmid"`
	Name     string  `json:"name"`
	Node     string  `json:"node"`
	Status   string  `json:"status"`
	Template bool    `json:"template"`
	CPU      float64 `json:"cpu"`
	MaxCPU   int     `json:"maxcpu"`
	Mem      int64   `json:"mem"`
	MaxMem   int64   `json:"maxmem"`
	Disk     int64   `json:"disk"`
	MaxDisk  int64   `json:"maxdisk"`
	NetIn    int64   `json:"netin"`
	NetOut   int64   `json:"netout"`
	Uptime   int64   `json:"uptime"`
}

type Storage struct {
	Name    string   `json:"name"`
	Node    string   `json:"node"`
	Status  string   `json:"status"`
	Type    string   `json:"type"`    // lvmthin, dir, nfs, zfspool...
	Shared  bool     `json:"shared"`  // the same storage is visible from every node
	Content []string `json:"content"` // iso, vztmpl, images, rootdir, backup...
	Disk    int64    `json:"disk"`
	MaxDisk int64    `json:"maxdisk"`
}

type Overview struct {
	Nodes     []Node    `json:"nodes"`
	Guests    []Guest   `json:"guests"`
	Storage   []Storage `json:"storage"`
	Pools     []string  `json:"pools"` // resource pools, for the "Resource pool" choice of a new guest
	Truncated bool      `json:"truncated,omitempty"`
}

// Overview reads the whole cluster with one call, using the monitoring token.
func (c *Config) Overview(ctx context.Context) (*Overview, error) {
	var rows []struct {
		Type       string  `json:"type"`
		Node       string  `json:"node"`
		Name       string  `json:"name"`
		Storage    string  `json:"storage"`
		VMID       int     `json:"vmid"`
		Status     string  `json:"status"`
		Template   int     `json:"template"`
		CPU        float64 `json:"cpu"`
		MaxCPU     int     `json:"maxcpu"`
		Mem        int64   `json:"mem"`
		MaxMem     int64   `json:"maxmem"`
		Disk       int64   `json:"disk"`
		MaxDisk    int64   `json:"maxdisk"`
		NetIn      int64   `json:"netin"`
		NetOut     int64   `json:"netout"`
		Uptime     int64   `json:"uptime"`
		Content    string  `json:"content"`
		PluginType string  `json:"plugintype"`
		Shared     int     `json:"shared"`
		Pool       string  `json:"pool"` // type "pool": its name; on a guest, the pool it belongs to
	}
	if err := c.do(ctx, "GET", "/cluster/resources", c.MonitorToken, nil, &rows); err != nil {
		return nil, err
	}
	ov := &Overview{Nodes: []Node{}, Guests: []Guest{}, Storage: []Storage{}, Pools: []string{}}
	for _, r := range rows {
		switch r.Type {
		case "pool":
			ov.Pools = append(ov.Pools, r.Pool)
		case "node":
			ov.Nodes = append(ov.Nodes, Node{r.Node, r.Status, r.CPU, r.MaxCPU, r.Mem, r.MaxMem, r.Uptime})
		case "qemu", "lxc":
			if len(ov.Guests) >= maxGuests {
				ov.Truncated = true
				continue
			}
			ov.Guests = append(ov.Guests, Guest{r.Type, r.VMID, r.Name, r.Node, r.Status, r.Template == 1, r.CPU, r.MaxCPU, r.Mem, r.MaxMem, r.Disk, r.MaxDisk, r.NetIn, r.NetOut, r.Uptime})
		case "storage":
			ov.Storage = append(ov.Storage, Storage{r.Storage, r.Node, r.Status, r.PluginType, r.Shared == 1, splitContent(r.Content), r.Disk, r.MaxDisk})
		}
	}
	sort.Slice(ov.Guests, func(i, j int) bool { return ov.Guests[i].VMID < ov.Guests[j].VMID })
	return ov, nil
}

func splitContent(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}
