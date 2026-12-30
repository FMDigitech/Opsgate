package monitor

// The parts of a report that come from the optional modules of the agent.

import (
	"regexp"
	"strconv"
	"strings"
)

// parseAgent gives the version and the modules that made the report; nil modules: the agent did not say.
func parseAgent(s string) (version string, modules []string) {
	version, rest, _ := strings.Cut(strings.TrimSpace(s), "\n")
	rest, _, _ = strings.Cut(rest, "\n")
	if list, ok := strings.CutPrefix(rest+" ", "modules "); ok {
		modules = append([]string{}, strings.Fields(list)...)
	}
	return clip(version, 20), modules
}

func parseContainers(s string) []Container {
	var out []Container
	for _, line := range strings.Split(s, "\n") {
		if f := strings.Split(line, "\t"); len(f) == 3 && f[0] != "" {
			out = append(out, Container{Name: clip(f[0], 200), State: clip(f[1], 40), Status: clip(f[2], 200)})
		}
	}
	return out
}

var (
	reMdArray  = regexp.MustCompile(`^(md\S+) : (\S+)(?: \([a-z-]+\))?(?: (raid\d+|linear|multipath))?`)
	reMdDisks  = regexp.MustCompile(`\[(\d+)/(\d+)\] \[([U_]+)\]`)
	reMdAction = regexp.MustCompile(`(recovery|resync|reshape|check|repair) *= *([0-9.]+%)`)
)

// parseMdstat reads /proc/mdstat, where an array takes a few lines.
func parseMdstat(s string) []Raid {
	var out []Raid
	for _, line := range strings.Split(s, "\n") {
		if m := reMdArray.FindStringSubmatch(line); m != nil {
			r := Raid{Name: m[1], State: StateOK, Summary: strings.TrimSpace(m[3] + " " + m[2])}
			if m[2] != "active" {
				r.State = StateCrit
			}
			out = append(out, r)
			continue
		}
		if len(out) == 0 {
			continue
		}
		r := &out[len(out)-1]
		if m := reMdDisks.FindStringSubmatch(line); m != nil {
			r.Summary += " · " + m[2] + " of " + m[1] + " disks"
			if strings.Contains(m[3], "_") {
				r.State = StateCrit
			}
		}
		if m := reMdAction.FindStringSubmatch(line); m != nil {
			r.Summary += " · " + m[1] + " " + m[2]
			if m[1] == "recovery" && r.State == StateCrit { // degraded, but a disk is being rebuilt
				r.State = StateWarn
			}
		}
	}
	return out
}

func parseZpools(s string) []Raid {
	var out []Raid
	for _, line := range strings.Split(s, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			r := Raid{Name: "zfs " + clip(f[0], 200), State: StateCrit, Summary: strings.ToLower(clip(f[1], 40))}
			if f[1] == "ONLINE" {
				r.State = StateOK
			}
			out = append(out, r)
		}
	}
	return out
}

func parseDatabases(s string) []DatabaseStatus {
	var out []DatabaseStatus
	for _, line := range strings.Split(s, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 7 || f[0] == "" {
			continue
		}
		d := DatabaseStatus{Name: clip(f[0], 60), Engine: clip(f[1], 20), Up: f[2] == "up", Text: clip(f[3], 300), Lag: clip(f[6], 20)}
		d.Conns, _ = strconv.ParseInt(f[4], 10, 64)
		d.MaxConns, _ = strconv.ParseInt(f[5], 10, 64)
		out = append(out, d)
	}
	return out
}

func parseSmart(s string) []DiskHealth {
	var out []DiskHealth
	for _, line := range strings.Split(s, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[0] == "" {
			continue
		}
		d := DiskHealth{Name: clip(f[0], 60), Health: clip(f[1], 20), Model: clip(f[3], 100)}
		if v, err := strconv.ParseFloat(f[2], 64); err == nil && v > 0 && v < 200 {
			d.TempC = &v
		}
		out = append(out, d)
	}
	return out
}
