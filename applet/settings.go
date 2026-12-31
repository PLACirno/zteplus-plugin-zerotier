package applet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Settings is the persisted, user-editable plugin configuration
// (${RPKG_DATA_DIR}/settings.json).
type Settings struct {
	// Networks is the list of 16-hex-digit ZeroTier network IDs to join.
	Networks []string `json:"networks"`
	// PrimaryPort is both the ZeroTier UDP transport port and the local
	// JSON API port (zerotier-one -p<port>). Default 9993.
	PrimaryPort int `json:"primary_port"`
	// AllowManaged lets the network controller assign managed IPs/routes.
	AllowManaged bool `json:"allow_managed"`
	// AllowGlobal permits globally routable managed IPs.
	AllowGlobal bool `json:"allow_global"`
	// AllowDefault permits a managed default route (takes over the egress).
	AllowDefault bool `json:"allow_default"`
	// AllowDNS lets the network push DNS settings (off by default; router DNS
	// is owned by ZTEPlus / stock firmware).
	AllowDNS bool `json:"allow_dns"`
	// LanMasquerade SNATs LAN-sourced traffic leaving through the zt device so
	// remote peers do not need a return route to the home LAN.
	LanMasquerade bool `json:"lan_masquerade"`
	// LanAccessMasq SNATs ZeroTier peer traffic entering zt* and leaving for
	// the LAN bridge, so LAN devices always reply through the router. This is
	// the OpenWrt "masquerade on the ZeroTier/LAN zone" equivalent that lets
	// external ZeroTier clients reach LAN devices reliably.
	LanAccessMasq bool `json:"lan_access_masq"`
	// PolicyRouting mirrors the routes currently installed on the zt device
	// into a dedicated table (92) with "iif br0" rule pref 41, so LAN clients
	// can reach peer networks despite stock dual-WAN fwmark routing.
	PolicyRouting bool `json:"policy_routing"`
}

var nwidRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// DefaultSettings returns the safe baseline used for a fresh install.
func DefaultSettings() Settings {
	return Settings{
		Networks:      []string{},
		PrimaryPort:   9993,
		AllowManaged:  true,
		LanAccessMasq: true,
		PolicyRouting: true,
	}
}

// Validated normalizes and range-checks the settings.
func (s Settings) Validated() (Settings, error) {
	out := s
	if out.PrimaryPort == 0 {
		out.PrimaryPort = 9993
	}
	if out.PrimaryPort < 1024 || out.PrimaryPort > 65535 {
		return out, errors.New("端口需在 1024–65535 之间")
	}
	seen := make(map[string]bool, len(s.Networks))
	list := make([]string, 0, len(s.Networks))
	for _, raw := range s.Networks {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" {
			continue
		}
		if !nwidRe.MatchString(id) {
			return out, fmt.Errorf("网络 ID 格式无效（需 16 位十六进制）：%q", raw)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		list = append(list, id)
	}
	if len(list) > 16 {
		return out, errors.New("最多支持 16 个网络")
	}
	out.Networks = list
	return out, nil
}

// SettingsPath returns the settings file location under dataDir.
func SettingsPath(dataDir string) string {
	return filepath.Join(dataDir, "settings.json")
}

// LoadSettings reads settings.json, returning defaults when absent.
func LoadSettings(dataDir string) (Settings, error) {
	b, err := os.ReadFile(SettingsPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return DefaultSettings(), nil
	}
	if err != nil {
		return DefaultSettings(), err
	}
	s := DefaultSettings()
	if err := json.Unmarshal(b, &s); err != nil {
		return DefaultSettings(), err
	}
	return s.Validated()
}

// SaveSettings atomically persists settings.json with mode 0600.
func SaveSettings(dataDir string, s Settings) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	p := SettingsPath(dataDir)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

type localConf struct {
	Settings localConfSettings `json:"settings"`
}

type localConfSettings struct {
	PrimaryPort        int  `json:"primaryPort"`
	PortMappingEnabled bool `json:"portMappingEnabled"`
	AllowManaged       bool `json:"allowManaged"`
	AllowGlobal        bool `json:"allowGlobal"`
	AllowDefault       bool `json:"allowDefault"`
	AllowDNS           bool `json:"allowDNS"`
}

// RenderLocalConf renders ZeroTier's ${home}/local.conf for the settings.
// Only widely supported keys are written so both 1.4.x and 1.16.x parse it.
func RenderLocalConf(s Settings) ([]byte, error) {
	cfg := localConf{Settings: localConfSettings{
		PrimaryPort:        s.PrimaryPort,
		PortMappingEnabled: true,
		AllowManaged:       s.AllowManaged,
		AllowGlobal:        s.AllowGlobal,
		AllowDefault:       s.AllowDefault,
		AllowDNS:           s.AllowDNS,
	}}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// WriteLocalConf writes ${home}/local.conf when its content changed.
// It reports whether a change happened (which requires a ZeroTier restart).
func WriteLocalConf(home string, s Settings) (bool, error) {
	b, err := RenderLocalConf(s)
	if err != nil {
		return false, err
	}
	p := filepath.Join(home, "local.conf")
	if old, e := os.ReadFile(p); e == nil && bytes.Equal(old, b) {
		return false, nil
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return false, err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, p); err != nil {
		return false, err
	}
	return true, nil
}
