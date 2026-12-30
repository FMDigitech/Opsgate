package monitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type notificationPayload struct {
	Event      string    `json:"event"`
	RuleName   string    `json:"rule_name"`
	Severity   string    `json:"severity"`
	Status     string    `json:"status"`
	Metric     string    `json:"metric"`
	TargetName string    `json:"target_name,omitempty"`
	CheckName  string    `json:"check_name,omitempty"`
	Value      *float64  `json:"value,omitempty"`
	Threshold  *float64  `json:"threshold,omitempty"`
	Message    string    `json:"message"`
	Timestamp  time.Time `json:"timestamp"`
}

func deliverNotification(ctx context.Context, ch *AlertChannel, secret string, payload notificationPayload) error {
	switch ch.Kind {
	case ChannelWebhook:
		var cfg WebhookChannelConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return fmt.Errorf("invalid webhook config: %w", err)
		}
		return sendWebhook(ctx, cfg, secret, payload)

	case ChannelEmail:
		var cfg EmailChannelConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return fmt.Errorf("invalid email config: %w", err)
		}
		return sendEmail(ctx, cfg, secret, payload)

	case ChannelSlack:
		var cfg SlackChannelConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return fmt.Errorf("invalid slack config: %w", err)
		}
		return sendSlack(ctx, cfg, payload)

	case ChannelDiscord:
		var cfg DiscordChannelConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return fmt.Errorf("invalid discord config: %w", err)
		}
		return sendDiscord(ctx, cfg, payload)

	case ChannelTelegram:
		var cfg TelegramChannelConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return fmt.Errorf("invalid telegram config: %w", err)
		}
		return sendTelegram(ctx, cfg, secret, payload)

	case ChannelNtfy:
		var cfg NtfyChannelConfig
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return fmt.Errorf("invalid ntfy config: %w", err)
		}
		return sendNtfy(ctx, cfg, secret, payload)

	default:
		return fmt.Errorf("unsupported channel kind: %s", ch.Kind)
	}
}

func postJSON(ctx context.Context, targetURL string, timeoutSec int, headers map[string]string, body []byte, label string) error {
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "OpsGate-Alert/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s HTTP %d: %s", label, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func formatTitle(p notificationPayload) string {
	status := strings.ToUpper(p.Status)
	if status == "" {
		status = strings.ToUpper(p.Event)
	}
	if p.RuleName != "" {
		return fmt.Sprintf("[OpsGate %s] %s", status, p.RuleName)
	}
	return fmt.Sprintf("[OpsGate %s]", status)
}

func sendSlack(ctx context.Context, cfg SlackChannelConfig, p notificationPayload) error {
	title := formatTitle(p)
	text := fmt.Sprintf("*%s*\n%s", title, p.Message)
	body, _ := json.Marshal(map[string]any{"text": text})
	return postJSON(ctx, cfg.URL, cfg.TimeoutSec, nil, body, "slack")
}

func sendDiscord(ctx context.Context, cfg DiscordChannelConfig, p notificationPayload) error {
	color := 0x3b82f6 // info blue
	switch {
	case p.Status == "resolved":
		color = 0x22c55e // green
	case p.Severity == "critical" || p.Event == EventBackupFailed:
		color = 0xef4444 // red
	case p.Severity == "warning" || p.Event == EventApprovalPending:
		color = 0xf59e0b // amber
	}
	msg := map[string]any{
		"embeds": []map[string]any{{
			"title":       formatTitle(p),
			"description": p.Message,
			"color":       color,
			"timestamp":   p.Timestamp.UTC().Format(time.RFC3339),
		}},
	}
	// The test tags too, or nobody could tell whether the role is right.
	if cfg.RoleID != "" && (p.Event == "test" || (p.Severity == "critical" && p.Status != "resolved")) {
		msg["content"] = "<@&" + cfg.RoleID + ">"
		msg["allowed_mentions"] = map[string]any{"roles": []string{cfg.RoleID}}
	}
	body, _ := json.Marshal(msg)
	return postJSON(ctx, cfg.URL, cfg.TimeoutSec, nil, body, "discord")
}

func sendTelegram(ctx context.Context, cfg TelegramChannelConfig, botToken string, p notificationPayload) error {
	if strings.TrimSpace(botToken) == "" {
		return fmt.Errorf("telegram bot token not configured")
	}
	base := cfg.BaseURL
	if base == "" {
		base = "https://api.telegram.org"
	}
	endpoint := strings.TrimRight(base, "/") + "/bot" + botToken + "/sendMessage"
	body, _ := json.Marshal(map[string]any{
		"chat_id": cfg.ChatID,
		"text":    formatTitle(p) + "\n" + p.Message,
	})
	return postJSON(ctx, endpoint, cfg.TimeoutSec, nil, body, "telegram")
}

func sendNtfy(ctx context.Context, cfg NtfyChannelConfig, token string, p notificationPayload) error {
	prio := cfg.Priority
	if prio == "" {
		switch {
		case p.Severity == "critical" || p.Event == EventBackupFailed:
			prio = "high"
		case p.Event == EventApprovalPending:
			prio = "default"
		default:
			prio = "default"
		}
	}
	headers := map[string]string{
		"Content-Type": "text/plain; charset=utf-8",
		"Title":        sanitizeHeader(formatTitle(p)),
		"Priority":     prio,
	}
	if strings.TrimSpace(token) != "" {
		headers["Authorization"] = "Bearer " + strings.TrimSpace(token)
	}
	return postJSON(ctx, cfg.URL, cfg.TimeoutSec, headers, []byte(p.Message), "ntfy")
}

func sendWebhook(ctx context.Context, cfg WebhookChannelConfig, secret string, payload notificationPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "OpsGate-Alert/1.0")
	for k, v := range cfg.Headers {
		req.Header.Set(k, v)
	}
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		req.Header.Set("X-OpsGate-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("webhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

func sendEmail(ctx context.Context, cfg EmailChannelConfig, password string, payload notificationPayload) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	d := net.Dialer{Timeout: 10 * time.Second}

	var conn net.Conn
	var err error
	if cfg.TLSMode == "tls" {
		tlsDialer := &tls.Dialer{
			NetDialer: &d,
			Config:    &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer c.Close()

	if cfg.TLSMode == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("smtp server %s does not advertise STARTTLS", cfg.Host)
		}
		if err := c.StartTLS(&tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}

	if cfg.Username != "" {
		auth := smtp.PlainAuth("", cfg.Username, password, cfg.Host)
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := c.Mail(cfg.From); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	for _, rcpt := range cfg.To {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp RCPT TO %s: %w", rcpt, err)
		}
	}

	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	subject := fmt.Sprintf("[OpsGate %s/%s] %s", strings.ToUpper(payload.Status), strings.ToUpper(payload.Severity), payload.RuleName)
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\n", sanitizeHeader(cfg.From))
	fmt.Fprintf(&msg, "To: %s\r\n", sanitizeHeader(strings.Join(cfg.To, ", ")))
	fmt.Fprintf(&msg, "Subject: %s\r\n", sanitizeHeader(subject))
	fmt.Fprintf(&msg, "Date: %s\r\n", payload.Timestamp.UTC().Format(time.RFC1123Z))
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	fmt.Fprintf(&msg, "%s\r\n\r\n", payload.Message)
	fmt.Fprintf(&msg, "Status:   %s\r\n", payload.Status)
	fmt.Fprintf(&msg, "Severity: %s\r\n", payload.Severity)
	fmt.Fprintf(&msg, "Rule:     %s\r\n", payload.RuleName)
	fmt.Fprintf(&msg, "Metric:   %s\r\n", payload.Metric)
	if payload.TargetName != "" {
		fmt.Fprintf(&msg, "Target:   %s\r\n", payload.TargetName)
	}
	if payload.CheckName != "" {
		fmt.Fprintf(&msg, "Check:    %s\r\n", payload.CheckName)
	}
	if payload.Value != nil {
		fmt.Fprintf(&msg, "Value:    %.2f\r\n", *payload.Value)
	}
	if payload.Threshold != nil {
		fmt.Fprintf(&msg, "Threshold: %.2f\r\n", *payload.Threshold)
	}
	fmt.Fprintf(&msg, "Time:     %s\r\n", payload.Timestamp.UTC().Format(time.RFC3339))

	if _, err := w.Write(msg.Bytes()); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
