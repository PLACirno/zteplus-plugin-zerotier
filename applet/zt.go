package applet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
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

func parseZTInfo(b []byte) (ZTInfo, error) {
	var info ZTInfo
	err := json.Unmarshal(b, &info)
	return info, err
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
