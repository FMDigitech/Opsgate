package monitor

import (
	"testing"
	"time"
)

func TestSilentAgent(t *testing.T) {
	now := time.Now()
	r := &Runner{started: now.Add(-time.Hour)}
	at := func(ago time.Duration, status string) *Target {
		last := now.Add(-ago)
		return &Target{IntervalSec: 60, LastStatus: status, LastCollectedAt: &last}
	}
	for _, c := range []struct {
		t    *Target
		want bool
	}{
		{&Target{IntervalSec: 60}, false}, // never reported
		{at(2*time.Minute, "ok"), false},
		{at(3*time.Minute, "ok"), true},
		{at(30*time.Second, "error"), false},
		{at(time.Minute, "error"), true},
	} {
		if got := r.silent(c.t, now); got != c.want {
			t.Errorf("%+v: %v", c.t, got)
		}
	}
	r.started = now
	if r.silent(at(time.Hour, "ok"), now) {
		t.Error("an agent is called silent right after OpsGate starts")
	}
}

func TestStep(t *testing.T) {
	v := Service{State: StateOK, notified: StateOK, attempts: 3}
	for i, c := range []struct {
		raw    string
		notify bool
	}{
		{StateWarn, false}, {StateOK, false}, // a spike is shown, not notified
		{StateWarn, false}, {StateCrit, false}, {StateCrit, true},
		{StateCrit, false}, {StateOK, true},
	} {
		if notify := v.step(c.raw, time.Now()); notify != c.notify || v.State != c.raw {
			t.Fatalf("step %d: %s notify=%v", i, v.State, notify)
		}
	}
	v = Service{State: StatePending, notified: StatePending, attempts: 1}
	if v.step(StateOK, time.Now()) || !v.step(StateWarn, time.Now()) {
		t.Fatal("a first ok is not news, a problem after it is")
	}
}

// Rates come from the previous sample; a counter that went back (reboot) must not give a huge one.
func TestDiskAndInterfaceRates(t *testing.T) {
	now := time.Now()
	prev := &Sample{Reachable: true, CollectedAt: now.Add(-10 * time.Second), RawCounters: RawCounters{
		Disks:  map[string][3]uint64{"nvme0n1": {0, 512000, 1000}},
		Ifaces: map[string][2]uint64{"eth0": {5_000_000_000, 0}},
	}}
	var raw RawCounters
	d := parseDiskstats("259 0 nvme0n1 1 0 2000 1 1 0 3000 1 0 6000 1\n259 1 nvme0n1p1 1 0 2000 1 1 0 3000 1 0 6000 1\n253 0 dm-0 1 0 1 1 1 0 1 1 0 1 1", &raw, prev, now)
	if len(d) != 1 || *d[0].ReadBps != 102400 || *d[0].WriteBps != 102400 || *d[0].BusyPct != 50 {
		t.Fatalf("disks: %+v", d)
	}
	n := parseInterfaces(" eth0: 1000 1 0 0 0 0 0 0 2000 1 0 0 0 0 0 0\n docker0: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0", "eth0 down\ndocker0 up", &raw, prev, now)
	if len(n) != 1 || n[0].Up || *n[0].RxBps != 100 || *n[0].TxBps != 200 {
		t.Fatalf("interfaces: %+v", n)
	}
}

func TestAgentModules(t *testing.T) {
	snap := parseReport("===AGENT===\n2\nmodules docker raid smart\n===DOCKER===\nweb\trunning\tUp 2 hours (unhealthy)\nold\texited\tExited (0) 3 days ago\n"+
		"===MDSTAT===\nPersonalities : [raid1]\nmd0 : active raid1 sdb1[1] sda1[0]\n      976630464 blocks super 1.2 [2/2] [UU]\n\n"+
		"md1 : active (auto-read-only) raid5 sdc[3] sdb[1] sda[0]\n      100 blocks level 5 [3/2] [UU_]\n      [==>..]  recovery = 12.6% (1/2) finish=1min\n\n"+
		"md2 : active raid1 sda[0]\n      100 blocks [2/1] [U_]\n\nmd3 : inactive sda[0](S)\n      100 blocks\n\nunused devices: <none>\n"+
		"===ZPOOL===\nrpool\tONLINE\ntank\tDEGRADED\n===SMART===\nsda\tpassed\t34\tWD Red\nsdb\tfailed\t71\t\nsdc\tstandby\t\t\n", nil, time.Now())
	if snap.AgentVersion != "2" || len(snap.Modules) != 3 || switchedOff("container", snap) || !switchedOff("unit", snap) || switchedOff("disk", snap) {
		t.Fatalf("agent: %q %v", snap.AgentVersion, snap.Modules)
	}
	if v, m := parseAgent("1\n"); v != "1" || m != nil {
		t.Fatalf("old agent: %q %v", v, m)
	}
	if _, m := parseAgent("2\nmodules \n"); m == nil {
		t.Fatal("no modules is not the same as not saying")
	}
	got := map[string]measure{}
	for _, m := range measures(snap) {
		got[m.key] = m
	}
	for key, state := range map[string]string{"container:web": StateCrit, "container:old": StateCrit, "raid:md0": StateOK, "raid:md1": StateWarn, "raid:md2": StateCrit,
		"raid:md3": StateCrit, "raid:zfs rpool": StateOK, "raid:zfs tank": StateCrit, "smart:sda": StateOK, "smart:sdb": StateCrit, "smart:sdc": StateOK, "temp:sda": "", "temp:sdb": "", "temp:sdc": StateOK} {
		if m, ok := got[key]; !ok || m.state != state {
			t.Errorf("%s: %+v", key, m)
		}
	}
	if !got["container:old"].skip || len(got) != 14 || got["raid:md1"].summary != "raid5 active · 2 of 3 disks · recovery 12.6%" || *got["temp:sda"].value != 34 {
		t.Errorf("%d: %+v", len(got), got)
	}
}

func TestDatabaseServices(t *testing.T) {
	snap := parseReport("===AGENT===\n3\nmodules docker\nupdate-error no\n===DATABASES===\nmain\tpostgres\tup\t18.1\t40\t100\t\nrep\tmysql\tup\t11.4.2-MariaDB\t5\t50\t12\n"+
		"cut\tmysql\tup\t8.4.0\t5\t50\tstopped\nblind\tmysql\tup\t8.4.0\t5\t50\tdenied\noff\tpostgres\tdown\tconnection refused\t0\t0\t\nshort\tline\n", nil, time.Now())
	if len(snap.Modules) != 1 {
		t.Fatalf("modules: %q", snap.Modules)
	}
	got := map[string]measure{}
	for _, m := range measures(snap) {
		got[m.key] = m
	}
	for key, state := range map[string]string{"db:main": StateOK, "dbconn:main": "", "db:rep": StateOK, "dbconn:rep": "", "dblag:rep": "", "db:cut": StateOK, "dbconn:cut": "",
		"dblag:cut": StateCrit, "db:blind": StateOK, "dbconn:blind": "", "db:off": StateCrit} {
		if m, ok := got[key]; !ok || m.state != state {
			t.Errorf("%s: %+v", key, m)
		}
	}
	if len(got) != 11 || *got["dbconn:main"].value != 40 || *got["dblag:rep"].value != 12 || got["db:rep"].summary != "MariaDB 11.4.2-MariaDB" {
		t.Errorf("%d: %+v", len(got), got)
	}
	if !databaseDown("dbconn:off", snap) || databaseDown("db:off", snap) || databaseDown("dbconn:main", snap) {
		t.Error("databaseDown")
	}
}
