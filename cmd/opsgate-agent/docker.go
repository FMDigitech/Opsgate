package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/docker"
)

const dockerSocket engine = "/var/run/docker.sock"

// engine is the Docker Engine behind a Unix socket.
type engine string

func (e engine) dial(ctx context.Context) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", string(e))
}

// request returns the answer only if Docker did what it was asked, otherwise the reason it gives.
func (e engine) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return e.dial(ctx) }}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 400 {
		return resp, nil
	}
	defer resp.Body.Close()
	return nil, refusal(resp)
}

func refusal(resp *http.Response) error {
	var why struct{ Message string }
	json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&why)
	return errors.New(cmp.Or(why.Message, "Docker answered "+resp.Status))
}

func (e engine) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := e.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type engineContainer struct {
	ID            string
	Names         []string
	Image         string
	State, Status string
	Labels        map[string]string
	Ports         []struct {
		IP                      string
		PrivatePort, PublicPort int
		Type                    string
	}
}

// snapshot gives what docker ps, stats, images and volume ls say, in the same form.
func (e engine) snapshot(ctx context.Context, quick bool) (*docker.Snapshot, error) {
	var list []engineContainer
	if err := e.call(ctx, http.MethodGet, "/containers/json?all=1", nil, &list); err != nil {
		return nil, err
	}
	out := &docker.Snapshot{Containers: make([]docker.Container, len(list)), Images: []docker.Image{}, Volumes: []docker.Volume{}}
	var wg sync.WaitGroup
	busy := make(chan struct{}, 32) // questions to Docker at the same time
	for i, c := range list {
		row := &out.Containers[i]
		*row = docker.Container{ID: shortID(c.ID), Image: c.Image, State: c.State, Status: c.Status, Stack: c.Labels["com.docker.compose.project"]}
		if len(c.Names) > 0 {
			row.Name = strings.TrimPrefix(c.Names[0], "/")
		}
		var ports []string
		for _, p := range c.Ports {
			text := fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)
			if p.PublicPort != 0 {
				text = net.JoinHostPort(p.IP, strconv.Itoa(p.PublicPort)) + "->" + text
			}
			ports = append(ports, text)
		}
		row.Ports = strings.Join(ports, ", ")
		if c.State == "running" && !quick {
			wg.Go(func() { e.stats(ctx, c.ID, row, busy) })
		}
	}
	var images []struct {
		ID       string
		RepoTags []string
		Size     float64
	}
	var volumes struct{ Volumes []docker.Volume }
	wg.Go(func() { e.call(ctx, http.MethodGet, "/images/json", nil, &images) }) // without them the containers still count
	wg.Go(func() { e.call(ctx, http.MethodGet, "/volumes", nil, &volumes) })
	wg.Wait()
	for _, i := range images {
		if len(i.RepoTags) == 0 {
			i.RepoTags = []string{"<none>:<none>"}
		}
		for _, tag := range i.RepoTags {
			out.Images = append(out.Images, docker.Image{Name: tag, ID: shortID(i.ID), Size: size(i.Size, 1000, "B", "kB", "MB", "GB", "TB")})
		}
	}
	out.Volumes = append(out.Volumes, volumes.Volumes...)
	return out, nil
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(12, len(id))]
}

type engineStats struct {
	CPU struct {
		Usage struct {
			Total uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		System uint64 `json:"system_cpu_usage"`
		Online uint64 `json:"online_cpus"`
	} `json:"cpu_stats"`
	Memory struct {
		Usage, Limit uint64
		Stats        map[string]uint64
	} `json:"memory_stats"`
	Networks map[string]struct {
		Rx uint64 `json:"rx_bytes"`
		Tx uint64 `json:"tx_bytes"`
	}
	Blkio struct {
		Bytes []struct {
			Op    string
			Value uint64
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
	Pids struct{ Current uint64 } `json:"pids_stats"`
}

// stats takes two quick samples: docker stats waits more than a second to give the same. A container that hangs stays
// without its numbers and does not hold up the list.
func (e engine) stats(ctx context.Context, id string, row *docker.Container, busy chan struct{}) {
	sample := func(out *engineStats) error {
		busy <- struct{}{} // not held between the samples: with hundreds of containers the pauses would add up
		defer func() { <-busy }()
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return e.call(ctx, http.MethodGet, "/containers/"+id+"/stats?stream=false&one-shot=true", nil, out)
	}
	var a, b engineStats
	if sample(&a) != nil {
		return
	}
	time.Sleep(300 * time.Millisecond)
	if sample(&b) == nil {
		fillStats(row, a, b)
	}
}

func fillStats(row *docker.Container, a, b engineStats) {
	cpu := 0.0
	if b.CPU.System > a.CPU.System && b.CPU.Usage.Total > a.CPU.Usage.Total {
		cpu = float64(b.CPU.Usage.Total-a.CPU.Usage.Total) / float64(b.CPU.System-a.CPU.System) * float64(max(b.CPU.Online, 1)) * 100
	}
	row.CPU = fmt.Sprintf("%.2f%%", cpu)
	// The cache that the kernel can take back is not counted: cgroup v2 and v1 have it under different names.
	used, cache := b.Memory.Usage, cmp.Or(b.Memory.Stats["inactive_file"], b.Memory.Stats["total_inactive_file"])
	if cache < used {
		used -= cache
	}
	binaryUnits := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	row.Memory = size(float64(used), 1024, binaryUnits...) + " / " + size(float64(b.Memory.Limit), 1024, binaryUnits...)
	var rx, tx, read, write uint64
	for _, n := range b.Networks {
		rx, tx = rx+n.Rx, tx+n.Tx
	}
	for _, io := range b.Blkio.Bytes {
		switch strings.ToLower(io.Op) {
		case "read":
			read += io.Value
		case "write":
			write += io.Value
		}
	}
	decimal := []string{"B", "kB", "MB", "GB", "TB"}
	row.Network = size(float64(rx), 1000, decimal...) + " / " + size(float64(tx), 1000, decimal...)
	row.Disk = size(float64(read), 1000, decimal...) + " / " + size(float64(write), 1000, decimal...)
	row.PIDs = strconv.FormatUint(b.Pids.Current, 10)
}

// size writes a number of bytes as docker does.
func size(n, base float64, units ...string) string {
	i := 0
	for ; n >= base && i < len(units)-1; i++ {
		n /= base
	}
	return strconv.FormatFloat(n, 'g', 4, 64) + units[i]
}

const maxLogs = 64 << 10 // of each stream, as over SSH

// tailBuffer keeps the end of what is written to it.
type tailBuffer struct {
	b   []byte
	cut bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - maxLogs; over > 0 {
		t.b, t.cut = slices.Delete(t.b, 0, over), true
	}
	return len(p), nil
}

func (e engine) logs(ctx context.Context, name string, tail int) (stdout, stderr tailBuffer, err error) {
	var about struct{ Config struct{ Tty bool } }
	if err = e.call(ctx, http.MethodGet, "/containers/"+name+"/json", nil, &about); err != nil {
		return
	}
	resp, err := e.request(ctx, http.MethodGet, fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&timestamps=1&tail=%d", name, tail), nil)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if about.Config.Tty {
		_, err = io.Copy(&stdout, resp.Body)
		return
	}
	for { // each piece has a header: the stream, three empty bytes and the length
		var h [8]byte
		if _, err = io.ReadFull(resp.Body, h[:]); err != nil {
			if err == io.EOF {
				err = nil
			}
			return
		}
		dst := &stdout
		if h[0] == 2 {
			dst = &stderr
		}
		if _, err = io.CopyN(dst, resp.Body, int64(binary.BigEndian.Uint32(h[4:]))); err != nil {
			return
		}
	}
}

// shell is an interactive shell inside a container.
type shell struct {
	net.Conn
	out *bufio.Reader // Docker's first bytes may already be in it
	id  string
}

func (e engine) shell(ctx context.Context, name, program string) (*shell, error) {
	var exec struct{ ID string }
	if err := e.call(ctx, http.MethodPost, "/containers/"+name+"/exec", map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true, "Env": []string{"TERM=xterm-256color"}, "Cmd": []string{"/bin/" + program},
	}, &exec); err != nil {
		return nil, err
	}
	conn, err := e.dial(ctx)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	req, _ := http.NewRequest(http.MethodPost, "http://docker/exec/"+exec.ID+"/start", strings.NewReader(`{"Tty":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	out := bufio.NewReader(conn)
	if err = req.Write(conn); err == nil {
		var resp *http.Response
		if resp, err = http.ReadResponse(out, req); err == nil && resp.StatusCode != http.StatusSwitchingProtocols {
			err = refusal(resp)
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return &shell{Conn: conn, out: out, id: exec.ID}, nil
}

func (e engine) resize(ctx context.Context, sh *shell, cols, rows int) {
	if cols > 0 && rows > 0 {
		e.call(ctx, http.MethodPost, fmt.Sprintf("/exec/%s/resize?h=%d&w=%d", sh.id, min(rows, 200), min(cols, 500)), nil, nil)
	}
}
