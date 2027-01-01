# zteplus-plugin-zerotier

面向 **ZTEPlus（RPKG v1）** 的 ZeroTier 异地组网插件（v0.1.2 新增：私服 planet 上传、托管 IPv4 地址/路由兜底、网络条目展开查看托管路由与 peers 表格并手动刷新、planet 时间戳标明时区；v0.1.1 已在 BE7200 Max / SR7420 完成首次真机验证，v0.1.2 新增功能均已在 ZTE BE7200Pro+ 上实测通过，详见 [docs/VERIFICATION.md](docs/VERIFICATION.md)）。
基于官方 [ZeroTier One](https://github.com/zerotier/ZeroTierOne) 静态内核（aarch64，v1.4.6 static-binaries），
由 Go 控制器（纯标准库）托管配置、加入/离开网络与状态页；
以 `privileged: true` 运行，只做接口级转发（`zt*` 与 `ZTEPLUS_PLUG_ZEROTIER_*` 链），保留原厂 FFE 硬件加速。

> 目标机型：ZTEPlus 完整版 ARM64 且 `/Plugin` 空间充足的机型（如 BE7200 Max / SR7420、BE5100 系列、BE6800 Pro+、BE7200 Pro+ 等）。
> Lite 单槽（ARMv5 / ≤32 MiB RAM）与 256M 紧凑档不建议使用（需实测）。

## 目录结构

| 路径 | 说明 |
|---|---|
| `manifest.json` | RPKG 清单：`kind: service`、`arch: arm64`、`privileged: true`、`net_up`/`net_down`、`stop`、`web_ui.auto_port`、`healthcheck`、`mcp.expose_status` |
| `bin/run.sh` | 宿主入口：在 `/Plugin` 为 noexec 时把可执行文件暂存到 tmpfs，然后 `exec` 控制器 |
| `bin/zerotier-one` | 官方 ZeroTier One v1.4.6 静态 aarch64 内核（未修改，SHA-256 见 `tools/zerotier-one.sha256`） |
| `bin/zteplus-zerotier` | Go 控制器（构建产物，不入库；`pack.sh` 交叉编译 `linux/arm64`） |
| `applet/` | 控制器源码：配置校验与 `local.conf` 渲染、私服 planet 解析/同步（`planet.go`）、ZeroTier 进程守护与网络同步、HTTP API、内嵌 Web 页面 |
| `scripts/net_up.sh` | 宿主 `net_up` 钩子：`zt*` 接口级转发、`ZTEPLUS_PLUG_ZEROTIER_{IN,FWD,NAT}` 链（含 `zt→LAN` 与可选 `LAN→zt` 两种源地址伪装）、调用策略路由 |
| `scripts/net_down.sh` | `net_down` 钩子：清理链、策略路由与 `br0_fwd` 归属；幂等 |
| `scripts/cleanup.sh` | `stop` 钩子（手动停止与崩溃清理都会执行）：转调 `net_down.sh` |
| `scripts/policy_sync.sh` | 把 `zt*` 上的路由镜像到专用表 **92**，加 `pref 41 iif br0 lookup 92` 规则，解决原厂双 WAN fwmark 策略路由抢占 LAN 流量 |
| `scripts/addr_sync.sh` | 兜底把托管 IPv4 地址与带网关的托管路由写到 `zt*`（ZeroTier 1.4.6 内核 netlink 漏下发时用系统 `ip` 幂等补齐；`net_up.sh` 与每轮 reconcile 都会调用） |
| `scripts/br0_fwd.sh` | 与 WireGuard / Tailscale / EasyTier 共享的 `br0/forwarding` 快照与恢复（owner: `zerotier`） |
| `scripts/status.sh` | 面板 `actions.status`：输出控制器写入的中文状态摘要 |
| `tools/verify_rpkg.py` | 离线 RPKG 校验器（零依赖，来自官方 MIT 插件仓库） |
| `pack.sh` | 测试 → 交叉编译 → 校验内核 SHA-256 → 打包 `.rpkg` → 离线校验 |

## 工作原理

1. **控制器**（`bin/zteplus-zerotier`）启动后写入 `${RPKG_DATA_DIR}/zerotier-one/local.conf`，前台拉起
   `zerotier-one -p<port> <home>`（`Pdeathsig` 保证控制器退出时内核随之退出）。
2. 每 2 秒经 `zerotier-cli`（通过 `argv[0]=zerotier-cli` 复用同一二进制，无需符号链接）读取
   `info` / `listnetworks` / `listpeers`；按 `settings.json` 自动 `join` / `leave` 网络。
   面板的已加入网络条目可点击展开（v0.1.2，已在 ZTE BE7200Pro+ 实测）：显示网络属性、托管路由与对端（peers）表格，列与 `zerotier-cli peers` 一致：
   `ztaddr / ver / role / lat / link / lastTX / lastRX / path`（`link` 为 `DIRECT` 或 `RELAY`，`lastTX/lastRX` 为距上次收发的毫秒数，取首选路径）。
   展开时以及点「刷新」时由 `GET /api/peers` 现场调用内核 `listpeers` 取最新状态；ZeroTier 1.4.6 的 peers 为内核全局列表（PLANET 根服务器 + LEAF 节点），不区分单个网络。
3. 网络被授权且下发配置后，ZeroTier 创建 `zt*` 接口；控制器写入 `${RPKG_RUNTIME_DIR}/net.env` 并执行
   `scripts/net_up.sh`，之后周期性执行 `scripts/addr_sync.sh` 与 `scripts/policy_sync.sh`；接口消失或进程退出时执行 `net_down.sh`。
   - **托管地址/路由兜底（v0.1.2，已在 ZTE BE7200Pro+ 实测）**：解决“控制器已分配托管 IP/路由但接口上不生效”的问题。
     - **现象**：`listnetworks` 显示 `assignedAddresses=172.x/24` 与托管路由且 `allowManaged=true`，但 `ip addr show dev zt*` 只有
       `link/ether` 没有 `inet`、`ip route show dev zt*` 为空，路由器和同网络对端互 ping 不通；手工 `ip addr add <地址>/24 dev zt*` 后立即恢复。
     - **根因**：捆绑的 ZeroTier 1.4.6 内核用自带 RTNETLINK 代码安装托管 IP 与路由，添加前要先按接口名查进程内 `_interfaces` 缓存；
       该固件上新创建的 zt tap 未进入缓存，`addAddress` / `addRoute` 被静默跳过（错误只在 `ZT_TRACE` 编译时输出），而 OneService 仍把地址
       记入已下发列表、不会重试，于是托管地址/路由“不能生效”。
     - **解决**：控制器把 `listnetworks` 的 `assignedAddresses` 与带网关的托管路由写入 `net.env` 的 `ZT_ADDRS` / `ZT_ROUTES`，
       `addr_sync.sh` 在 `net_up.sh` 与每轮 reconcile 中用系统 `ip addr add` / `ip route replace` 幂等补齐（已有就跳过，不影响内核自己装好的情况）；
       `policy_sync.sh` 同步表 92 时保留 `via`，LAN 客户端也能经网关访问对端网段。兜底只处理 IPv4，遵循 `allowManaged`/`allowGlobal`；
       默认路由、与 LAN 网段冲突、网关不在已分配 ZeroTier 网段内、地址范围未被允许的托管路由会被跳过并在面板顶部提示。
4. **路由**：ZeroTier 托管路由进入主路由表（路由本身默认由 ZeroTier 管理）；LAN 设备访问对端网段时，
   由表 92 + `pref 41 iif br0 lookup 92` 在双 WAN 策略路由（通常 pref 50/51）之前查表；表中无命中即回落原厂路由，
   普通 WAN 流量仍走 FFE 加速。
5. **NAT 与「局域网访问」的对应关系**（`ZTEPLUS_PLUG_ZEROTIER_NAT` 链挂在 `POSTROUTING` 首位）：
   - **外网 ZeroTier 设备 → 局域网设备**（`lan_access_masq`，默认**开启**）：
     `-s <zt 网段> -o br0 -j MASQUERADE`。等价于 OpenWrt 在 ZeroTier/LAN 区域开启「IP 动态伪装」——
     LAN 设备看到的源地址是路由器 LAN IP，回包必然交给路由器，不依赖 LAN 设备自身的网关设置或对远端网段的防火墙策略。
     规则只匹配 ZeroTier 下发的网段且出接口为 LAN 网桥，不会影响其他转发流量与路由器自身流量。
   - **局域网设备 → 对端网段**（`lan_masquerade`，默认关闭）：
     `-s <LAN 网段> -o zt* -j MASQUERADE`（可选，对端没有回程路由时再开）。
   - 两种伪装均只针对 IPv4；IPv6 仍按路由与转发处理，未做 NAT66。
6. **安全边界**：
   - 不改全局 `/proc/sys/net/ipv4/ip_forward`（原厂保持 0 以保 FFE），只对 `zt*` 与 `br0` 做接口级设置；
   - 只创建/清理 `ZTEPLUS_PLUG_ZEROTIER_*` 链与 `zt+` 跳转；
   - `allowManaged` / `allowGlobal` / `allowDefault` / `allowDNS` 均可控：默认 `allowManaged=true`、其余 `false`，
     避免 ZeroTier 接管默认出口或 DNS（与 ZTEPlus 加密 DNS 冲突）；
   - 控制面仅监听 `127.0.0.1:${RPKG_ADMIN_PORT}`，默认 `9993` 仅作为 ZeroTier UDP 端口与本地 API 端口，可由界面修改。

## 私服 Planet（自建根服务器）

ZeroTier One 1.4.6 内核在每次启动时会读取 `<home>/planet`，存在即替换内置的官方 Earth 根（见上游 `node/Topology.cpp` 构造函数），无需改二进制、`-U` 参数或 `local.conf`。插件在此基础上提供面板化管理（**已在 ZTE BE7200Pro+ 上实测**：上传 → 内核重启生效 → 状态「已生效」→ 恢复官方 Earth）：

- **上传**：面板「根服务器（Planet）」选择 planet 文件 → **上传并应用**（`POST /api/planet`，请求体为 planet 原始字节，上限 64 KiB）。
  控制器先做结构校验（World 类型必须为 planet、root ≤ 4、每 root 端点 ≤ 32、C25519 身份），通过后原子写入
  `${RPKG_DATA_DIR}/planet`；随后每轮把该文件同步到 `${RPKG_DATA_DIR}/zerotier-one/planet`，内容变化时自动重启 `zerotier-one`。
- **生效校验**：内核重启后，控制器把 `zerotier-cli -j info` 返回的 `planetWorldId` **和** `planetWorldTimestamp` 与上传的 planet
  同时比对才算「已生效」。私服 planet 常沿用 Earth 的 world id（`0000000008eac90a`）而只改时间戳和签名，所以两个字段都要对；
  若不一致（文件与 1.4.6 内核不兼容而被静默回退官方 Earth），状态卡会显示「未生效」并在页面顶部报错。
- **恢复官方**：**恢复官方 Earth**（`DELETE /api/planet`）会删除 `${RPKG_DATA_DIR}/planet` 与 `<home>/planet` 并自动重启内核。
  内核回到内置 Earth 后会把 Earth 写回 `<home>/planet`，这是 ZeroTier 的正常行为，不会被误判为私服 planet。
- **手工方式**：也可把 planet 直接放到 `${RPKG_DATA_DIR}/zerotier-one/planet` 后重启插件；面板「私有 planet 来源」会显示「手工放置」，
  同样纳入生效校验，并可用「恢复官方 Earth」清除。
- 私服 planet 加载失败时内核会**静默**回退官方 Earth，因此请以上述 `planetWorldId`/`planetWorldTimestamp` 比对结果为准。
- **关于 planet 时间戳（已在 ZTE BE7200Pro+ 面板实测）**：面板显示的 `planetWorldTimestamp` / 私有 planet 时间戳来自 planet 文件头（第 9–17 字节）记录的世界更新时间
  （Unix 毫秒，按浏览器本地时区显示并标注时区，如 `UTC+8`），**不是上传时间**。很多私服 planet 生成工具沿用旧版官方模板，时间戳会停留在
  2019-08-30 18:55:49 UTC（`1567191349589`，即北京时间 2019-08-31 02:55:49）；只要它与内核报告的 `planetWorldTimestamp` 一致，就说明内核已正确加载该 planet。
- 切换根服务器后加入网络的方式不变（仍填 16 位 Network ID），但网络控制器需自行搭建（ztncui / zero-ui 等），
  并在其中授权本机 ZeroTier 地址；界面中的“ZeroTier Central”仅作泛指。

## 构建与打包

需要：Go ≥ 1.24、Python ≥ 3.9、Git Bash（Windows）或 Linux shell。`xz` 非必需。

```bash
# Windows Git Bash（Go 工具链路径按本机环境替换）
GO_BIN="/path/to/go/bin/go.exe" ./pack.sh

# Linux / macOS / CI
./pack.sh
# 产物：dist/zteplus-plugin-zerotier-arm64.rpkg（未签名，可本地导入）
```

当前产物：约 **3.36 MiB**（展开 8.08 MiB，13 个文件），`tools/verify_rpkg.py` 与主仓官方
`go run ./cmd/rpkg lint` 均通过（`valid: true`；仅“未签名安装包”“申请高权限”两条预期告警）。

`pack.sh` 依次执行：`go vet ./...`、`go test ./...`、`GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w"`、
校验 `bin/zerotier-one` 的 SHA-256（缺失时自动从官方下载地址拉取 1.4.6 static-binaries 并校验）、
按固定 USTAR 布局与固定 mtime 打包（可复现）、`tools/verify_rpkg.py --in` 离线校验。

## 真机验证状态

2026-12-31 在 **BE7200 Max / SR7420**（ZTEPlus 2.4.3，Linux 5.4.196）完成首次上机验证：
插件启动健康、`zt*` 接口拿到托管地址、UDP 9993 控制面建链、`ip rule` 的 `pref 41 iif br0 lookup 92` 生效、
`ZTEPLUS_PLUG_ZEROTIER_{IN,FWD}` 挂链计数增长、同网络主机 ping 通、FFE 无溢出/丢包。
详见 [docs/VERIFICATION.md](docs/VERIFICATION.md)（记录已省略真实 IP / MAC / 网络 ID 等敏感信息）。

2027-01-01 在 **ZTE BE7200Pro+** 上完成 v0.1.2 新增功能的真机验证，均已通过：
私服 planet 上传/生效/恢复、托管 IPv4 地址与路由兜底（`ip addr show dev zt*` 出现 `inet`、表 92 含 `via`）、
网络条目展开查看托管路由与 peers 表格并手动刷新、planet 时间戳时区标注。

v0.1.1 在此基础上增加 `zt→LAN` 源地址伪装（`lan_access_masq`，默认开启），尚未上机复验。
尚未覆盖：ZeroTier 客户端经路由器访问其后的 LAN 主机、`stop` 后的清理复位、重启自启、LAN→对端网段。
首次安装仍请保留 SSH 兜底，并准备 `ZTEPlus-Tool` 救援（全局禁启插件 / 恢复原厂直连）。

## 安装（面板）

1. 先按项目 README 完成原厂冷备（`ZTEPlus-Tool`）。
2. 打开 ZTEPlus 面板 → **插件** → **导入 `.rpkg`** → 选择 `dist/zteplus-plugin-zerotier-arm64.rpkg`。
   未签名本地包会标注 `unsigned`，属正常状态。
3. 启动插件 → 打开 **ZeroTier** 页面 → 填入 Network ID（每行一个，16 位十六进制）→ **保存并应用**。
4. 首次启动会生成设备身份（约 10–30 秒），状态卡出现 `ZeroTier 地址` 后到
   [ZeroTier Central](https://my.zerotier.com/) 或自建控制器对该节点勾选 **Authorize**。
5. 私服根服务器（可选）：在「根服务器（Planet）」上传私服 planet 文件并应用，状态显示「私有 Planet（已生效）」即完成切换；
   详见上文「私服 Planet（自建根服务器）」。
6. 外网设备访问家里局域网：在 ZeroTier Central（或自建控制器）的 Managed Routes 中添加家里 LAN 网段（如 `192.168.5.0/24`），
   Via 填本机 ZeroTier 地址；面板中保持「外部 ZeroTier 设备访问局域网时做源地址伪装（zt→LAN SNAT）」开启（默认开，v0.1.1 起）。

## 真机验证清单（首次上机必做）

```sh
# 1) 进程与接口
ps w | grep -E 'zerotier-one|zteplus-zerotier'
ip link show | grep zt
cat /proc/sys/net/ipv4/conf/zt*/forwarding        # 期望 1
cat /proc/sys/net/ipv4/conf/br0/forwarding        # 插件启动后应为 1，停止后恢复原值
# 2) 规则与路由
iptables -t filter -S ZTEPLUS_PLUG_ZEROTIER_IN
iptables -t filter -S ZTEPLUS_PLUG_ZEROTIER_FWD
iptables -t nat -S ZTEPLUS_PLUG_ZEROTIER_NAT     # 含 -s <zt网段> -o br0 -j MASQUERADE（lan_access_masq 开启时）
ip addr show dev zt*                             # 应含 inet <分配的托管地址>/24
ip route show dev zt*                            # 应含托管路由（带 via 的保留网关）
ip rule show | grep 'iif br0 lookup 92'
ip route show table 92                           # 与 zt 设备上的路由一致（含 via）
# 3) 状态与日志
cat /var/run/zteplus/.../status.txt  # 或面板「查看组网状态」动作
zerotier-cli -D<data-dir>/zerotier-one info
# 私服 planet 生效后：status.txt 含「根服务器: 私有 Planet（…已生效）」，且 info 的
# planetWorldId / planetWorldTimestamp 与上传的 planet 一致；listpeers 应出现私服 root
# 4) 连通性：ZTEPlus 面板内网探测或 LAN 终端 ping 对端 ZT IP / 对端网段
```

停止插件后复查：三条 `ZTEPLUS_PLUG_ZEROTIER_*` 链应消失、`ip rule` 无 `pref 41`、`br0/forwarding` 恢复原值。

## 已知限制 / 待办

- **真机验证仍不完整**：启动、建链、策略路由与挂链已实测通过；`stop` 清理、重启自启、外网客户端访问 LAN 网段待复验，见 [docs/VERIFICATION.md](docs/VERIFICATION.md)。首次安装请保留 SSH 兜底，并准备 `ZTEPlus-Tool` 救援。
- **v0.1.1 新增的 `zt→LAN` 源地址伪装（`lan_access_masq`）尚未上机实测**：请在面板更新后按验证清单确认 `ZTEPLUS_PLUG_ZEROTIER_NAT` 链出现对应 `MASQUERADE` 规则，并用外网 ZeroTier 客户端实测 LAN 主机。
- `zt→LAN` 伪装只覆盖 IPv4；IPv6 依赖路由与局域网设备自身防火墙。
- 托管地址/路由兜底（`addr_sync.sh`）只覆盖 IPv4；IPv6 托管地址与路由不做兜底。`policy_sync.sh` 镜像带网关路由时保留 `via`（v0.1.2 起），LAN 客户端才能经网关访问对端网段。
- 内核使用 **1.4.6 官方静态二进制**（2.42 MiB，`DT_NEEDED=0`）。官方最新 1.16.2 的 arm64 包为动态链接
  （依赖 `/lib/ld-linux-aarch64.so.1`、libstdc++、openssl），未确认与原厂固件兼容，故未默认捆绑；
  如验证可用，可在 `bin/zerotier-one` 替换并更新 `tools/zerotier-one.sha256`。
- 私服 planet 仅支持 **planet** 文件（World 类型 1）；moon 文件会被拒绝。与 1.4.6 内核同格式：root ≤ 4、每 root 稳定端点 ≤ 32、
  root 身份须为 C25519/Ed25519；控制器不验签（上传的文件本身即信任锚），加载结果以内核回读的 `planetWorldId`/`planetWorldTimestamp` 为准。
- **v0.1.2 私服 planet 上传已在 ZTE BE7200Pro+ 真机实测通过**：状态卡显示「私有 Planet（已生效）」且 `listpeers` 出现私服 root，「恢复官方 Earth」可切回官方根；控制器逻辑同时有本地合成内核输出与真实私服 planet 验证。
- **v0.1.2 托管地址/路由兜底（`addr_sync.sh`）与 `policy_sync.sh` 保留 `via` 已在 ZTE BE7200Pro+ 真机实测通过**：`ip addr show dev zt*` 出现 `inet`、`ip route show dev zt*` 与 `ip route show table 92` 含 `via`，对端互通；脚本逻辑另有伪 `ip` 单测覆盖。
- **v0.1.2 网络条目展开 / 对端刷新（`/api/peers`）与 planet 时间戳时区标注已在 ZTE BE7200Pro+ 真机面板实测通过**：展开网络条目可看到与 `zerotier-cli peers` 同列的 PLANET/LEAF 对端并点「刷新」更新状态，planet 时间戳带 `UTC+8` 时区标注；本地另有伪 `zerotier-cli` 接口与页面验证。
- 策略路由表 **92 / pref 41** 为预留值（EasyTier 使用 40/91），不要与其他插件冲突。
- `LAN_CIDR` 由 `RPKG_LAN_IP` 按 `/24` 推导；非 `/24` 掩码需改为从宿主 SDK 获取（当前骨架未接 SDK）。
- 未接 `host_api`（notify / summary:write）；`mcp.expose_status` 仅暴露只读诊断。
- 未包含 ZeroTier 网络控制器（controller）功能，仅作节点（client）使用。

## 许可

- 插件代码：MIT（见 `LICENSE`）。
- 捆绑的 `bin/zerotier-one`：ZeroTier One v1.4.6 官方未修改静态二进制，ZeroTier, Inc. 版权所有，
  适用 ZeroTier BSL 1.1（Change Date: 2026-01-01，此后按 Apache-2.0）；详见 `THIRD_PARTY_LICENSES.txt`。
