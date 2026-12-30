package pve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/coder/websocket"
)

// Console is a VNC session opened on Proxmox for one guest. Ticket doubles as the VNC password (noVNC types it),
// which is how Proxmox's own web UI works. It is valid for a few seconds and for one connection only,
// so it can be handed to the browser of the administrator who asked for it.
type Console struct {
	cfg    *Config
	path   string // /nodes/<node>/<kind>/<id>
	Port   int
	Ticket string
}

// OpenConsole asks Proxmox for a VNC proxy on the guest. node and kind come from the cluster overview, not from the caller.
func (c *Config) OpenConsole(ctx context.Context, g Guest) (*Console, error) {
	if c.OpsToken == "" {
		return nil, errors.New("no operations token configured for this server")
	}
	if g.Template || g.Status != "running" {
		return nil, errors.New("the console needs a running guest")
	}
	path := fmt.Sprintf("/nodes/%s/%s/%d", url.PathEscape(g.Node), g.Kind, g.VMID)
	var out struct {
		Port   json.Number `json:"port"`
		Ticket string      `json:"ticket"`
	}
	if err := c.do(ctx, "POST", path+"/vncproxy", c.OpsToken, url.Values{"websocket": {"1"}}, &out); err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(out.Port.String())
	if err != nil || port <= 0 || out.Ticket == "" {
		return nil, errors.New("unexpected answer from Proxmox for the console")
	}
	return &Console{cfg: c, path: path, Port: port, Ticket: out.Ticket}, nil
}

// Dial connects to the VNC websocket. The TLS check is the same fingerprint pin as every other call to this server.
func (k *Console) Dial(ctx context.Context) (*websocket.Conn, error) {
	u := "wss" + strings.TrimPrefix(k.cfg.URL, "https") + "/api2/json" + k.path +
		"/vncwebsocket?port=" + strconv.Itoa(k.Port) + "&vncticket=" + url.QueryEscape(k.Ticket)
	hc := k.cfg.client()
	hc.Timeout = 0 // the session lasts as long as the person uses it
	conn, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{
		HTTPClient:   hc,
		HTTPHeader:   http.Header{"Authorization": {"PVEAPIToken=" + k.cfg.OpsToken}},
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		hc.CloseIdleConnections()
		// Never return *url.Error verbatim because its URL includes vncticket=.
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			return nil, fmt.Errorf("console websocket dial failed: %w", ue.Err)
		}
		return nil, errors.New("console websocket dial failed")
	}
	conn.SetReadLimit(32 << 20) // a framebuffer update of a large screen
	return conn, nil
}
