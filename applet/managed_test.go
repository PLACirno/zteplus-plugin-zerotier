package applet

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func strptr(s string) *string { return &s }

func route(target string, via *string) ZTRoute {
	return ZTRoute{Target: target, Via: via}
}

func TestZtManagedAddrs(t *testing.T) {
	nets := []ZTNetwork{
		{
			AllowManaged: true,
			AssignedAddresses: []string{
				"10.147.17.5/24",
				"10.147.17.5/24", // duplicate
				"fd00:1234::1/64",
				"8.8.8.8/32",     // global, needs allowGlobal
				"127.0.0.1/8",    // loopback
				"169.254.1.1/16", // link-local
				"224.0.0.1/4",    // multicast
				"0.0.0.0/0",      // default
				"not-an-address",
				"192.168.195.123/24",
			},
		},
	}
	s := DefaultSettings() // allowManaged=true, allowGlobal=false
	got := ztManagedAddrs(s, nets)
	want := []string{"10.147.17.5/24", "192.168.195.123/24"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ztManagedAddrs = %v, want %v", got, want)
	}

	// allowGlobal (plugin setting) admits the public address.
	s.AllowGlobal = true
	got = ztManagedAddrs(s, nets)
	want = []string{"10.147.17.5/24", "192.168.195.123/24", "8.8.8.8/32"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("with allowGlobal = %v, want %v", got, want)
	}

	// Per-network allowManaged=false skips the whole network.
	off := []ZTNetwork{{AllowManaged: false, AssignedAddresses: []string{"10.0.0.5/24"}}}
	if got := ztManagedAddrs(DefaultSettings(), off); len(got) != 0 {
		t.Fatalf("per-network allowManaged=false must skip: %v", got)
	}

	// Global plugin allowManaged=false skips everything.
	s = DefaultSettings()
	s.AllowManaged = false
	if got := ztManagedAddrs(s, nets); len(got) != 0 {
		t.Fatalf("plugin allowManaged=false must skip: %v", got)
	}

	// Per-network allowGlobal=true admits the public address too.
	perNet := []ZTNetwork{{AllowManaged: true, AllowGlobal: true, AssignedAddresses: []string{"8.8.8.8/32"}}}
	if got := ztManagedAddrs(DefaultSettings(), perNet); !reflect.DeepEqual(got, []string{"8.8.8.8/32"}) {
		t.Fatalf("per-network allowGlobal = %v", got)
	}
}

func TestZtManagedRoutes(t *testing.T) {
	addrs := []string{"10.147.17.5/24"}
	nets := []ZTNetwork{
		{
			AllowManaged: true,
			Routes: []ZTRoute{
				route("10.147.17.0/24", nil),                     // on-link, implied by the address
				route("10.20.30.0/24", strptr("10.147.17.1")),    // ok
				route("10.20.30.0/24", strptr("10.147.17.1")),    // duplicate
				route("192.168.5.192/26", strptr("10.147.17.2")), // overlaps LAN 192.168.5.0/24
				route("10.9.0.0/16", strptr("8.8.8.8")),          // gateway not on the zt subnet
				route("203.0.113.0/24", strptr("10.147.17.1")),   // global, needs allowGlobal
				route("0.0.0.0/0", strptr("10.147.17.1")),        // default route: never installed by fallback
				route("2001:db8::/64", strptr("10.147.17.1")),    // IPv6 ignored
			},
		},
	}
	s := DefaultSettings()
	routes, warnings := ztManagedRoutes(s, nets, addrs, "192.168.5.0/24")
	if want := []string{"10.20.30.0/24,10.147.17.1"}; !reflect.DeepEqual(routes, want) {
		t.Fatalf("routes = %v, want %v", routes, want)
	}
	joined := strings.Join(warnings, "\n")
	for _, want := range []string{
		"192.168.5.192/26 与 LAN 网段 192.168.5.0/24 冲突",
		"10.9.0.0/16 的网关 8.8.8.8 不在已分配的 ZeroTier 网段内",
		"203.0.113.0/24 的地址范围未被允许",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings missing %q:\n%s", want, joined)
		}
	}
	if len(warnings) != 3 {
		t.Errorf("want 3 warnings, got %d: %v", len(warnings), warnings)
	}
	// Default route and on-link route must never produce warnings.
	if strings.Contains(joined, "0.0.0.0/0") || strings.Contains(joined, "10.147.17.0/24") {
		t.Errorf("unexpected warning for skipped on-link/default route: %v", warnings)
	}

	// allowGlobal admits the public target; LAN conflict check is skipped when
	// the LAN prefix is unknown ("").
	s.AllowGlobal = true
	routes, warnings = ztManagedRoutes(s, nets, addrs, "")
	want := []string{"10.20.30.0/24,10.147.17.1", "192.168.5.192/26,10.147.17.2", "203.0.113.0/24,10.147.17.1"}
	if !reflect.DeepEqual(routes, want) {
		t.Fatalf("allowGlobal routes = %v, want %v", routes, want)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "10.9.0.0/16") {
		t.Fatalf("allowGlobal warnings = %v", warnings)
	}

	// Nothing managed / allowManaged off -> nothing to do.
	if r, w := ztManagedRoutes(DefaultSettings(), []ZTNetwork{{AllowManaged: false, Routes: nets[0].Routes}}, addrs, ""); len(r) != 0 || len(w) != 0 {
		t.Fatalf("allowManaged=false must yield nothing: %v %v", r, w)
	}
}

func TestCIDROverlap(t *testing.T) {
	cidr := func(s string) *net.IPNet {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatalf("parse %s: %v", s, err)
		}
		return n
	}
	lan := cidr("192.168.5.0/24")
	sub := cidr("192.168.5.192/26")
	other := cidr("10.20.30.0/24")
	super := cidr("192.168.0.0/16")
	if !cidrOverlap(lan, sub) || !cidrOverlap(sub, lan) {
		t.Error("192.168.5.192/26 must overlap 192.168.5.0/24")
	}
	if !cidrOverlap(lan, super) || !cidrOverlap(super, lan) {
		t.Error("192.168.5.0/24 must overlap 192.168.0.0/16")
	}
	if cidrOverlap(lan, other) {
		t.Error("disjoint networks must not overlap")
	}
	if cidrOverlap(lan, nil) || cidrOverlap(nil, lan) {
		t.Error("nil must not overlap")
	}
}

func TestWriteNetEnvManagedAndWarnings(t *testing.T) {
	app := newTestApp(t)
	nets := []ZTNetwork{
		{
			ID:                "8056c2e21c000001",
			AllowManaged:      true,
			AssignedAddresses: []string{"10.147.17.5/24"},
			Routes: []ZTRoute{
				route("10.147.17.0/24", nil),
				route("10.20.30.0/24", strptr("10.147.17.1")),
				route("192.168.5.192/26", strptr("10.147.17.2")),
			},
		},
	}
	warnings := app.writeNetEnv(DefaultSettings(), "ztabc12345", nets)
	raw, err := os.ReadFile(filepath.Join(app.opt.RuntimeDir, "net.env"))
	if err != nil {
		t.Fatalf("read net.env: %v", err)
	}
	env := string(raw)
	for _, want := range []string{
		"DEV=ztabc12345\n",
		"LAN_CIDR=192.168.5.0/24\n",
		"ZT_CIDRS=10.147.17.0/24\n",
		"ZT_ADDRS=10.147.17.5/24\n",
		"ZT_ROUTES=10.20.30.0/24,10.147.17.1\n",
		"POLICY=1\n",
	} {
		if !strings.Contains(env, want) {
			t.Errorf("net.env missing %q:\n%s", want, env)
		}
	}
	if strings.Contains(env, "192.168.5.192") {
		t.Errorf("conflicting LAN route must not be published:\n%s", env)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "冲突") {
		t.Fatalf("warnings = %v", warnings)
	}

	// allow_managed=false empties ZT_ADDRS / ZT_ROUTES.
	s := DefaultSettings()
	s.AllowManaged = false
	if w := app.writeNetEnv(s, "ztabc12345", nets); len(w) != 0 {
		t.Errorf("allowManaged=false warnings = %v", w)
	}
	raw, _ = os.ReadFile(filepath.Join(app.opt.RuntimeDir, "net.env"))
	env = string(raw)
	if !strings.Contains(env, "ZT_ADDRS=\n") || !strings.Contains(env, "ZT_ROUTES=\n") {
		t.Errorf("allowManaged=false must clear managed fields:\n%s", env)
	}
}
