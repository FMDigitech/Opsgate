package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/coder/websocket"
)

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type Target struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	UID       string `json:"uid"`
}

func (t Target) Valid() bool {
	if !label.MatchString(t.Namespace) || len(t.Pod) > 253 || t.UID == "" || len(t.UID) > 128 {
		return false
	}
	for _, part := range strings.Split(t.Pod, ".") {
		if !label.MatchString(part) {
			return false
		}
	}
	return true
}

func (t Target) path() string {
	return "/api/v1/namespaces/" + t.Namespace + "/pods/" + t.Pod
}

func (m meta) controller() string {
	for _, ref := range m.OwnerReferences {
		if ref.Controller {
			switch ref.Kind {
			case "ReplicaSet", "StatefulSet", "DaemonSet", "ReplicationController":
				return ref.Kind + "/" + ref.Name
			}
		}
	}
	return ""
}

// Verify identity even for stable names (e.g. StatefulSets) before acting on a card.
func (c *Config) checkPod(ctx context.Context, cl *http.Client, t Target, container string) (meta, error) {
	var pod struct {
		Metadata meta
		Spec     struct{ Containers []struct{ Name string } }
	}
	if !t.Valid() {
		return meta{}, errors.New("invalid pod reference")
	}
	if err := c.get(ctx, cl, t.path(), &pod); err != nil {
		return meta{}, err
	}
	if pod.Metadata.UID != t.UID {
		return meta{}, errors.New("pod has changed, refresh the list")
	}
	if container != "" {
		for _, item := range pod.Spec.Containers {
			if container == item.Name {
				return pod.Metadata, nil
			}
		}
		return meta{}, errors.New("container not found in this pod")
	}
	return pod.Metadata, nil
}

func (c *Config) Logs(ctx context.Context, t Target, container string, tail int, previous bool) (string, bool, error) {
	if !label.MatchString(container) {
		return "", false, errors.New("invalid container")
	}
	cl, err := c.client()
	if err != nil {
		return "", false, err
	}
	defer cl.CloseIdleConnections()
	if _, err = c.checkPod(ctx, cl, t, container); err != nil {
		return "", false, err
	}
	q := url.Values{"container": {container}, "tailLines": {fmt.Sprint(min(1000, max(1, tail)))}, "previous": {fmt.Sprint(previous)}, "timestamps": {"true"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Server+t.path()+"/log?"+q.Encode(), nil)
	if err != nil {
		return "", false, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", false, fmt.Errorf("container logs unavailable (HTTP %d)", resp.StatusCode)
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	return string(body[:min(len(body), limit)]), len(body) > limit, err
}

type Metrics struct {
	Timestamp  string `json:"timestamp"`
	Window     string `json:"window"`
	Containers []struct {
		Name  string `json:"name"`
		Usage struct {
			CPU    string `json:"cpu"`
			Memory string `json:"memory"`
		} `json:"usage"`
	} `json:"containers"`
}

func (c *Config) PodMetrics(ctx context.Context, t Target) (Metrics, error) {
	var m Metrics
	cl, err := c.client()
	if err != nil {
		return m, err
	}
	defer cl.CloseIdleConnections()
	if _, err = c.checkPod(ctx, cl, t, ""); err != nil {
		return m, err
	}
	err = c.get(ctx, cl, "/apis/metrics.k8s.io/v1beta1/namespaces/"+t.Namespace+"/pods/"+t.Pod, &m)
	return m, err
}

// Restart uses an eviction so the API server enforces disruption budgets.
// A standalone pod or a Job must never be treated as a replaceable replica.
func (c *Config) Restart(ctx context.Context, t Target, execute bool) error {
	if !c.Managed {
		return errors.New("pod actions are disabled")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	defer cl.CloseIdleConnections()
	m, err := c.checkPod(ctx, cl, t, "")
	if err != nil {
		return err
	}
	if m.controller() == "" {
		return errors.New("pod has no supported replica controller")
	}
	if !execute {
		return nil
	}
	body, err := json.Marshal(map[string]any{
		"apiVersion": "policy/v1", "kind": "Eviction",
		"metadata":      map[string]string{"name": t.Pod, "namespace": t.Namespace},
		"deleteOptions": map[string]any{"preconditions": map[string]string{"uid": t.UID, "resourceVersion": m.ResourceVersion}},
	})
	if err != nil {
		return err
	}
	status, err := c.send(ctx, cl, http.MethodPost, t.path()+"/eviction", body)
	if err != nil {
		return err
	}
	if status == 429 {
		return errors.New("eviction deferred by cluster policy or rate limit")
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("eviction rejected (HTTP %d)", status)
	}
	return nil
}

// Kill force deletes a pod that does not terminate: no grace period, no disruption budget.
// Like Restart it refuses standalone pods, unless they are already being deleted.
func (c *Config) Kill(ctx context.Context, t Target) error {
	if !c.Managed {
		return errors.New("pod actions are disabled")
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	defer cl.CloseIdleConnections()
	m, err := c.checkPod(ctx, cl, t, "")
	if err != nil {
		return err
	}
	if m.controller() == "" && m.Deleted == "" {
		return errors.New("pod has no supported replica controller")
	}
	body, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "DeleteOptions", "gracePeriodSeconds": 0,
		"preconditions": map[string]string{"uid": t.UID},
	})
	if err != nil {
		return err
	}
	status, err := c.send(ctx, cl, http.MethodDelete, t.path(), body)
	switch {
	case err != nil:
		return err
	case status == 403:
		return errors.New("the cluster account needs the delete permission on pods")
	case status != 404 && (status < 200 || status >= 300): // 404: gone in the meantime
		return fmt.Errorf("delete rejected (HTTP %d)", status)
	}
	return nil
}

func (c *Config) send(ctx context.Context, cl *http.Client, method, path string, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Server+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := cl.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// OpenShell negotiates Kubernetes remotecommand, using only the fixed interactive shells.
func (c *Config) OpenShell(ctx context.Context, t Target, container, shell string) (*websocket.Conn, error) {
	if !c.Managed {
		return nil, errors.New("pod actions are disabled")
	}
	if !label.MatchString(container) || (shell != "sh" && shell != "bash") {
		return nil, errors.New("invalid container or shell")
	}
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	defer cl.CloseIdleConnections()
	if _, err = c.checkPod(ctx, cl, t, container); err != nil {
		return nil, err
	}
	q := url.Values{"container": {container}, "command": {"/bin/" + shell}, "stdin": {"true"}, "stdout": {"true"}, "tty": {"true"}}
	hdr := http.Header{}
	if c.Token != "" {
		hdr.Set("Authorization", "Bearer "+c.Token)
	}
	cl.Timeout = 0
	conn, resp, err := websocket.Dial(ctx, c.Server+t.path()+"/exec?"+q.Encode(), &websocket.DialOptions{
		HTTPClient: cl, HTTPHeader: hdr, Subprotocols: []string{"v5.channel.k8s.io", "v4.channel.k8s.io"},
	})
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("pod exec failed (HTTP %d), check permissions and WebSocket support", resp.StatusCode)
		}
		return nil, errors.New("could not connect to pod exec")
	}
	if conn.Subprotocol() == "" {
		conn.CloseNow()
		return nil, errors.New("Kubernetes WebSocket exec unavailable")
	}
	conn.SetReadLimit(1 << 20)
	return conn, nil
}
