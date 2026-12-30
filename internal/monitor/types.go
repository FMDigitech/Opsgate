// Package monitor implements the server side of the push agent, SNMPv1/v2c polling, optional node_exporter
// scraping, HTTP/TCP service checks, time-series history and threshold alerts (email & webhook).
package monitor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/inventory"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrNameTaken = errors.New("name already in use")
	ErrInvalid   = errors.New("invalid input")
)

const (
	KindSNMP         = "snmp"
	KindNodeExporter = "node_exporter"
	KindAgent        = "agent" // the host sends its own data, see agent.go

	CheckHTTP = "http"
	CheckTCP  = "tcp"

	ChannelWebhook  = "webhook"
	ChannelEmail    = "email"
	ChannelSlack    = "slack"
	ChannelDiscord  = "discord"
	ChannelTelegram = "telegram"
	ChannelNtfy     = "ntfy"

	EventAlert           = "alert"
	EventBackupFailed    = "backup_failed"
	EventApprovalPending = "approval_pending"

	MetricCPU         = "cpu_pct"
	MetricMem         = "mem_pct"
	MetricDisk        = "disk_pct"
	MetricLoad1       = "load1"
	MetricNetRx       = "net_rx_bps"
	MetricNetTx       = "net_tx_bps"
	MetricTargetDown  = "target_down"
	MetricServiceDown = "service_down"
)

// --- Monitor targets ---

type Target struct {
	ID              int64           `json:"id"`
	Name            string          `json:"name"`
	Kind            string          `json:"kind"`
	Enabled         bool            `json:"enabled"`
	HostID          *int64          `json:"host_id"`
	HostName        string          `json:"host_name,omitempty"`
	Address         string          `json:"address"`
	Port            int             `json:"port"`
	Config          json.RawMessage `json:"config"`
	SecretSet       bool            `json:"secret_set"`
	IntervalSec     int             `json:"interval_sec"`
	LastCollectedAt *time.Time      `json:"last_collected_at"`
	LastStatus      string          `json:"last_status"`
	LastError       string          `json:"last_error,omitempty"`
	LastSnapshot    *Snapshot       `json:"last_snapshot,omitempty"`
	Services        map[string]int  `json:"services"`     // monitored services by state
	Discovery       map[string]int  `json:"discovery"`    // services to review: new, vanished
	AgentUpdate     bool            `json:"agent_update"` // asked for and not done yet
	AgentUpdateErr  string          `json:"agent_update_error,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

type TargetInput struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Enabled     *bool           `json:"enabled"`
	HostID      *int64          `json:"host_id"`
	Address     string          `json:"address"`
	Port        int             `json:"port"`
	Config      json.RawMessage `json:"config"`
	Secret      string          `json:"secret"`
	ClearSecret bool            `json:"clear_secret"`
	IntervalSec int             `json:"interval_sec"`
}

type SNMPTargetConfig struct {
	Version    string `json:"version,omitempty"` // "2c" (default) or "1"
	DiskMount  string `json:"disk_mount,omitempty"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

type NodeExporterConfig struct {
	URL         string `json:"url"`
	InsecureTLS bool   `json:"insecure_tls,omitempty"`
	AuthUser    string `json:"auth_user,omitempty"`
	DiskPath    string `json:"disk_path,omitempty"`
	TimeoutSec  int    `json:"timeout_sec,omitempty"`
}

// --- Snapshots & metric samples ---

type FilesystemMetric struct {
	Mount      string   `json:"mount"`
	UsedBytes  int64    `json:"used_bytes"`
	TotalBytes int64    `json:"total_bytes"`
	Pct        float64  `json:"pct"`
	InodePct   *float64 `json:"inode_pct,omitempty"`
}

type InterfaceMetric struct {
	Name  string   `json:"name"`
	Up    bool     `json:"up"`
	RxBps *float64 `json:"rx_bps,omitempty"`
	TxBps *float64 `json:"tx_bps,omitempty"`
}

type DiskIOMetric struct {
	Name     string   `json:"name"`
	ReadBps  *float64 `json:"read_bps,omitempty"`
	WriteBps *float64 `json:"write_bps,omitempty"`
	BusyPct  *float64 `json:"busy_pct,omitempty"`
}

type SystemdUnit struct {
	Name        string `json:"name"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description,omitempty"`
}

type ListeningPort struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Process string `json:"process,omitempty"`
}

type Container struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Status string `json:"status"`
}

// Raid is a Linux software array or a ZFS pool, with the state of a service.
type Raid struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Summary string `json:"summary"`
}

type DiskHealth struct {
	Name   string   `json:"name"`
	Health string   `json:"health"` // passed, failed, standby
	TempC  *float64 `json:"temp_c,omitempty"`
	Model  string   `json:"model,omitempty"`
}

type DatabaseStatus struct {
	Name     string `json:"name"`
	Engine   string `json:"engine"`
	Up       bool   `json:"up"`
	Text     string `json:"text"` // the version, or what went wrong
	Conns    int64  `json:"conns"`
	MaxConns int64  `json:"max_conns"`
	Lag      string `json:"lag,omitempty"` // of a replica: seconds, "stopped" or "denied"
}

type RawCounters struct {
	CPUTotal   uint64 `json:"cpu_total,omitempty"`
	CPUIdle    uint64 `json:"cpu_idle,omitempty"`
	NetRxBytes uint64 `json:"net_rx_bytes,omitempty"`
	NetTxBytes uint64 `json:"net_tx_bytes,omitempty"`
	Net32Bit   bool   `json:"net_32bit,omitempty"`

	Ifaces map[string][2]uint64 `json:"ifaces,omitempty"` // bytes received, sent
	Disks  map[string][3]uint64 `json:"disks,omitempty"`  // bytes read, written, ms busy
}

type Snapshot struct {
	CollectedAt    time.Time          `json:"collected_at"`
	Reachable      bool               `json:"reachable"`
	SysName        string             `json:"sys_name,omitempty"`
	SysDescr       string             `json:"sys_descr,omitempty"`
	CPUPct         *float64           `json:"cpu_pct,omitempty"`
	MemPct         *float64           `json:"mem_pct,omitempty"`
	MemUsedBytes   *int64             `json:"mem_used_bytes,omitempty"`
	MemTotalBytes  *int64             `json:"mem_total_bytes,omitempty"`
	DiskPct        *float64           `json:"disk_pct,omitempty"`
	DiskUsedBytes  *int64             `json:"disk_used_bytes,omitempty"`
	DiskTotalBytes *int64             `json:"disk_total_bytes,omitempty"`
	Load1          *float64           `json:"load1,omitempty"`
	NetRxBps       *float64           `json:"net_rx_bps,omitempty"`
	NetTxBps       *float64           `json:"net_tx_bps,omitempty"`
	UptimeSec      *int64             `json:"uptime_sec,omitempty"`
	NumCPU         int                `json:"num_cpu,omitempty"`
	SwapPct        *float64           `json:"swap_pct,omitempty"`
	AgentVersion   string             `json:"agent_version,omitempty"`
	Modules        []string           `json:"modules,omitzero"` // of the agent, in this report
	Filesystems    []FilesystemMetric `json:"filesystems,omitempty"`
	Interfaces     []InterfaceMetric  `json:"interfaces,omitempty"`
	DiskIO         []DiskIOMetric     `json:"disk_io,omitempty"`
	SystemdUnits   []SystemdUnit      `json:"systemd_units,omitempty"`
	ListeningPorts []ListeningPort    `json:"listening_ports,omitempty"`
	Containers     []Container        `json:"containers,omitempty"`
	Raids          []Raid             `json:"raids,omitempty"`
	DiskHealth     []DiskHealth       `json:"disk_health,omitempty"`
	Databases      []DatabaseStatus   `json:"databases,omitempty"`
	RawCounters    RawCounters        `json:"raw_counters,omitempty"`
}

type Sample struct {
	ID             int64       `json:"id"`
	TargetID       int64       `json:"target_id"`
	CollectedAt    time.Time   `json:"collected_at"`
	Reachable      bool        `json:"reachable"`
	CPUPct         *float64    `json:"cpu_pct,omitempty"`
	MemPct         *float64    `json:"mem_pct,omitempty"`
	MemUsedBytes   *int64      `json:"mem_used_bytes,omitempty"`
	MemTotalBytes  *int64      `json:"mem_total_bytes,omitempty"`
	DiskPct        *float64    `json:"disk_pct,omitempty"`
	DiskUsedBytes  *int64      `json:"disk_used_bytes,omitempty"`
	DiskTotalBytes *int64      `json:"disk_total_bytes,omitempty"`
	Load1          *float64    `json:"load1,omitempty"`
	NetRxBps       *float64    `json:"net_rx_bps,omitempty"`
	NetTxBps       *float64    `json:"net_tx_bps,omitempty"`
	UptimeSec      *int64      `json:"uptime_sec,omitempty"`
	RawCounters    RawCounters `json:"-"`
}

// --- Service checks ---

type ServiceCheck struct {
	ID            int64           `json:"id"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	Enabled       bool            `json:"enabled"`
	HostID        *int64          `json:"host_id"`
	HostName      string          `json:"host_name,omitempty"`
	TargetID      *int64          `json:"target_id"`
	TargetName    string          `json:"target_name,omitempty"`
	Config        json.RawMessage `json:"config"`
	IntervalSec   int             `json:"interval_sec"`
	LastCheckedAt *time.Time      `json:"last_checked_at"`
	LastStatus    string          `json:"last_status"`
	LastLatencyMs int             `json:"last_latency_ms"`
	LastMessage   string          `json:"last_message,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
}

type ServiceCheckInput struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Enabled     *bool           `json:"enabled"`
	HostID      *int64          `json:"host_id"`
	TargetID    *int64          `json:"target_id"`
	Config      json.RawMessage `json:"config"`
	IntervalSec int             `json:"interval_sec"`
}

type HTTPCheckConfig struct {
	URL          string `json:"url"`
	Method       string `json:"method,omitempty"`        // GET or HEAD
	ExpectStatus int    `json:"expect_status,omitempty"` // default 200
	Contains     string `json:"contains,omitempty"`
	TimeoutSec   int    `json:"timeout_sec,omitempty"`
	InsecureTLS  bool   `json:"insecure_tls,omitempty"`
}

type TCPCheckConfig struct {
	Address    string `json:"address"`
	Port       int    `json:"port"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

// --- Alert channels, rules & events ---

type AlertChannel struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Enabled   bool            `json:"enabled"`
	Events    []string        `json:"events"`
	Config    json.RawMessage `json:"config"`
	SecretSet bool            `json:"secret_set"`
	CreatedAt time.Time       `json:"created_at"`
}

type AlertChannelInput struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Enabled     *bool           `json:"enabled"`
	Events      []string        `json:"events"`
	Config      json.RawMessage `json:"config"`
	Secret      string          `json:"secret"`
	ClearSecret bool            `json:"clear_secret"`
}

type WebhookChannelConfig struct {
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers,omitempty"`
	TimeoutSec int               `json:"timeout_sec,omitempty"`
}

type SlackChannelConfig struct {
	URL        string `json:"url"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

type DiscordChannelConfig struct {
	URL        string `json:"url"`
	RoleID     string `json:"role_id,omitempty"` // tagged when an alert is critical
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

type TelegramChannelConfig struct {
	ChatID     string `json:"chat_id"`
	BaseURL    string `json:"base_url,omitempty"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

type NtfyChannelConfig struct {
	URL        string `json:"url"`
	Priority   string `json:"priority,omitempty"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

type EmailChannelConfig struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Username string   `json:"username,omitempty"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	TLSMode  string   `json:"tls_mode,omitempty"` // starttls (default), tls, none
}

type AlertRule struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Enabled        bool       `json:"enabled"`
	TargetID       *int64     `json:"target_id"`
	TargetName     string     `json:"target_name,omitempty"`
	CheckID        *int64     `json:"check_id"`
	CheckName      string     `json:"check_name,omitempty"`
	Metric         string     `json:"metric"`
	Operator       string     `json:"operator"`
	Threshold      float64    `json:"threshold"`
	Consecutive    int        `json:"consecutive"`
	CooldownSec    int        `json:"cooldown_sec"`
	Severity       string     `json:"severity"`
	ChannelIDs     []int64    `json:"channel_ids"`
	State          string     `json:"state"` // firing if it is for any host or check
	Firing         []Firing   `json:"firing"`
	LastFiredAt    *time.Time `json:"last_fired_at"`
	LastResolvedAt *time.Time `json:"last_resolved_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

// Firing is one host or check for which a rule is firing.
type Firing struct {
	TargetID *int64    `json:"target_id"`
	CheckID  *int64    `json:"check_id"`
	Name     string    `json:"name"`
	Since    time.Time `json:"since"`
}

// RuleState is where a rule stands for one host or one check.
type RuleState struct {
	Firing      bool
	BreachCount int
	LastFiredAt *time.Time
}

type AlertRuleInput struct {
	Name        string  `json:"name"`
	Enabled     *bool   `json:"enabled"`
	TargetID    *int64  `json:"target_id"`
	CheckID     *int64  `json:"check_id"`
	Metric      string  `json:"metric"`
	Operator    string  `json:"operator"`
	Threshold   float64 `json:"threshold"`
	Consecutive int     `json:"consecutive"`
	CooldownSec int     `json:"cooldown_sec"`
	Severity    string  `json:"severity"`
	ChannelIDs  []int64 `json:"channel_ids"`
}

type DeliveryResult struct {
	ChannelID   int64  `json:"channel_id"`
	ChannelName string `json:"channel_name"`
	Kind        string `json:"kind"`
	OK          bool   `json:"ok"`
	Error       string `json:"error,omitempty"`
}

type AlertEvent struct {
	ID         int64            `json:"id"`
	RuleID     *int64           `json:"rule_id"`
	RuleName   string           `json:"rule_name"`
	TargetID   *int64           `json:"target_id"`
	TargetName string           `json:"target_name,omitempty"`
	CheckID    *int64           `json:"check_id"`
	CheckName  string           `json:"check_name,omitempty"`
	Metric     string           `json:"metric"`
	Severity   string           `json:"severity"`
	Status     string           `json:"status"`
	Value      *float64         `json:"value,omitempty"`
	Threshold  *float64         `json:"threshold,omitempty"`
	Message    string           `json:"message"`
	Deliveries []DeliveryResult `json:"deliveries"`
	CreatedAt  time.Time        `json:"created_at"`
}

// --- Validation ---

var (
	reEmail     = regexp.MustCompile(`^[^\s@<>()]+@[^\s@<>()]+\.[^\s@<>()]+$`)
	reDiscordID = regexp.MustCompile(`^[0-9]{17,20}$`)
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

func validHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, invalid("url must be a valid http:// or https:// URL")
	}
	return u, nil
}

// ValidateTarget validates and normalizes a monitor target input.
func ValidateTarget(in *TargetInput, isUpdate bool) (cfgJSON []byte, enabled bool, err error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Address = strings.TrimSpace(in.Address)
	if in.Name == "" || len(in.Name) > 100 {
		return nil, false, invalid("name must be 1-100 characters")
	}
	enabled = true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.IntervalSec == 0 {
		in.IntervalSec = 60
	}
	if in.IntervalSec < 15 || in.IntervalSec > 3600 {
		return nil, false, invalid("interval_sec must be 15-3600")
	}
	rawCfg := in.Config
	if len(rawCfg) == 0 {
		rawCfg = json.RawMessage("{}")
	}

	switch in.Kind {
	case KindSNMP:
		if !inventory.ValidAddress(in.Address) {
			return nil, false, invalid("snmp target requires a valid hostname or IP address")
		}
		if in.Port == 0 {
			in.Port = 161
		}
		if in.Port < 1 || in.Port > 65535 {
			return nil, false, invalid("snmp port must be 1-65535")
		}
		var c SNMPTargetConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid snmp config")
		}
		if c.Version == "" {
			c.Version = "2c"
		}
		if c.Version != "2c" && c.Version != "1" {
			return nil, false, invalid("snmp version must be 2c or 1")
		}
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 5
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("snmp timeout_sec must be 1-30")
		}
		c.DiskMount = strings.TrimSpace(c.DiskMount)
		if !isUpdate && strings.TrimSpace(in.Secret) == "" {
			return nil, false, invalid("snmp target requires a community string")
		}
		cfgJSON, _ = json.Marshal(c)

	case KindNodeExporter:
		var c NodeExporterConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid node_exporter config")
		}
		u, err := validHTTPURL(c.URL)
		if err != nil {
			return nil, false, err
		}
		c.URL = u.String()
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 10
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("node_exporter timeout_sec must be 1-30")
		}
		c.AuthUser = strings.TrimSpace(c.AuthUser)
		c.DiskPath = strings.TrimSpace(c.DiskPath)
		in.Address = u.Hostname()
		in.Port = 0
		cfgJSON, _ = json.Marshal(c)

	case KindAgent:
		var c AgentConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid agent config")
		}
		c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
		if _, err := validHTTPURL(c.URL); err != nil {
			return nil, false, err
		}
		if !reAgentURL.MatchString(c.URL) {
			return nil, false, invalid("the OpsGate address can only have a host, a port and a plain path")
		}
		in.Address, in.Port = "", 0
		in.Secret, in.ClearSecret = "", false // the token is made by the server
		if c.Modules == nil {
			c.Modules = agentapi.Modules
		}
		for _, m := range c.Modules {
			if !slices.Contains(agentapi.Modules, m) {
				return nil, false, invalid("unknown agent module %q", clip(m, 40))
			}
		}
		cfgJSON, _ = json.Marshal(c)

	default:
		return nil, false, invalid("kind must be agent, snmp or node_exporter")
	}
	return cfgJSON, enabled, nil
}

// ValidateServiceCheck validates and normalizes a service check input.
func ValidateServiceCheck(in *ServiceCheckInput) (cfgJSON []byte, enabled bool, err error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return nil, false, invalid("name must be 1-100 characters")
	}
	enabled = true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.IntervalSec == 0 {
		in.IntervalSec = 60
	}
	if in.IntervalSec < 15 || in.IntervalSec > 3600 {
		return nil, false, invalid("interval_sec must be 15-3600")
	}
	rawCfg := in.Config
	if len(rawCfg) == 0 {
		rawCfg = json.RawMessage("{}")
	}

	switch in.Kind {
	case CheckHTTP:
		var c HTTPCheckConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid http check config")
		}
		u, err := validHTTPURL(c.URL)
		if err != nil {
			return nil, false, err
		}
		c.URL = u.String()
		c.Method = strings.ToUpper(strings.TrimSpace(c.Method))
		if c.Method == "" {
			c.Method = "GET"
		}
		if c.Method != "GET" && c.Method != "HEAD" {
			return nil, false, invalid("http method must be GET or HEAD")
		}
		if c.ExpectStatus == 0 {
			c.ExpectStatus = 200
		}
		if c.ExpectStatus < 100 || c.ExpectStatus > 599 {
			return nil, false, invalid("expect_status must be 100-599")
		}
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 10
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("timeout_sec must be 1-30")
		}
		if len(c.Contains) > 256 {
			return nil, false, invalid("contains max 256 chars")
		}
		cfgJSON, _ = json.Marshal(c)

	case CheckTCP:
		var c TCPCheckConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid tcp check config")
		}
		c.Address = strings.TrimSpace(c.Address)
		if !inventory.ValidAddress(c.Address) {
			return nil, false, invalid("tcp address must be a valid hostname or IP")
		}
		if c.Port < 1 || c.Port > 65535 {
			return nil, false, invalid("tcp port must be 1-65535")
		}
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 5
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("timeout_sec must be 1-30")
		}
		cfgJSON, _ = json.Marshal(c)

	default:
		return nil, false, invalid("kind must be http or tcp")
	}
	return cfgJSON, enabled, nil
}

// ValidateChannel validates and normalizes an alert notification channel.
func ValidateChannel(in *AlertChannelInput) (cfgJSON []byte, enabled bool, err error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return nil, false, invalid("name must be 1-100 characters")
	}
	enabled = true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if len(in.Events) == 0 {
		in.Events = []string{EventAlert}
	} else {
		seen := map[string]bool{}
		clean := make([]string, 0, len(in.Events))
		for _, ev := range in.Events {
			switch ev {
			case EventAlert, EventBackupFailed, EventApprovalPending:
				if !seen[ev] {
					seen[ev] = true
					clean = append(clean, ev)
				}
			default:
				return nil, false, invalid("unsupported channel event: %s", ev)
			}
		}
		in.Events = clean
	}
	rawCfg := in.Config
	if len(rawCfg) == 0 {
		rawCfg = json.RawMessage("{}")
	}

	switch in.Kind {
	case ChannelWebhook:
		var c WebhookChannelConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid webhook config")
		}
		u, err := validHTTPURL(c.URL)
		if err != nil {
			return nil, false, err
		}
		c.URL = u.String()
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 10
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("webhook timeout_sec must be 1-30")
		}
		if len(c.Headers) > 10 {
			return nil, false, invalid("too many custom headers (max 10)")
		}
		for k, v := range c.Headers {
			if strings.ContainsAny(k+v, "\r\n") || strings.TrimSpace(k) == "" {
				return nil, false, invalid("invalid webhook header")
			}
		}
		cfgJSON, _ = json.Marshal(c)

	case ChannelEmail:
		var c EmailChannelConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid email config")
		}
		c.Host = strings.TrimSpace(c.Host)
		if !inventory.ValidAddress(c.Host) {
			return nil, false, invalid("smtp host must be a valid hostname or IP")
		}
		if c.Port == 0 {
			c.Port = 587
		}
		if c.Port < 1 || c.Port > 65535 {
			return nil, false, invalid("smtp port must be 1-65535")
		}
		c.From = strings.TrimSpace(c.From)
		if !reEmail.MatchString(c.From) {
			return nil, false, invalid("invalid from email address")
		}
		if len(c.To) == 0 || len(c.To) > 20 {
			return nil, false, invalid("email requires 1-20 recipients")
		}
		cleanTo := make([]string, 0, len(c.To))
		for _, addr := range c.To {
			addr = strings.TrimSpace(addr)
			if !reEmail.MatchString(addr) {
				return nil, false, invalid("invalid recipient email: %s", addr)
			}
			cleanTo = append(cleanTo, addr)
		}
		c.To = cleanTo
		if c.TLSMode == "" {
			c.TLSMode = "starttls"
		}
		if c.TLSMode != "starttls" && c.TLSMode != "tls" && c.TLSMode != "none" {
			return nil, false, invalid("tls_mode must be starttls, tls or none")
		}
		c.Username = strings.TrimSpace(c.Username)
		cfgJSON, _ = json.Marshal(c)

	case ChannelSlack:
		var c SlackChannelConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid slack config")
		}
		u, err := validHTTPURL(c.URL)
		if err != nil {
			return nil, false, err
		}
		c.URL = u.String()
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 10
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("slack timeout_sec must be 1-30")
		}
		cfgJSON, _ = json.Marshal(c)

	case ChannelDiscord:
		var c DiscordChannelConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid discord config")
		}
		u, err := validHTTPURL(c.URL)
		if err != nil {
			return nil, false, err
		}
		c.URL = u.String()
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 10
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("discord timeout_sec must be 1-30")
		}
		// Discord copies a role as <@&123>.
		c.RoleID = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(c.RoleID), "<@&"), ">")
		if c.RoleID != "" && !reDiscordID.MatchString(c.RoleID) {
			return nil, false, invalid("the Discord role ID must be a number of 17-20 digits")
		}
		cfgJSON, _ = json.Marshal(c)

	case ChannelTelegram:
		var c TelegramChannelConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid telegram config")
		}
		c.ChatID = strings.TrimSpace(c.ChatID)
		if c.ChatID == "" || len(c.ChatID) > 64 || strings.ContainsAny(c.ChatID, " \t\r\n") {
			return nil, false, invalid("telegram chat_id is required")
		}
		if c.BaseURL != "" {
			u, err := validHTTPURL(c.BaseURL)
			if err != nil {
				return nil, false, err
			}
			c.BaseURL = strings.TrimRight(u.String(), "/")
		}
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 10
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("telegram timeout_sec must be 1-30")
		}
		cfgJSON, _ = json.Marshal(c)

	case ChannelNtfy:
		var c NtfyChannelConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, false, invalid("invalid ntfy config")
		}
		u, err := validHTTPURL(c.URL)
		if err != nil {
			return nil, false, err
		}
		c.URL = u.String()
		if c.Priority != "" {
			switch c.Priority {
			case "min", "low", "default", "high", "urgent":
			default:
				return nil, false, invalid("ntfy priority must be min, low, default, high or urgent")
			}
		}
		if c.TimeoutSec == 0 {
			c.TimeoutSec = 10
		}
		if c.TimeoutSec < 1 || c.TimeoutSec > 30 {
			return nil, false, invalid("ntfy timeout_sec must be 1-30")
		}
		cfgJSON, _ = json.Marshal(c)

	default:
		return nil, false, invalid("kind must be webhook, email, slack, discord, telegram or ntfy")
	}
	return cfgJSON, enabled, nil
}

// ValidateRule validates and normalizes an alert rule.
func ValidateRule(in *AlertRuleInput) (enabled bool, err error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return false, invalid("name must be 1-100 characters")
	}
	enabled = true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	switch in.Metric {
	case MetricCPU, MetricMem, MetricDisk, MetricLoad1, MetricNetRx, MetricNetTx, MetricTargetDown:
		if in.CheckID != nil {
			return false, invalid("metric %s cannot reference a service check", in.Metric)
		}
	case MetricServiceDown:
		if in.TargetID != nil {
			return false, invalid("service_down rule cannot reference a monitor target")
		}
	default:
		return false, invalid("unsupported metric")
	}
	if in.Operator == "" {
		in.Operator = "gt"
	}
	switch in.Operator {
	case "gt", "gte", "lt", "lte", "eq":
	default:
		return false, invalid("operator must be gt, gte, lt, lte or eq")
	}
	if in.Consecutive == 0 {
		in.Consecutive = 1
	}
	if in.Consecutive < 1 || in.Consecutive > 20 {
		return false, invalid("consecutive must be 1-20")
	}
	if in.CooldownSec < 0 || in.CooldownSec > 86400 {
		return false, invalid("cooldown_sec must be 0-86400")
	}
	if in.Severity == "" {
		in.Severity = "warning"
	}
	if in.Severity != "info" && in.Severity != "warning" && in.Severity != "critical" {
		return false, invalid("severity must be info, warning or critical")
	}
	if in.ChannelIDs == nil {
		in.ChannelIDs = []int64{}
	}
	return enabled, nil
}

// ParseTimeframe maps a timeframe string to a lookback duration.
func ParseTimeframe(tf string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(tf)) {
	case "6h":
		return 6 * time.Hour
	case "24h", "day", "1d":
		return 24 * time.Hour
	case "7d", "week", "1w":
		return 7 * 24 * time.Hour
	case "30d", "month", "1m":
		return 30 * 24 * time.Hour
	default:
		return time.Hour
	}
}
