package applet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// ZTInfo mirrors `zerotier-cli -j info`.
type ZTInfo struct {
	Address string `json:"address"`
	Version string `json:"version"`
	Online  bool   `json:"online"`
	TCPFall bool   `json:"tcpFallbackActive"`
	// PlanetWorldID / PlanetWorldTimestamp identify the World ("planet") the
	// kernel is actually running. Private planets often keep the official
	// Earth world id and only differ in the timestamp, so both must match.
	PlanetWorldID        uint64 `json:"planetWorldId"`
	PlanetWorldTimestamp uint64 `json:"planetWorldTimestamp"`
}

// ZTRoute mirrors one entry of a network's managed routes.
type ZTRoute struct {
	Target string  `json:"target"`
	Via    *string `json:"via"`
}

// ZTNetwork mirrors one entry of `zerotier-cli -j listnetworks`.
type ZTNetwork struct {
	ID                string    `json:"id"`
	NWID              string    `json:"nwid"`
	Name              string    `json:"name"`
	Status            string    `json:"status"`
	Type              string    `json:"type"`
	MAC               string    `json:"mac"`
	AssignedAddresses []string  `json:"assignedAddresses"`
	Routes            []ZTRoute `json:"routes"`
	PortDeviceName    string    `json:"portDeviceName"`
	AllowManaged      bool      `json:"allowManaged"`
	AllowGlobal       bool      `json:"allowGlobal"`
	AllowDefault      bool      `json:"allowDefault"`
	AllowDNS          bool      `json:"allowDNS"`
	Bridge            bool      `json:"bridge"`
	BroadcastEnabled  bool      `json:"broadcastEnabled"`
}

// ZTPeerPath mirrors one path entry of `zerotier-cli -j listpeers`.
type ZTPeerPath struct {
	Address     string `json:"address"`
	Active      bool   `json:"active"`
	Preferred   bool   `json:"preferred"`
	LastSend    uint64 `json:"lastSend"`
	LastReceive uint64 `json:"lastReceive"`
}

// ZTPeer mirrors one entry of `zerotier-cli -j listpeers`. ZeroTier 1.4.6
// exposes the peer table globally (role PLANET for root servers, LEAF for
// nodes connected to this device); it is not broken down per network.
type ZTPeer struct {
	Address      string       `json:"address"`
	Role         string       `json:"role"`
	Version      string       `json:"version"`
	VersionMajor *int         `json:"versionMajor"`
	VersionMinor *int         `json:"versionMinor"`
	VersionRev   *int         `json:"versionRev"`
	Latency      int          `json:"latency"`
	Paths        []ZTPeerPath `json:"paths"`
	LastSend     uint64       `json:"lastSend"`
	LastReceive  uint64       `json:"lastReceive"`
}

// ZTPeerView is one row of the `zerotier-cli peers` table:
//
//	<ztaddr> <ver> <role> <lat> <link> <lastTX> <lastRX> <path>
//
// The CLI derives these from the same /peer JSON: ver is
// versionMajor.versionMinor.versionRev, link is DIRECT when the peer has a
// preferred path (otherwise RELAY), and lastTX/lastRX are milliseconds since
// the preferred path's lastSend/lastReceive (measured on the router clock).
type ZTPeerView struct {
	Address string `json:"address"`
	Version string `json:"version"`
	Role    string `json:"role"`
	Latency int    `json:"latency"`
	Link    string `json:"link"`
	LastTX  int64  `json:"last_tx"`
	LastRX  int64  `json:"last_rx"`
	Path    string `json:"path"`
}

// BuildZTPeerViews converts parsed peers into CLI-style table rows using nowMs
// as the current time for lastTX/lastRX. RELAY rows (no preferred path) report
// -1 for lastTX/lastRX and "-" for path, matching zerotier-cli peers output.
func BuildZTPeerViews(peers []ZTPeer, nowMs int64) []ZTPeerView {
	views := make([]ZTPeerView, 0, len(peers))
	for _, p := range peers {
		v := ZTPeerView{
			Address: p.Address,
			Version: peerVersionString(p),
			Role:    p.Role,
			Latency: p.Latency,
			Link:    "RELAY",
			LastTX:  -1,
			LastRX:  -1,
			Path:    "-",
		}
		if v.Address == "" {
			v.Address = "-"
		}
		if v.Role == "" {
			v.Role = "-"
		}
		for _, path := range p.Paths {
			if !path.Preferred {
				continue
			}
			v.Link = "DIRECT"
			if path.Address != "" {
				v.Path = path.Address
			}
			v.LastTX = elapsedMs(nowMs, path.LastSend)
			v.LastRX = elapsedMs(nowMs, path.LastReceive)
			break
		}
		views = append(views, v)
	}
	return views
}

// peerVersionString mirrors the bundled 1.4.6 CLI: numerically formatted
// major.minor.rev when versionMajor is known, otherwise "-" (with a fallback
// to the plain version string for builds that only report that).
func peerVersionString(p ZTPeer) string {
	if p.VersionMajor != nil && *p.VersionMajor >= 0 {
		minor, rev := 0, 0
		if p.VersionMinor != nil {
			minor = *p.VersionMinor
		}
		if p.VersionRev != nil {
			rev = *p.VersionRev
		}
		return fmt.Sprintf("%d.%d.%d", *p.VersionMajor, minor, rev)
	}
	if p.Version != "" {
		return p.Version
	}
	return "-"
}

func elapsedMs(nowMs int64, ts uint64) int64 {
	if ts == 0 {
		return 0
	}
	d := nowMs - int64(ts)
	if d < 0 {
		return 0
	}
	return d
}

func parseZTInfo(b []byte) (ZTInfo, error) {
	var info ZTInfo
	err := json.Unmarshal(b, &info)
	return info, err
}

// parseZTPeers decodes `zerotier-cli -j listpeers`. The result is sorted for
// stable display: root servers first, then leaf peers, connected paths before
// stale ones, lower latency first.
func parseZTPeers(b []byte) ([]ZTPeer, error) {
	var peers []ZTPeer
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return []ZTPeer{}, nil
	}
	if err := json.Unmarshal(trimmed, &peers); err != nil {
		return nil, err
	}
	if peers == nil {
		peers = []ZTPeer{}
	}
	for i := range peers {
		peers[i].Role = strings.ToUpper(strings.TrimSpace(peers[i].Role))
		if peers[i].Paths == nil {
			peers[i].Paths = []ZTPeerPath{}
		}
	}
	sort.SliceStable(peers, func(i, j int) bool {
		a, b := peers[i], peers[j]
		if ra, rb := peerRoleRank(a.Role), peerRoleRank(b.Role); ra != rb {
			return ra < rb
		}
		if ca, cb := peerConnected(a), peerConnected(b); ca != cb {
			return ca
		}
		if a.Latency != b.Latency {
			// Unknown latency is reported as a negative number; push it last.
			if a.Latency < 0 {
				return false
			}
			if b.Latency < 0 {
				return true
			}
			return a.Latency < b.Latency
		}
		return a.Address < b.Address
	})
	return peers, nil
}

func peerRoleRank(role string) int {
	switch role {
	case "PLANET":
		return 0
	case "LEAF":
		return 1
	default:
		return 2
	}
}

func peerConnected(p ZTPeer) bool {
	for _, path := range p.Paths {
		if path.Preferred && path.Active {
			return true
		}
	}
	for _, path := range p.Paths {
		if path.Active {
			return true
		}
	}
	return false
}

func parseZTNetworks(b []byte) ([]ZTNetwork, error) {
	var nets []ZTNetwork
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		// Older builds may emit an empty body or a plain-text notice when no
		// networks are configured; treat that as an empty list.
		return []ZTNetwork{}, nil
	}
	if err := json.Unmarshal(trimmed, &nets); err != nil {
		return nil, err
	}
	if nets == nil {
		nets = []ZTNetwork{}
	}
	return nets, nil
}

// runZTCLI invokes the ZeroTier one binary in its zerotier-cli personality.
// The binary dispatches on argv[0], so we set Args[0] accordingly while
// exec'ing the real path (no symlink needed inside the package).
func runZTCLI(ctx context.Context, ztBin, home string, timeout time.Duration, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	full := append([]string{"-j", "-D" + home}, args...)
	cmd := exec.CommandContext(cctx, ztBin, full...)
	cmd.Args[0] = "zerotier-cli"
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg != "" {
			return out.Bytes(), fmt.Errorf("%v: %s", err, msg)
		}
		return out.Bytes(), err
	}
	return out.Bytes(), nil
}
