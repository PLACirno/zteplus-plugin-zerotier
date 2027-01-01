package applet

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

// ZeroTier One 1.4.6 installs managed IPv4 addresses and routes through its own
// RTNETLINK code, which resolves the interface by name from an in-process
// cache. On some firmwares that cache misses the freshly created zt tap, and
// the kernel silently skips the address/route (and never retries). The helpers
// here derive the same values from `zerotier-cli -j listnetworks` so the plugin
// can apply them itself (see scripts/addr_sync.sh).
//
// Only IPv4 is handled, matching the rest of this plugin.

// ipv4ScopeAllowed mirrors ZeroTier's checkIfManagedIsAllowed() scope rules for
// IPv4: private-ish ranges are always allowed, public ones need allowGlobal,
// and non-unicast ranges are never allowed.
func ipv4ScopeAllowed(ip net.IP, allowGlobal bool) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	switch {
	case v4[0] == 0, v4[0] == 127, v4[0] >= 224:
		return false
	case v4[0] == 169 && v4[1] == 254: // link-local
		return false
	case v4[0] == 10: // 10.0.0.0/8
		return true
	case v4[0] == 172 && v4[1]&0xf0 == 16: // 172.16.0.0/12
		return true
	case v4[0] == 192 && v4[1] == 168: // 192.168.0.0/16
		return true
	case v4[0] == 100 && v4[1]&0xc0 == 64: // 100.64.0.0/10 (CGNAT)
		return true
	}
	return allowGlobal
}

// ztManagedAddrs returns the sorted, de-duplicated IPv4 assigned addresses
// (with prefix, e.g. "10.147.17.5/24") that should exist on the zt interface.
// It honours allowManaged / allowGlobal from both the plugin settings and the
// per-network settings reported by the kernel.
func ztManagedAddrs(s Settings, nets []ZTNetwork) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, n := range nets {
		if !s.AllowManaged || !n.AllowManaged {
			continue
		}
		allowGlobal := s.AllowGlobal || n.AllowGlobal
		for _, raw := range n.AssignedAddresses {
			ip, ipnet, err := net.ParseCIDR(strings.TrimSpace(raw))
			if err != nil || ip.To4() == nil {
				continue
			}
			ones, _ := ipnet.Mask.Size()
			if ones < 1 || ones > 32 {
				continue
			}
			if !ipv4ScopeAllowed(ip, allowGlobal) {
				continue
			}
			a := fmt.Sprintf("%s/%d", ip.To4().String(), ones)
			if !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
	}
	sort.Strings(out)
	return out
}

// cidrOverlap reports whether two IPv4 CIDRs intersect.
func cidrOverlap(a, b *net.IPNet) bool {
	if a == nil || b == nil {
		return false
	}
	ai, bi := a.IP.To4(), b.IP.To4()
	if ai == nil || bi == nil {
		return false
	}
	return a.Contains(bi) || b.Contains(ai)
}

// ztManagedRoutes returns the IPv4 managed routes the plugin should install
// itself, each encoded as "target,via" (e.g. "10.20.30.0/24,10.147.17.1"),
// sorted and de-duplicated. Routes the fallback deliberately does not install
// are explained in warnings:
//
//   - on-link routes (no via) are implied by the assigned address;
//   - the default route (0.0.0.0/0) is never installed by the fallback;
//   - targets outside the allowed scope (public ranges need allowGlobal);
//   - gateways that are not inside one of the assigned zt subnets;
//   - targets overlapping the router's LAN subnet (would hijack LAN traffic).
func ztManagedRoutes(s Settings, nets []ZTNetwork, addrs []string, lanCIDR string) (routes []string, warnings []string) {
	routes = []string{}
	warnings = []string{}

	var ztNets []*net.IPNet
	for _, a := range addrs {
		if _, ipnet, err := net.ParseCIDR(a); err == nil {
			ztNets = append(ztNets, ipnet)
		}
	}
	var lanNet *net.IPNet
	if lanCIDR != "" {
		if _, ipnet, err := net.ParseCIDR(lanCIDR); err == nil {
			lanNet = ipnet
		}
	}

	seen := map[string]bool{}
	warnSeen := map[string]bool{}
	addWarn := func(w string) {
		if !warnSeen[w] {
			warnSeen[w] = true
			warnings = append(warnings, w)
		}
	}

	for _, n := range nets {
		if !s.AllowManaged || !n.AllowManaged {
			continue
		}
		allowGlobal := s.AllowGlobal || n.AllowGlobal
		for _, r := range n.Routes {
			_, targetNet, err := net.ParseCIDR(strings.TrimSpace(r.Target))
			if err != nil || targetNet.IP.To4() == nil {
				continue
			}
			ones, _ := targetNet.Mask.Size()
			if ones == 0 { // default route: never installed by the fallback
				continue
			}
			via := ""
			if r.Via != nil {
				via = strings.TrimSpace(*r.Via)
			}
			if via == "" { // on-link route, implied by the assigned address
				continue
			}
			viaIP := net.ParseIP(via)
			if viaIP == nil || viaIP.To4() == nil {
				continue
			}
			target := targetNet.String()
			if !ipv4ScopeAllowed(targetNet.IP, allowGlobal) {
				addWarn(fmt.Sprintf("托管路由 %s 的地址范围未被允许，已跳过", target))
				continue
			}
			onLink := false
			for _, zn := range ztNets {
				if zn.Contains(viaIP.To4()) {
					onLink = true
					break
				}
			}
			if !onLink {
				addWarn(fmt.Sprintf("托管路由 %s 的网关 %s 不在已分配的 ZeroTier 网段内，已跳过", target, viaIP.To4().String()))
				continue
			}
			if lanNet != nil && cidrOverlap(targetNet, lanNet) {
				addWarn(fmt.Sprintf("托管路由 %s 与 LAN 网段 %s 冲突，已跳过", target, lanNet.String()))
				continue
			}
			entry := target + "," + viaIP.To4().String()
			if !seen[entry] {
				seen[entry] = true
				routes = append(routes, entry)
			}
		}
	}
	sort.Strings(routes)
	return routes, warnings
}
