package monitor

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func runCheckProbe(ctx context.Context, chk *ServiceCheck) (status string, latencyMs int, msg string) {
	start := time.Now()
	switch chk.Kind {
	case CheckHTTP:
		var cfg HTTPCheckConfig
		if err := json.Unmarshal(chk.Config, &cfg); err != nil {
			return "down", 0, "invalid config"
		}
		ok, m := probeHTTP(ctx, cfg)
		ms := int(time.Since(start).Milliseconds())
		if ok {
			return "up", ms, m
		}
		return "down", ms, m

	case CheckTCP:
		var cfg TCPCheckConfig
		if err := json.Unmarshal(chk.Config, &cfg); err != nil {
			return "down", 0, "invalid config"
		}
		ok, m := probeTCP(ctx, cfg)
		ms := int(time.Since(start).Milliseconds())
		if ok {
			return "up", ms, m
		}
		return "down", ms, m

	default:
		return "down", 0, "unsupported check kind"
	}
}

func probeHTTP(ctx context.Context, cfg HTTPCheckConfig) (bool, string) {
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: cfg.InsecureTLS} //nolint:gosec // explicit per-check setting
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	method := cfg.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.URL, nil)
	if err != nil {
		return false, err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer resp.Body.Close()

	expect := cfg.ExpectStatus
	if expect == 0 {
		expect = 200
	}
	if resp.StatusCode != expect {
		return false, fmt.Sprintf("HTTP %d (expected %d)", resp.StatusCode, expect)
	}
	if cfg.Contains != "" && method != http.MethodHead {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		if err != nil {
			return false, fmt.Sprintf("read body: %v", err)
		}
		if !strings.Contains(string(body), cfg.Contains) {
			return false, fmt.Sprintf("HTTP %d, body missing %q", resp.StatusCode, cfg.Contains)
		}
	}
	return true, fmt.Sprintf("HTTP %d OK", resp.StatusCode)
}

func probeTCP(ctx context.Context, cfg TCPCheckConfig) (bool, string) {
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	d := net.Dialer{Timeout: timeout}
	addr := net.JoinHostPort(cfg.Address, strconv.Itoa(cfg.Port))
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false, err.Error()
	}
	_ = conn.Close()
	return true, fmt.Sprintf("TCP %s open", addr)
}
