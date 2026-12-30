// Package k8s reads cluster inventory. Interactive and disruptive actions require explicit opt-in.
package k8s

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var ErrInvalid = errors.New("invalid kubeconfig")

const maxPods = 500

// Config is what is needed to talk to the API server, taken from the kubeconfig's current context.
type Config struct {
	Managed  bool
	Server   string
	CA       []byte
	Token    string
	Cert     []byte
	Key      []byte
	Insecure bool
}

type kubeconfig struct {
	CurrentContext string `yaml:"current-context"`
	Contexts       []struct {
		Name    string `yaml:"name"`
		Context struct{ Cluster, User string }
	}
	Clusters []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server   string `yaml:"server"`
			CAData   string `yaml:"certificate-authority-data"`
			CAFile   string `yaml:"certificate-authority"`
			Insecure bool   `yaml:"insecure-skip-tls-verify"`
		}
	}
	Users []struct {
		Name string `yaml:"name"`
		User struct {
			Token     string         `yaml:"token"`
			TokenFile string         `yaml:"tokenFile"`
			CertData  string         `yaml:"client-certificate-data"`
			KeyData   string         `yaml:"client-key-data"`
			CertFile  string         `yaml:"client-certificate"`
			Exec      map[string]any `yaml:"exec"`
			Provider  map[string]any `yaml:"auth-provider"`
		}
	}
}

// ParseKubeconfig reads the current context. shortcut: supports static credentials only (bearer token or
// client certificate, inline data); file paths and exec/auth-provider plugins (EKS, GKE, OIDC) are
// refused with a clear message because the kubeconfig is stored in the database and OpsGate has no
// kubectl; use a ServiceAccount token kubeconfig for those clusters.
func ParseKubeconfig(data []byte) (*Config, error) {
	var kc kubeconfig
	if err := yaml.Unmarshal(data, &kc); err != nil {
		return nil, fmt.Errorf("%w: not valid YAML", ErrInvalid)
	}
	ctxName := kc.CurrentContext
	if ctxName == "" && len(kc.Contexts) == 1 {
		ctxName = kc.Contexts[0].Name
	}
	var cluster, user string
	for _, c := range kc.Contexts {
		if c.Name == ctxName {
			cluster, user = c.Context.Cluster, c.Context.User
		}
	}
	if cluster == "" {
		return nil, fmt.Errorf("%w: no current-context", ErrInvalid)
	}
	cfg := &Config{}
	found := false
	for _, c := range kc.Clusters {
		if c.Name != cluster {
			continue
		}
		found = true
		if c.Cluster.CAFile != "" {
			return nil, fmt.Errorf("%w: certificate-authority files are not supported, embed certificate-authority-data", ErrInvalid)
		}
		cfg.Server, cfg.Insecure = strings.TrimRight(c.Cluster.Server, "/"), c.Cluster.Insecure
		cfg.CA = decode(c.Cluster.CAData)
	}
	if !found {
		return nil, fmt.Errorf("%w: cluster %q not found", ErrInvalid, cluster)
	}
	if u, err := url.Parse(cfg.Server); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: server must be an http(s) URL", ErrInvalid)
	}
	for _, u := range kc.Users {
		if u.Name != user {
			continue
		}
		if u.User.Exec != nil || u.User.Provider != nil {
			return nil, fmt.Errorf("%w: exec/auth-provider plugins are not supported, use a ServiceAccount token or client certificate", ErrInvalid)
		}
		if u.User.TokenFile != "" || u.User.CertFile != "" {
			return nil, fmt.Errorf("%w: credential files are not supported, embed the data inline", ErrInvalid)
		}
		cfg.Token, cfg.Cert, cfg.Key = u.User.Token, decode(u.User.CertData), decode(u.User.KeyData)
	}
	return cfg, nil
}

func decode(b64 string) []byte {
	b, _ := base64.StdEncoding.DecodeString(b64)
	return b
}

func (c *Config) client() (*http.Client, error) {
	tc := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: c.Insecure} //nolint:gosec // explicit opt-in in the kubeconfig
	if len(c.CA) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(c.CA) {
			return nil, fmt.Errorf("%w: bad certificate-authority-data", ErrInvalid)
		}
		tc.RootCAs = pool
	}
	if len(c.Cert) > 0 {
		pair, err := tls.X509KeyPair(c.Cert, c.Key)
		if err != nil {
			return nil, fmt.Errorf("%w: bad client certificate or key", ErrInvalid)
		}
		tc.Certificates = []tls.Certificate{pair}
	}
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{TLSClientConfig: tc}}, nil
}

// get reads a JSON resource from the configured API server.
func (c *Config) get(ctx context.Context, cl *http.Client, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Server+path, nil)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode == http.StatusForbidden && path == "/api/v1/nodes" {
		return nil
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("the API server answered %d for %s", resp.StatusCode, strings.SplitN(path, "?", 2)[0])
	}
	return json.Unmarshal(body, out)
}

// Check verifies that the API server is reachable with these credentials.
func (c *Config) Check(ctx context.Context) error {
	cl, err := c.client()
	if err != nil {
		return err
	}
	defer cl.CloseIdleConnections()
	return c.get(ctx, cl, "/version", &struct{}{})
}

type Node struct {
	Name    string   `json:"name"`
	Ready   bool     `json:"ready"`
	Roles   []string `json:"roles"`
	Version string   `json:"version"`
	CPU     string   `json:"cpu"`
	Memory  string   `json:"memory"`
}

type Namespace struct {
	Name  string `json:"name"`
	Phase string `json:"phase"`
}

type Container struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Running  bool   `json:"running"`
	Restarts int    `json:"restarts"`
}

type Pod struct {
	UID        string      `json:"uid"`
	Owner      string      `json:"owner"`
	Containers []Container `json:"containers"`
	Namespace  string      `json:"namespace"`
	Name       string      `json:"name"`
	Phase      string      `json:"phase"`
	Ready      string      `json:"ready"` // "1/2"
	Restarts   int         `json:"restarts"`
	Node       string      `json:"node"`
	Created    string      `json:"created"`
}

type Overview struct {
	Nodes      []Node      `json:"nodes"`
	Namespaces []Namespace `json:"namespaces"`
	Pods       []Pod       `json:"pods"`
	Truncated  bool        `json:"truncated"` // more pods than the first 500
}

type meta struct {
	UID             string
	ResourceVersion string
	OwnerReferences []struct {
		Kind, Name string
		Controller bool
	}

	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Labels    map[string]string `json:"labels"`
	Created   string            `json:"creationTimestamp"`
	Deleted   string            `json:"deletionTimestamp"`
}

// Overview lists nodes, namespaces and pods (first 500).
func (c *Config) Overview(ctx context.Context) (*Overview, error) {
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	defer cl.CloseIdleConnections()
	var nodes struct {
		Items []struct {
			Metadata meta `json:"metadata"`
			Status   struct {
				Conditions []struct{ Type, Status string }
				Capacity   map[string]string
				NodeInfo   struct {
					KubeletVersion string `json:"kubeletVersion"`
				} `json:"nodeInfo"`
			}
		}
	}
	var nss struct {
		Items []struct {
			Metadata meta `json:"metadata"`
			Status   struct{ Phase string }
		}
	}
	var pods struct {
		Metadata struct {
			Continue string `json:"continue"`
		}
		Items []struct {
			Metadata meta `json:"metadata"`
			Spec     struct {
				NodeName   string                         `json:"nodeName"`
				Containers []struct{ Name, Image string } `json:"containers"`
			}
			Status struct {
				Phase             string
				ContainerStatuses []struct {
					Name         string
					State        struct{ Running *struct{} }
					Ready        bool `json:"ready"`
					RestartCount int  `json:"restartCount"`
				} `json:"containerStatuses"`
			}
		}
	}
	for path, out := range map[string]any{"/api/v1/nodes": &nodes, "/api/v1/namespaces": &nss, "/api/v1/pods?limit=" + strconv.Itoa(maxPods): &pods} {
		if err := c.get(ctx, cl, path, out); err != nil {
			return nil, err
		}
	}

	ov := &Overview{Nodes: []Node{}, Namespaces: []Namespace{}, Pods: []Pod{}, Truncated: pods.Metadata.Continue != ""}
	for _, n := range nodes.Items {
		node := Node{Name: n.Metadata.Name, Roles: []string{}, Version: n.Status.NodeInfo.KubeletVersion, CPU: n.Status.Capacity["cpu"], Memory: n.Status.Capacity["memory"]}
		for _, cond := range n.Status.Conditions {
			node.Ready = node.Ready || (cond.Type == "Ready" && cond.Status == "True")
		}
		for l := range n.Metadata.Labels {
			if role, ok := strings.CutPrefix(l, "node-role.kubernetes.io/"); ok {
				node.Roles = append(node.Roles, role)
			}
		}
		sort.Strings(node.Roles)
		ov.Nodes = append(ov.Nodes, node)
	}
	for _, n := range nss.Items {
		ov.Namespaces = append(ov.Namespaces, Namespace{n.Metadata.Name, n.Status.Phase})
	}
	for _, p := range pods.Items {
		pod := Pod{UID: p.Metadata.UID, Owner: p.Metadata.controller(), Containers: []Container{}, Namespace: p.Metadata.Namespace, Name: p.Metadata.Name, Phase: p.Status.Phase, Node: p.Spec.NodeName, Created: p.Metadata.Created}
		if p.Metadata.Deleted != "" {
			pod.Phase = "Terminating" // like kubectl: the API keeps saying Running, even for a stuck pod
		}
		ready := 0
		for _, c := range p.Spec.Containers {
			item := Container{Name: c.Name, Image: c.Image}
			for _, cs := range p.Status.ContainerStatuses {
				if cs.Name == c.Name {
					item.Running = cs.State.Running != nil
					item.Restarts = cs.RestartCount
					break
				}
			}
			pod.Containers = append(pod.Containers, item)
		}
		for _, cs := range p.Status.ContainerStatuses {
			pod.Restarts += cs.RestartCount
			if cs.Ready {
				ready++
			}
		}
		pod.Ready = fmt.Sprintf("%d/%d", ready, len(p.Spec.Containers))
		ov.Pods = append(ov.Pods, pod)
	}
	return ov, nil
}
