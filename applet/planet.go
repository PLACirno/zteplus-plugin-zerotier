package applet

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// ZeroTier World ("planet"/"moon") binary format constants. The layout is the
// same in ZeroTier One 1.4.x (bundled kernel) and 1.16.x; see node/World.hpp
// (ZT_WORLD_MAX_ROOTS, ZT_WORLD_MAX_STABLE_ENDPOINTS_PER_ROOT) and
// node/InetAddress.hpp. All integers are big-endian.
const (
	planetMaxSize            = 64 << 10 // hard cap for an uploaded planet file
	worldTypePlanet          = 1
	worldTypeMoon            = 2
	worldMaxRoots            = 4
	worldMaxEndpointsPerRoot = 32

	worldHeaderLen   = 1 + 8 + 8 + 64 + 96 // type, id, timestamp, updatesMustBeSignedBy, signature
	identityAddrLen  = 5                   // ZT_ADDRESS_LENGTH
	identityPubKey   = 64                  // C25519/Ed25519 public key set
	identityTypeC255 = 0                   // only C25519/Ed25519 identities are supported by standard builds
)

// The World id/timestamp of the official Earth planet compiled into the
// bundled ZeroTier One 1.4.6 kernel (bin/zerotier-one, SHA-256 pinned in
// tools/zerotier-one.sha256). ZeroTier writes the active planet back to
// ${home}/planet on every start, so an Earth-identical file there simply means
// "no private planet"; anything else found there was placed manually.
const (
	earthWorldID        uint64 = 0x0000000008eac90a
	earthWorldTimestamp uint64 = 1567546725497
)

// PlanetRoot is one root server entry inside a World.
type PlanetRoot struct {
	Address   string   `json:"address"`   // 10 hex digits, ZeroTier identity address
	Endpoints []string `json:"endpoints"` // "ip/port" or "[ipv6]/port"
}

// PlanetInfo is the parsed, displayable view of a planet file.
type PlanetInfo struct {
	Type      int          `json:"type"`
	WorldID   string       `json:"world_id"`  // 16 hex digits
	Timestamp uint64       `json:"timestamp"` // milliseconds since the Unix epoch
	Roots     []PlanetRoot `json:"roots"`
	Size      int          `json:"size"`

	worldID uint64 // numeric form, used for comparisons
}

// PlanetStatus describes the private-planet configuration and what the
// ZeroTier kernel is actually using (from `zerotier-cli -j info`).
type PlanetStatus struct {
	Configured      bool        `json:"configured"` // a private planet is in place
	Source          string      `json:"source,omitempty"`
	Info            *PlanetInfo `json:"info,omitempty"`
	Error           string      `json:"error,omitempty"`
	KernelWorldID   string      `json:"kernel_world_id,omitempty"`
	KernelTimestamp uint64      `json:"kernel_timestamp,omitempty"`
	Active          bool        `json:"active"` // kernel is running the private planet
}

// planetCursor is a bounds-checked reader over a planet buffer.
type planetCursor struct {
	b []byte
	p int
}

func (c *planetCursor) take(n int) ([]byte, bool) {
	if n < 0 || c.p+n > len(c.b) {
		return nil, false
	}
	v := c.b[c.p : c.p+n]
	c.p += n
	return v, true
}

func (c *planetCursor) u8() (byte, bool) {
	v, ok := c.take(1)
	if !ok {
		return 0, false
	}
	return v[0], true
}

// ParsePlanet parses and structurally validates a ZeroTier planet (World)
// file. The file is produced by ZeroTier's mkworld/mkmoonworld tools. No
// cryptographic signature check is done here: the deployed planet file is the
// trust anchor itself, and the kernel's reported planetWorldId/Timestamp is
// what confirms it actually loaded.
func ParsePlanet(b []byte) (*PlanetInfo, error) {
	if len(b) == 0 {
		return nil, errors.New("planet 文件为空")
	}
	if len(b) > planetMaxSize {
		return nil, fmt.Errorf("planet 文件过大（%d 字节，上限 %d）", len(b), planetMaxSize)
	}
	if len(b) < worldHeaderLen+1 {
		return nil, errors.New("planet 文件不完整（比 World 头部还短）")
	}
	switch b[0] {
	case worldTypePlanet:
	case worldTypeMoon:
		return nil, errors.New("这是 moon 文件（World 类型 2），不是 planet")
	default:
		return nil, fmt.Errorf("不是 ZeroTier planet 文件（World 类型 %d）", b[0])
	}

	info := &PlanetInfo{
		Type:    int(b[0]),
		Size:    len(b),
		Roots:   []PlanetRoot{},
		worldID: binary.BigEndian.Uint64(b[1:9]),
	}
	info.WorldID = fmt.Sprintf("%016x", info.worldID)
	info.Timestamp = binary.BigEndian.Uint64(b[9:17])

	c := &planetCursor{b: b, p: worldHeaderLen}
	nRoots, _ := c.u8()
	if nRoots == 0 {
		return nil, errors.New("planet 不含任何 root 服务器")
	}
	if int(nRoots) > worldMaxRoots {
		return nil, fmt.Errorf("planet 的 root 数量 %d 超过 ZeroTier 上限 %d，1.4.6 内核无法加载", nRoots, worldMaxRoots)
	}

	for i := 0; i < int(nRoots); i++ {
		// Identity: 5-byte address, 1-byte type (0 = C25519/Ed25519),
		// 64-byte public key set, 1-byte private key length (must be 0 in a planet).
		addr, ok := c.take(identityAddrLen)
		if !ok {
			return nil, fmt.Errorf("planet 第 %d 个 root 的身份数据被截断", i+1)
		}
		itype, ok := c.u8()
		if !ok {
			return nil, fmt.Errorf("planet 第 %d 个 root 的身份数据被截断", i+1)
		}
		if itype != identityTypeC255 {
			return nil, fmt.Errorf("planet 第 %d 个 root 的身份类型 %d 不受支持（仅支持 C25519/Ed25519 类型 0）", i+1, itype)
		}
		if _, ok := c.take(identityPubKey); !ok {
			return nil, fmt.Errorf("planet 第 %d 个 root 的公钥被截断", i+1)
		}
		privLen, ok := c.u8()
		if !ok {
			return nil, fmt.Errorf("planet 第 %d 个 root 的身份数据被截断", i+1)
		}
		if privLen != 0 {
			return nil, fmt.Errorf("planet 第 %d 个 root 含有私钥数据（%d 字节），拒绝加载", i+1, privLen)
		}

		nEps, ok := c.u8()
		if !ok {
			return nil, fmt.Errorf("planet 第 %d 个 root 的端点数量被截断", i+1)
		}
		if int(nEps) > worldMaxEndpointsPerRoot {
			return nil, fmt.Errorf("planet 第 %d 个 root 的端点数量 %d 超过 ZeroTier 上限 %d", i+1, nEps, worldMaxEndpointsPerRoot)
		}
		root := PlanetRoot{Address: hex.EncodeToString(addr), Endpoints: make([]string, 0, nEps)}
		for j := 0; j < int(nEps); j++ {
			ep, err := parsePlanetEndpoint(c)
			if err != nil {
				return nil, fmt.Errorf("planet 第 %d 个 root 的第 %d 个端点: %v", i+1, j+1, err)
			}
			if ep != "" {
				root.Endpoints = append(root.Endpoints, ep)
			}
		}
		info.Roots = append(info.Roots, root)
	}

	if c.p != len(b) {
		return nil, fmt.Errorf("planet 文件在 World 之后还有 %d 字节多余数据，可能已损坏或不是 planet", len(b)-c.p)
	}
	return info, nil
}

// parsePlanetEndpoint decodes one InetAddress (see node/InetAddress.hpp).
// Unknown-but-accepted types are skipped (empty string) exactly like the kernel
// deserializer does; an empty (type 0) endpoint yields "".
func parsePlanetEndpoint(c *planetCursor) (string, error) {
	t, ok := c.u8()
	if !ok {
		return "", errors.New("被截断")
	}
	switch t {
	case 0x00:
		return "", nil
	case 0x01, 0x02:
		// Ethernet / Bluetooth addresses: accepted by the kernel but meaningless
		// as roots; skip 6 bytes.
		if _, ok := c.take(6); !ok {
			return "", errors.New("被截断")
		}
		return "", nil
	case 0x03:
		// Other address type: 16-bit length followed by the payload.
		l, ok := c.take(2)
		if !ok {
			return "", errors.New("被截断")
		}
		n := int(binary.BigEndian.Uint16(l))
		if _, ok := c.take(n); !ok {
			return "", errors.New("被截断")
		}
		return "", nil
	case 0x04:
		raw, ok := c.take(4 + 2)
		if !ok {
			return "", errors.New("IPv4 端点被截断")
		}
		port := binary.BigEndian.Uint16(raw[4:6])
		return fmt.Sprintf("%s/%d", net.IP(raw[:4]).String(), port), nil
	case 0x06:
		raw, ok := c.take(16 + 2)
		if !ok {
			return "", errors.New("IPv6 端点被截断")
		}
		port := binary.BigEndian.Uint16(raw[16:18])
		return fmt.Sprintf("[%s]/%d", net.IP(raw[:16]).String(), port), nil
	default:
		return "", fmt.Errorf("不支持的端点类型 0x%02x", t)
	}
}

// PlanetPath returns the uploaded private planet under the plugin data dir
// (the source of truth managed by the controller).
func PlanetPath(dataDir string) string {
	return filepath.Join(dataDir, "planet")
}

// PlanetHomePath returns the file ZeroTier One reads at startup (${home}/planet).
func PlanetHomePath(home string) string {
	return filepath.Join(home, "planet")
}

// SavePlanet validates b and stores it as the uploaded private planet.
func SavePlanet(dataDir string, b []byte) (*PlanetInfo, error) {
	info, err := ParsePlanet(b)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	p := PlanetPath(dataDir)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return info, nil
}

// SyncPlanet copies the uploaded planet from dataDir into ZeroTier's home
// directory (the kernel only reads it at startup). It returns the parsed info
// and whether the file ZeroTier reads changed, which requires a zerotier-one
// restart. With no uploaded planet it is a no-op (a planet placed manually in
// the home directory is left alone).
func SyncPlanet(dataDir, home string) (*PlanetInfo, bool, error) {
	b, err := os.ReadFile(PlanetPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	info, err := ParsePlanet(b)
	if err != nil {
		return nil, false, err
	}
	dst := PlanetHomePath(home)
	if old, rerr := os.ReadFile(dst); rerr == nil && bytes.Equal(old, b) {
		return info, false, nil
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return info, false, err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return info, false, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return info, false, err
	}
	return info, true, nil
}

// RemovePlanet deletes both the uploaded copy and ZeroTier's home copy so the
// kernel falls back to its built-in Earth roots on the next start. It reports
// whether anything was removed (which requires a restart).
func RemovePlanet(dataDir, home string) (bool, error) {
	changed := false
	for _, p := range []string{PlanetPath(dataDir), PlanetHomePath(home)} {
		err := os.Remove(p)
		if err == nil {
			changed = true
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return changed, err
		}
	}
	return changed, nil
}

// LoadPlanetInfo reports the private planet currently configured for this
// install. Source is "upload" for a planet saved through the panel and
// "manual" for a non-Earth planet file found directly in ZeroTier's home
// directory. Returns (nil, "", nil) when no private planet is configured
// (including when ZeroTier's own Earth copy is the only file present).
func LoadPlanetInfo(dataDir, home string) (*PlanetInfo, string, error) {
	b, err := os.ReadFile(PlanetPath(dataDir))
	if err == nil {
		info, perr := ParsePlanet(b)
		if perr != nil {
			return nil, "upload", perr
		}
		return info, "upload", nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, "upload", err
	}

	b, err = os.ReadFile(PlanetHomePath(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "manual", err
	}
	info, perr := ParsePlanet(b)
	if perr != nil {
		return nil, "manual", perr
	}
	if info.worldID == earthWorldID && info.Timestamp == earthWorldTimestamp {
		return nil, "", nil
	}
	return info, "manual", nil
}
