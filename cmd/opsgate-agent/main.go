// Command opsgate-agent reports the state of a Linux machine to OpsGate. It only reads, opens no port and runs no
// command it is told to: OpsGate can choose the interval, which of the built-in modules are on, the databases to ask, and
// when to move to a newer version of this program, which must be signed with the release key. Only where the installer was
// told so it also manages the Docker containers, see channel.go.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

const configFile = "/etc/opsgate-agent/config.json"

type agent struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	// Set on this machine by the installer: OpsGate cannot turn it on.
	Containers bool `json:"containers"`

	client *http.Client
	config agentapi.Config

	updateErr string // why the last update did not work, until OpsGate knows
}

func main() {
	log.SetFlags(0) // the journal adds the time
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(agentapi.Version)
		return
	}
	a, err := load(configFile)
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	if len(os.Args) > 1 && os.Args[1] == "once" {
		if err = a.call(ctx, "GET", "/api/agent/config", nil); err == nil {
			err = a.call(ctx, "POST", "/api/agent/report", a.report(ctx))
		}
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	a.run(ctx)
}

func load(path string) (*agent, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	a := &agent{client: &http.Client{
		Timeout: 60 * time.Second,
		// The token goes to the configured address only.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if err := json.Unmarshal(b, a); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if a.URL == "" || a.Token == "" {
		return nil, fmt.Errorf("%s: url and token are required", path)
	}
	return a, nil
}

func (a *agent) run(ctx context.Context) {
	if a.Containers {
		go a.channel(ctx)
	}
	for {
		err := a.call(ctx, "GET", "/api/agent/config", nil)
		if err == nil {
			break
		}
		log.Printf("no configuration from OpsGate yet: %v", err)
		time.Sleep(30 * time.Second)
	}
	for {
		started, before := time.Now(), a.config
		if err := a.call(ctx, "POST", "/api/agent/report", a.report(ctx)); err != nil {
			log.Printf("report not delivered: %v", err)
		} else {
			a.updateErr = ""
		}
		wait := time.Duration(a.config.IntervalSec) * time.Second
		if !slices.Equal(before.Modules, a.config.Modules) || !slices.Equal(before.Databases, a.config.Databases) {
			log.Printf("changed by OpsGate: modules %s, %d databases", strings.Join(a.config.Modules, " "), len(a.config.Databases))
			wait = 15 * time.Second // show the effect soon; OpsGate drops reports closer than 10 seconds
		}
		if version := a.config.Update; version != "" && agentapi.Newer(version, agentapi.Version) {
			log.Printf("updating from version %s to %s", agentapi.Version, version)
			err := a.update(ctx, version)
			log.Printf("update failed: %v", err)
			a.updateErr, a.config.Update = err.Error(), "" // tried again only if OpsGate still asks after the next report
			wait = 15 * time.Second
		}
		time.Sleep(max(wait-time.Since(started), 10*time.Second))
	}
}

// call sends a request to OpsGate and takes the configuration from the answer.
func (a *agent) call(ctx context.Context, method, path string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, method, a.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("OpsGate does not accept the token: run a new install command on this machine")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("OpsGate answered %s", resp.Status)
	}
	var c agentapi.Config
	if err := json.Unmarshal(b, &c); err != nil {
		return fmt.Errorf("the answer is not from OpsGate: %w", err)
	}
	if c.IntervalSec < 15 || c.IntervalSec > 3600 {
		return fmt.Errorf("interval of %d seconds refused", c.IntervalSec)
	}
	a.config = c
	return nil
}
