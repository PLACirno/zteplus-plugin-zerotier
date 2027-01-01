package applet

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeIP is a minimal stand-in for `ip` (route/rule/addr subsets used by
// scripts/addr_sync.sh and scripts/policy_sync.sh). It records every call in
// $FAKE_IP_STATE/log and keeps the simulated kernel state in files there.
const fakeIP = `#!/bin/sh
state="${FAKE_IP_STATE:?}"
mkdir -p "$state"
printf '%s\n' "$*" >> "$state/log"
cmd="$1"; sub="${2:-}"
shift 2 2>/dev/null || true
case "$cmd $sub" in
  "addr show")
    if [ "${1:-}" = "dev" ] && [ "${2:-}" != "ztabc12345" ]; then exit 1; fi
    echo "36: ztabc12345: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 2800 qdisc fq_codel state UNKNOWN qlen 1000"
    echo "    link/ether aa:bb:cc:dd:ee:ff brd ff:ff:ff:ff:ff:ff"
    if [ -f "$state/addrs" ]; then cat "$state/addrs"; fi
    exit 0
    ;;
  "addr add")
    echo "    inet $1 brd 255.255.255.255 scope global $3" >> "$state/addrs"
    exit 0
    ;;
  "route show")
    case "${1:-}" in
      dev)   if [ -f "$state/routes" ]; then cat "$state/routes"; fi ;;
      table) if [ -f "$state/table" ]; then cat "$state/table"; fi ;;
    esac
    exit 0
    ;;
  "route replace"|"route add"|"route change")
    dst="$1"; shift
    gw=""; dev=""; tbl=""
    while [ $# -gt 0 ]; do
      case "$1" in
        via) gw="$2"; shift ;;
        dev) dev="$2"; shift ;;
        table) tbl="$2"; shift ;;
      esac
      shift
    done
    line="$dst"
    [ -n "$gw" ] && line="$line via $gw"
    [ -n "$dev" ] && line="$line dev $dev"
    if [ -n "$tbl" ]; then echo "$line" >> "$state/table"; else echo "$line" >> "$state/routes"; fi
    exit 0
    ;;
  "route del")
    dst="$1"
    for f in "$state/routes" "$state/table"; do
      [ -f "$f" ] || continue
      grep -v "^$dst " "$f" > "$f.tmp" 2>/dev/null || true
      mv "$f.tmp" "$f"
    done
    exit 0
    ;;
  "rule show")
    if [ -f "$state/rules" ]; then cat "$state/rules"; fi
    exit 0
    ;;
  "rule add")
    printf '%s\n' "$*" >> "$state/rules"
    exit 0
    ;;
  "rule del")
    pref=""
    while [ $# -gt 0 ]; do
      if [ "$1" = "pref" ] && [ $# -ge 2 ]; then pref="$2"; fi
      shift
    done
    if [ -n "$pref" ] && [ -f "$state/rules" ] && grep -q "pref $pref" "$state/rules"; then
      grep -v "pref $pref" "$state/rules" > "$state/rules.tmp" || true
      mv "$state/rules.tmp" "$state/rules"
      exit 0
    fi
    exit 1
    ;;
esac
exit 0
`

type scriptEnv struct {
	t     *testing.T
	dir   string
	state string
	env   []string
}

func newScriptEnv(t *testing.T) *scriptEnv {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	must := func(err error) {
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	state := filepath.Join(dir, "state")
	must(os.MkdirAll(bin, 0o755))
	must(os.MkdirAll(state, 0o755))
	must(os.WriteFile(filepath.Join(bin, "ip"), []byte(fakeIP), 0o755))
	env := append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_IP_STATE="+state,
		"RPKG_RUNTIME_DIR="+state,
		"RPKG_LAN_BRIDGE=br0",
		"RPKG_SYSFS_NET="+filepath.Join(state, "sysnet"),
	)
	return &scriptEnv{t: t, dir: dir, state: state, env: env}
}

func (s *scriptEnv) write(name, content string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.state, name), []byte(content), 0o600); err != nil {
		s.t.Fatalf("write %s: %v", name, err)
	}
}

func (s *scriptEnv) read(name string) string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.state, name))
	if err != nil {
		return ""
	}
	return string(b)
}

func (s *scriptEnv) resetLog() { _ = os.Remove(filepath.Join(s.state, "log")) }

func (s *scriptEnv) run(script string, args ...string) {
	s.t.Helper()
	path := filepath.Join("..", "scripts", script)
	cmd := exec.Command("sh", append([]string{path}, args...)...)
	cmd.Env = s.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s %v: %v\n%s", script, args, err, out)
	}
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestAddrSyncScript(t *testing.T) {
	e := newScriptEnv(t)
	e.write("net.env", "DEV=ztabc12345\nZT_ADDRS=10.147.17.5/24,not-an-ip,8.8.8.8/32;rm\n"+
		"ZT_ROUTES=10.20.30.0/24,10.147.17.1;bad,1.2.3.4;10.1.0.0/16,10.147.17.1;10.2.0.0/16,evil\n")

	e.run("addr_sync.sh")

	log := e.read("log")
	for _, want := range []string{
		"addr add 10.147.17.5/24 dev ztabc12345",
		"route replace 10.20.30.0/24 via 10.147.17.1 dev ztabc12345",
		"route replace 10.1.0.0/16 via 10.147.17.1 dev ztabc12345",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
	// Invalid entries (and anything after them) must be ignored.
	for _, bad := range []string{"not-an-ip", "8.8.8.8", "bad", "10.2.0.0", "dev ztabc12345\n" + "addr add 10.2"} {
		if strings.Contains(log, "addr add "+bad) || strings.Contains(log, "route replace "+bad) {
			t.Errorf("invalid entry %q was applied:\n%s", bad, log)
		}
	}
	if got := e.read("addrs"); !strings.Contains(got, "inet 10.147.17.5/24 ") {
		t.Errorf("address not recorded: %q", got)
	}
	if got := e.read("routes"); !strings.Contains(got, "10.20.30.0/24 via 10.147.17.1 dev ztabc12345") {
		t.Errorf("route not recorded: %q", got)
	}

	// Second run must be a no-op (idempotent).
	e.resetLog()
	e.run("addr_sync.sh")
	log = e.read("log")
	if strings.Contains(log, "addr add") || strings.Contains(log, "route replace") || strings.Contains(log, "route add") {
		t.Errorf("second run must not re-apply anything:\n%s", log)
	}

	// An address already present on the interface (e.g. installed by the
	// kernel itself or manually) is left alone, routes still get checked.
	e2 := newScriptEnv(t)
	e2.write("addrs", "    inet 10.147.17.5/24 brd 10.147.17.255 scope global ztabc12345\n")
	e2.write("net.env", "DEV=ztabc12345\nZT_ADDRS=10.147.17.5/24\nZT_ROUTES=10.20.30.0/24,10.147.17.1\n")
	e2.run("addr_sync.sh")
	log = e2.read("log")
	if strings.Contains(log, "addr add") {
		t.Errorf("existing address must not be re-added:\n%s", log)
	}
	if !strings.Contains(log, "route replace 10.20.30.0/24 via 10.147.17.1 dev ztabc12345") {
		t.Errorf("route missing:\n%s", log)
	}

	// Non-zt device or missing interface: nothing is touched.
	for _, dev := range []string{"eth0", "ztgone"} {
		e3 := newScriptEnv(t)
		e3.write("net.env", "DEV="+dev+"\nZT_ADDRS=10.147.17.5/24\nZT_ROUTES=10.20.30.0/24,10.147.17.1\n")
		e3.run("addr_sync.sh")
		log = e3.read("log")
		if strings.Contains(log, "addr add") || strings.Contains(log, "route replace") || strings.Contains(log, "route add") {
			t.Errorf("DEV=%s must not be touched:\n%s", dev, log)
		}
	}

	// Empty managed fields: only the show commands run.
	e4 := newScriptEnv(t)
	e4.write("net.env", "DEV=ztabc12345\nZT_ADDRS=\nZT_ROUTES=\n")
	e4.run("addr_sync.sh")
	log = e4.read("log")
	if strings.Contains(log, "addr add") || strings.Contains(log, "route replace") {
		t.Errorf("empty fields must not apply anything:\n%s", log)
	}
}

func TestPolicySyncScriptKeepsVia(t *testing.T) {
	e := newScriptEnv(t)
	sysnet := filepath.Join(e.state, "sysnet")
	if err := os.MkdirAll(filepath.Join(sysnet, "ztabc12345"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.write("net.env", "DEV=ztabc12345\n")
	e.write("routes",
		"10.147.17.0/24 dev ztabc12345 proto kernel scope link src 10.147.17.5\n"+
			"10.20.30.0/24 via 10.147.17.1 dev ztabc12345\n"+
			"192.168.5.192/26 via 10.147.17.2 dev ztabc12345\n")
	e.write("table", "10.99.0.0/16 dev ztabc12345\n")

	e.run("policy_sync.sh", "sync")
	log := e.read("log")
	for _, want := range []string{
		"route replace 10.20.30.0/24 via 10.147.17.1 dev ztabc12345 table 92",
		"route replace 192.168.5.192/26 via 10.147.17.2 dev ztabc12345 table 92",
		"route replace 10.147.17.0/24 dev ztabc12345 table 92",
		"route del 10.99.0.0/16 table 92",
		"rule add pref 41 iif br0 lookup 92",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
	table := e.read("table")
	if !strings.Contains(table, "10.20.30.0/24 via 10.147.17.1 dev ztabc12345") {
		t.Errorf("table 92 lost the gateway: %q", table)
	}
	if strings.Contains(table, "10.99.0.0/16") {
		t.Errorf("stale table entry was not removed: %q", table)
	}
	if got := len(lines(e.read("rules"))); got != 1 {
		t.Errorf("want exactly 1 rule, got %d: %q", got, e.read("rules"))
	}

	// Second sync must not add the rule again.
	e.run("policy_sync.sh", "sync")
	if got := len(lines(e.read("rules"))); got != 1 {
		t.Errorf("rule duplicated on second sync: %d", got)
	}

	// clean removes rule and table entries.
	e.run("policy_sync.sh", "clean")
	if r := strings.TrimSpace(e.read("rules")); r != "" {
		t.Errorf("rules not cleaned: %q", r)
	}
	if tb := strings.TrimSpace(e.read("table")); tb != "" {
		t.Errorf("table not cleaned: %q", tb)
	}
}
