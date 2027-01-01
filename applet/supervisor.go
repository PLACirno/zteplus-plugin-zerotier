package applet

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Options carries the runtime paths and network parameters handed over by the
// RPKG host (via bin/run.sh).
type Options struct {
	Listen     string
	DataDir    string
	RuntimeDir string
	LanIP      string
	LanBridge  string
	ZTBinary   string
	PkgDir     string
	Hooks      bool
}

// StatusSnapshot is what the web UI / API sees.
type StatusSnapshot struct {
	Running      bool          `json:"running"`
	Ready        bool          `json:"ready"`
	Address      string        `json:"address"`
	Online       bool          `json:"online"`
	Version      string        `json:"version"`
	Interface    string        `json:"interface"`
	PolicyActive bool          `json:"policy_active"`
	Networks     []ZTNetwork   `json:"networks"`
	PeerCount    int           `json:"peer_count"`
	Planet       *PlanetStatus `json:"planet,omitempty"`
	Settings     Settings      `json:"settings"`
	LastError    string        `json:"last_error"`
	Hint         string        `json:"hint"`
	UpdatedAt    string        `json:"updated_at"`
}

// App owns settings, the ZeroTier supervisor and the HTTP API.
type App struct {
	opt Options
	log *log.Logger

	// restartCh asks the supervisor to restart zerotier-one (used when the
	// private planet is restored to the built-in Earth roots: removing the
	// file is not detected by SyncPlanet).
	restartCh chan struct{}

	mu       sync.RWMutex
	settings Settings
	status   StatusSnapshot
}

// requestRestart wakes the supervisor so it restarts zerotier-one promptly.
func (a *App) requestRestart() {
	select {
	case a.restartCh <- struct{}{}:
	default:
	}
}

// NewApp loads persisted settings and prepares the initial status.
func NewApp(opt Options, logger *log.Logger) *App {
	if logger == nil {
		logger = log.New(os.Stderr, "zerotier: ", log.LstdFlags)
	}
	a := &App{opt: opt, log: logger, restartCh: make(chan struct{}, 1)}
	s, err := LoadSettings(opt.DataDir)
	if err != nil {
		logger.Printf("load settings failed, using defaults: %v", err)
		s = DefaultSettings()
	} else if _, statErr := os.Stat(SettingsPath(opt.DataDir)); os.IsNotExist(statErr) {
		if saveErr := SaveSettings(opt.DataDir, s); saveErr != nil {
			logger.Printf("cannot persist default settings: %v", saveErr)
		}
	}
	a.settings = s
	a.status = StatusSnapshot{Settings: s, Networks: []ZTNetwork{}}
	return a
}

// Settings returns a copy of the current settings.
func (a *App) Settings() Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	s := a.settings
	s.Networks = append([]string(nil), a.settings.Networks...)
	return s
}

// Snapshot returns a deep-enough copy of the current status.
func (a *App) Snapshot() StatusSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	st := a.status
	st.Settings = a.settings
	st.Settings.Networks = append([]string(nil), a.settings.Networks...)
	st.Networks = append([]ZTNetwork(nil), a.status.Networks...)
	return st
}

// UpdateSettings validates, persists and activates new settings.
func (a *App) UpdateSettings(in Settings) (Settings, error) {
	clean, err := in.Validated()
	if err != nil {
		return Settings{}, err
	}
	if err := SaveSettings(a.opt.DataDir, clean); err != nil {
		return Settings{}, err
	}
	a.mu.Lock()
	a.settings = clean
	a.status.Settings = clean
	a.mu.Unlock()
	return clean, nil
}

// Peers queries the kernel for its current peer table on demand
// (`zerotier-cli -j listpeers`) so the web UI can refresh node state without
// waiting for the supervisor's reconcile tick.
func (a *App) Peers(ctx context.Context) ([]ZTPeer, error) {
	home := filepath.Join(a.opt.DataDir, "zerotier-one")
	out, err := runZTCLI(ctx, a.opt.ZTBinary, home, 5*time.Second, "listpeers")
	if err != nil {
		return nil, fmt.Errorf("读取对端列表失败: %w", err)
	}
	peers, err := parseZTPeers(out)
	if err != nil {
		return nil, fmt.Errorf("解析对端列表失败: %w", err)
	}
	return peers, nil
}

func (a *App) setStatus(st StatusSnapshot) {
	a.mu.Lock()
	st.Settings = a.settings
	a.status = st
	a.mu.Unlock()
}

func nextBackoff(d time.Duration) time.Duration {
	if d <= 0 {
		d = time.Second
	}
	d *= 2
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

// Run is the supervisor main loop. It starts zerotier-one, keeps network
// membership in sync with settings, publishes runtime/net.env and invokes the
// plugin's own network hook scripts whenever the zt interface appears.
func (a *App) Run(ctx context.Context) {
	home := filepath.Join(a.opt.DataDir, "zerotier-one")
	if err := os.MkdirAll(home, 0o700); err != nil {
		a.setStatus(StatusSnapshot{Settings: a.Settings(), Networks: []ZTNetwork{}, Planet: a.buildPlanetStatus(home, false, ZTInfo{}), LastError: "创建数据目录失败: " + err.Error(), UpdatedAt: nowRFC3339()})
		a.log.Printf("mkdir %s: %v", home, err)
		return
	}
	if err := os.MkdirAll(a.opt.RuntimeDir, 0o755); err != nil {
		a.log.Printf("mkdir runtime %s: %v", a.opt.RuntimeDir, err)
	}

	var (
		proc          *exec.Cmd
		exitCh        chan error
		backoff       = time.Second
		lastStart     time.Time
		lastDev       string
		lastFlags     string
		lastPlanetErr string
		joinAttempts  = map[string]time.Time{}
	)

	stopChild := func() {
		if proc == nil || proc.Process == nil {
			proc, exitCh = nil, nil
			return
		}
		_ = proc.Process.Signal(syscall.SIGTERM)
		select {
		case <-exitCh:
		case <-time.After(4 * time.Second):
			_ = proc.Process.Kill()
			<-exitCh
		}
		proc, exitCh = nil, nil
	}

	// resetIface tears down what net_up.sh published for the zt interface.
	// Used whenever zerotier-one is about to be restarted or has exited: the
	// tap device goes away with the process, and the next interface (often
	// the same name) must trigger net_up.sh again to set per-interface sysctls
	// and hooks.
	resetIface := func() {
		if lastDev != "" {
			a.runHook(ctx, "net_down.sh")
			lastDev = ""
		}
		lastFlags = ""
		_ = os.Remove(filepath.Join(a.opt.RuntimeDir, "net.env"))
	}

	for {
		if ctx.Err() != nil {
			break
		}
		cur := a.Settings()

		// local.conf is rewritten on change; ZeroTier only reads it at start.
		changed, lerr := WriteLocalConf(home, cur)
		if lerr != nil {
			a.log.Printf("write local.conf: %v", lerr)
		}
		if changed && proc != nil && time.Since(lastStart) > 5*time.Second {
			a.log.Printf("local.conf changed; restarting zerotier-one")
			stopChild()
			resetIface()
			lastStart = time.Time{}
		}

		// Mirror the uploaded private planet (if any) into ZeroTier's home
		// directory. Like local.conf, the planet file is only read at start, so
		// any change requires a restart. A broken file is logged once per
		// distinct error to avoid spamming the log every tick.
		_, planetChanged, perr := SyncPlanet(a.opt.DataDir, home)
		if perr != nil {
			if perr.Error() != lastPlanetErr {
				a.log.Printf("sync planet: %v", perr)
				lastPlanetErr = perr.Error()
			}
		} else {
			lastPlanetErr = ""
		}
		if planetChanged && proc != nil {
			a.log.Printf("planet file changed; restarting zerotier-one")
			stopChild()
			resetIface()
			lastStart = time.Time{}
		}

		// Explicit restart request (restoring the official Earth roots removes
		// files instead of changing them, which SyncPlanet cannot detect).
		select {
		case <-a.restartCh:
			if proc != nil {
				a.log.Printf("restart requested; restarting zerotier-one")
				stopChild()
				resetIface()
				lastStart = time.Time{}
			}
		default:
		}

		if proc == nil && (lastStart.IsZero() || time.Since(lastStart) >= backoff) {
			cmd := exec.Command(a.opt.ZTBinary, fmt.Sprintf("-p%d", cur.PrimaryPort), home)
			cmd.Dir = home
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			cmd.SysProcAttr = childProcAttr()
			if err := cmd.Start(); err != nil {
				a.log.Printf("start zerotier-one: %v", err)
				a.setStatus(StatusSnapshot{Settings: cur, Networks: []ZTNetwork{}, Planet: a.buildPlanetStatus(home, false, ZTInfo{}), LastError: "启动 ZeroTier 失败: " + err.Error(), UpdatedAt: nowRFC3339()})
				lastStart = time.Now()
				backoff = nextBackoff(backoff)
			} else {
				proc = cmd
				exitCh = make(chan error, 1)
				go func(c *exec.Cmd, ch chan error) { ch <- c.Wait() }(cmd, exitCh)
				lastStart = time.Now()
				backoff = time.Second
				a.log.Printf("zerotier-one started pid=%d port=%d home=%s", cmd.Process.Pid, cur.PrimaryPort, home)
			}
		}

		if proc != nil {
			select {
			case werr := <-exitCh:
				a.log.Printf("zerotier-one exited: %v", werr)
				proc, exitCh = nil, nil
				lastStart = time.Now()
				backoff = nextBackoff(backoff)
				resetIface()
				a.setStatus(StatusSnapshot{Settings: cur, Networks: []ZTNetwork{}, Planet: a.buildPlanetStatus(home, false, ZTInfo{}), LastError: fmt.Sprintf("ZeroTier 进程退出，正在重试: %v", werr), UpdatedAt: nowRFC3339()})
			default:
				a.reconcile(ctx, home, cur, proc, &lastDev, &lastFlags, joinAttempts)
			}
		} else if !lastStart.IsZero() && time.Since(lastStart) >= backoff {
			// handled at the top of the next iteration; nothing else to do
		}

		wait := 2 * time.Second
		if proc == nil && !lastStart.IsZero() {
			if d := backoff - time.Since(lastStart); d > 0 && d < wait {
				wait = d
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}

	stopChild()
	_ = os.Remove(filepath.Join(a.opt.RuntimeDir, "net.env"))
}

func (a *App) reconcile(ctx context.Context, home string, cur Settings, proc *exec.Cmd, lastDev *string, lastFlags *string, joinAttempts map[string]time.Time) {
	now := nowRFC3339()

	// 1) Local API readiness. First start generates an identity (10–30 s).
	infoRaw, err := runZTCLI(ctx, a.opt.ZTBinary, home, 5*time.Second, "info")
	if err != nil {
		st := StatusSnapshot{
			Running: true, Ready: false, Settings: cur, Networks: []ZTNetwork{},
			Planet:    a.buildPlanetStatus(home, false, ZTInfo{}),
			Interface: *lastDev, Hint: "等待 ZeroTier 本地 API 就绪（首次启动生成设备身份可能需要 10–30 秒）",
			UpdatedAt: now,
		}
		a.setStatus(st)
		a.writeStatusTxt(st)
		return
	}
	info, err := parseZTInfo(infoRaw)
	if err != nil {
		a.log.Printf("parse info: %v", err)
	}

	// 2) Current networks.
	var nets []ZTNetwork
	if out, e := runZTCLI(ctx, a.opt.ZTBinary, home, 5*time.Second, "listnetworks"); e == nil {
		nets, _ = parseZTNetworks(out)
	} else {
		nets = []ZTNetwork{}
	}

	have := map[string]bool{}
	for _, n := range nets {
		id := strings.ToLower(n.ID)
		if id == "" {
			id = strings.ToLower(n.NWID)
		}
		if id != "" {
			have[id] = true
		}
	}
	desired := map[string]bool{}
	for _, id := range cur.Networks {
		desired[id] = true
	}
	var opErr string
	// Join desired networks not yet present.
	for _, id := range cur.Networks {
		if have[id] {
			continue
		}
		if t, ok := joinAttempts[id]; ok && time.Since(t) < 20*time.Second {
			continue
		}
		joinAttempts[id] = time.Now()
		if _, e := runZTCLI(ctx, a.opt.ZTBinary, home, 10*time.Second, "join", id); e != nil {
			opErr = "加入网络 " + id + " 失败: " + e.Error()
			a.log.Printf("%s", opErr)
		} else {
			a.log.Printf("joined network %s", id)
		}
	}
	// Leave networks that were removed from settings.
	for id := range have {
		if desired[id] {
			continue
		}
		if _, e := runZTCLI(ctx, a.opt.ZTBinary, home, 8*time.Second, "leave", id); e != nil {
			opErr = "离开网络 " + id + " 失败: " + e.Error()
			a.log.Printf("%s", opErr)
		} else {
			a.log.Printf("left network %s", id)
			delete(joinAttempts, id)
		}
	}

	// 3) Interface detection (authoritative: portDeviceName from networks).
	dev := ""
	for _, n := range nets {
		if n.PortDeviceName != "" {
			dev = n.PortDeviceName
			break
		}
	}

	// 4) Peer count (best effort).
	peers := 0
	if out, e := runZTCLI(ctx, a.opt.ZTBinary, home, 5*time.Second, "listpeers"); e == nil {
		if list, perr := parseZTPeers(out); perr == nil {
			peers = len(list)
		}
	}

	// 5) Publish net.env and drive hook scripts.
	flags := hookFlags(cur)
	var routeWarn []string
	switch {
	case dev != "" && dev != *lastDev:
		routeWarn = a.writeNetEnv(cur, dev, nets)
		if *lastDev != "" {
			// Interface changed: tear the previous rules down first.
			a.runHook(ctx, "net_down.sh")
		}
		a.runHook(ctx, "net_up.sh")
		*lastDev = dev
		*lastFlags = flags
		a.log.Printf("zt interface up: %s (lan_masq=%v lan_access_masq=%v policy=%v)", dev, cur.LanMasquerade, cur.LanAccessMasq, cur.PolicyRouting)
	case dev == "" && *lastDev != "":
		a.runHook(ctx, "net_down.sh")
		_ = os.Remove(filepath.Join(a.opt.RuntimeDir, "net.env"))
		*lastDev = ""
		*lastFlags = flags
		a.log.Printf("zt interface removed")
	case dev != "":
		routeWarn = a.writeNetEnv(cur, dev, nets)
		if flags != *lastFlags {
			// NAT / policy options changed: net_up.sh rebuilds every chain
			// idempotently (it also runs addr_sync.sh and policy_sync sync or
			// clean as needed).
			a.runHook(ctx, "net_up.sh")
			*lastFlags = flags
		} else {
			// Re-apply managed IPv4 addresses/routes every tick: the bundled
			// ZeroTier 1.4.6 kernel can silently skip them, and an interface
			// recreated under the same name (kernel restart) comes back
			// without them.
			a.runHook(ctx, "addr_sync.sh")
			if cur.PolicyRouting {
				a.runHook(ctx, "policy_sync.sh")
			}
		}
	}

	hint := ""
	switch {
	case len(cur.Networks) == 0:
		hint = "尚未配置网络：在上方填入 Network ID（16 位十六进制）并保存"
	case dev == "":
		hint = "已提交加入，等待网络配置下发并创建 zt 接口；私有网络需先在控制器中授权本设备"
	}
	if len(routeWarn) > 0 {
		w := "托管路由提示：" + strings.Join(routeWarn, "；")
		if hint == "" {
			hint = w
		} else {
			hint += "；" + w
		}
	}

	ps := a.buildPlanetStatus(home, true, info)
	if opErr == "" && ps.Configured && ps.Info != nil && !ps.Active {
		opErr = "私有 planet 未生效：内核当前仍使用官方根服务器（可能与该 planet 或 ZeroTier 1.4.6 内核不兼容）"
	}

	st := StatusSnapshot{
		Running:      true,
		Ready:        true,
		Address:      info.Address,
		Online:       info.Online,
		Version:      info.Version,
		Interface:    dev,
		PolicyActive: dev != "" && cur.PolicyRouting,
		Networks:     nets,
		PeerCount:    peers,
		Planet:       ps,
		LastError:    opErr,
		Hint:         hint,
		UpdatedAt:    now,
	}
	a.setStatus(st)
	a.writeStatusTxt(st)
}

// buildPlanetStatus merges the configured private planet (if any) with what
// the ZeroTier kernel reports in `info`. ready is false while the local API is
// not answering yet, in which case the kernel fields stay empty.
func (a *App) buildPlanetStatus(home string, ready bool, info ZTInfo) *PlanetStatus {
	ps := &PlanetStatus{}
	cfg, source, err := LoadPlanetInfo(a.opt.DataDir, home)
	if err != nil {
		ps.Configured = source != ""
		ps.Source = source
		ps.Error = err.Error()
	} else if cfg != nil {
		ps.Configured = true
		ps.Source = source
		ps.Info = cfg
	}
	if ready {
		ps.KernelWorldID = fmt.Sprintf("%016x", info.PlanetWorldID)
		ps.KernelTimestamp = info.PlanetWorldTimestamp
		ps.Active = ps.Configured && ps.Info != nil &&
			info.PlanetWorldID == ps.Info.worldID &&
			info.PlanetWorldTimestamp == ps.Info.Timestamp
	}
	return ps
}

// writeNetEnv publishes the hook environment (net.env) and returns warnings
// about managed routes that were intentionally not handed to addr_sync.sh.
func (a *App) writeNetEnv(s Settings, dev string, nets []ZTNetwork) []string {
	if a.opt.RuntimeDir == "" {
		return nil
	}
	policy := "0"
	if s.PolicyRouting {
		policy = "1"
	}
	masq := "0"
	if s.LanMasquerade {
		masq = "1"
	}
	accessMasq := "0"
	if s.LanAccessMasq {
		accessMasq = "1"
	}
	lan := lanCIDR(a.opt.LanIP)
	addrs := ztManagedAddrs(s, nets)
	routes, warnings := ztManagedRoutes(s, nets, addrs, lan)
	content := fmt.Sprintf("DEV=%s\nLAN_CIDR=%s\nLAN_MASQ=%s\nLAN_ACCESS_MASQ=%s\nZT_CIDRS=%s\nZT_ADDRS=%s\nZT_ROUTES=%s\nPOLICY=%s\n",
		dev, lan, masq, accessMasq, strings.Join(ztIPv4CIDRs(nets), ","), strings.Join(addrs, ","), strings.Join(routes, ";"), policy)
	p := filepath.Join(a.opt.RuntimeDir, "net.env")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		a.log.Printf("write net.env: %v", err)
		return warnings
	}
	if err := os.Rename(tmp, p); err != nil {
		a.log.Printf("rename net.env: %v", err)
	}
	return warnings
}

func (a *App) writeStatusTxt(st StatusSnapshot) {
	if a.opt.RuntimeDir == "" {
		return
	}
	var b strings.Builder
	b.WriteString("ZeroTier 组网状态\n")
	state := "未运行"
	if st.Running {
		if st.Ready {
			state = "运行中"
		} else {
			state = "启动中"
		}
	}
	fmt.Fprintf(&b, "  服务: %s\n", state)
	if st.Ready {
		fmt.Fprintf(&b, "  ZeroTier 地址: %s（在线: %v）\n", orDash(st.Address), st.Online)
		fmt.Fprintf(&b, "  内核版本: %s\n", orDash(st.Version))
	} else {
		b.WriteString("  ZeroTier 地址: 等待本地 API 就绪…\n")
	}
	fmt.Fprintf(&b, "  接口: %s\n", orDash(st.Interface))
	fmt.Fprintf(&b, "  策略路由: %s\n", onOff(st.PolicyActive))
	b.WriteString(planetStatusText(st.Planet))
	if len(st.Networks) == 0 {
		b.WriteString("  网络: （无）\n")
	} else {
		b.WriteString("  网络:\n")
		for _, n := range st.Networks {
			ip := "未分配"
			if len(n.AssignedAddresses) > 0 {
				ip = strings.Join(n.AssignedAddresses, ", ")
			}
			fmt.Fprintf(&b, "    - %s  %s  状态=%s  IP=%s\n", orDash(n.ID), orDash(n.Name), orDash(n.Status), ip)
		}
	}
	if st.Hint != "" {
		fmt.Fprintf(&b, "  提示: %s\n", st.Hint)
	}
	if st.LastError != "" {
		fmt.Fprintf(&b, "  最近错误: %s\n", st.LastError)
	}
	p := filepath.Join(a.opt.RuntimeDir, "status.txt")
	_ = os.WriteFile(p, []byte(b.String()), 0o600)
}

func (a *App) runHook(ctx context.Context, name string, args ...string) {
	if !a.opt.Hooks {
		return
	}
	script := filepath.Join(a.opt.PkgDir, "scripts", name)
	if _, err := os.Stat(script); err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	argv := append([]string{script}, args...)
	cmd := exec.CommandContext(cctx, "sh", argv...)
	cmd.Dir = a.opt.PkgDir
	cmd.Env = mergeEnv(os.Environ(), map[string]string{
		"RPKG_RUNTIME_DIR": a.opt.RuntimeDir,
		"RPKG_LAN_BRIDGE":  a.opt.LanBridge,
		"RPKG_LAN_IP":      a.opt.LanIP,
		"RPKG_PKG_DIR":     a.opt.PkgDir,
	})
	out, err := cmd.CombinedOutput()
	msg := strings.TrimSpace(string(out))
	if err != nil {
		a.log.Printf("hook %s %v failed: %v: %s", name, args, err, msg)
	} else if msg != "" {
		a.log.Printf("hook %s %v: %s", name, args, msg)
	}
}

// mergeEnv returns base with the given keys replaced (not duplicated).
func mergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if i := strings.IndexByte(kv, '='); i > 0 {
			if _, ok := overrides[kv[:i]]; ok {
				continue
			}
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

// hookFlags captures every setting that changes what net_up.sh renders, so the
// supervisor reruns the hook as soon as one of them is toggled.
func hookFlags(s Settings) string {
	return fmt.Sprintf("policy=%t,lan_masq=%t,lan_access_masq=%t", s.PolicyRouting, s.LanMasquerade, s.LanAccessMasq)
}

// ztIPv4CIDRs returns sorted, de-duplicated IPv4 network prefixes from the
// ZeroTier networks' assigned addresses (e.g. 192.168.195.123/24 ->
// 192.168.195.0/24). It scopes the zt->LAN SNAT rule to zt subnets only, so
// unrelated forwarded traffic is never masqueraded.
func ztIPv4CIDRs(nets []ZTNetwork) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range nets {
		for _, raw := range n.AssignedAddresses {
			_, ipnet, err := net.ParseCIDR(strings.TrimSpace(raw))
			if err != nil || ipnet.IP.To4() == nil {
				continue
			}
			ones, _ := ipnet.Mask.Size()
			if ones < 8 {
				continue
			}
			s := ipnet.String()
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

// lanCIDR derives the /24 LAN prefix from RPKG_LAN_IP (e.g. 192.168.5.1 ->
// 192.168.5.0/24). Returns "" when the address is not IPv4.
func lanCIDR(ip string) string {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return ""
	}
	v4 := parsed.To4()
	if v4 == nil {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// planetStatusText renders the root-server state for status.txt.
func planetStatusText(ps *PlanetStatus) string {
	if ps == nil {
		return ""
	}
	var b strings.Builder
	switch {
	case ps.Error != "":
		fmt.Fprintf(&b, "  根服务器: 私有 Planet 配置错误: %s\n", ps.Error)
	case ps.Configured && ps.Info != nil:
		state := "等待内核重启"
		if ps.Active {
			state = "已生效"
		} else if ps.KernelWorldID != "" {
			state = "未生效（内核仍为官方 Earth）"
		}
		fmt.Fprintf(&b, "  根服务器: 私有 Planet（world=%s，ts=%d，%s）\n", ps.Info.WorldID, ps.Info.Timestamp, state)
		for _, r := range ps.Info.Roots {
			eps := strings.Join(r.Endpoints, ", ")
			if eps == "" {
				eps = "（无稳定端点）"
			}
			fmt.Fprintf(&b, "    - root %s  %s\n", r.Address, eps)
		}
	default:
		if ps.KernelWorldID != "" {
			fmt.Fprintf(&b, "  根服务器: 官方 Earth（planetWorldId=%s）\n", ps.KernelWorldID)
		} else {
			b.WriteString("  根服务器: 官方 Earth\n")
		}
	}
	return b.String()
}

func onOff(b bool) string {
	if b {
		return "已启用"
	}
	return "未启用"
}
