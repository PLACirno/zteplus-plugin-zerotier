# 真机验证记录

> 本文件只记录可公开的脱敏结果：不包含真实 IP 地址、MAC、ZeroTier Network ID、主机名、根服务器地址等敏感信息。

## 2026-12-31 · BE7200 Max / SR7420（首次上机）

**环境**

| 项目 | 值 |
|---|---|
| 宿主 | ZTEPlus 2.4.3（build `155be8a`），运行模式 `bypass` |
| 内核 | Linux 5.4.196，aarch64，1 GiB RAM |
| 插件 | `zerotier` v0.1.0，未签名本地包（`unsigned`），`privileged: true` |

**已验证**

| 检查项 | 结果 |
|---|---|
| 插件状态 | `running: true`，`health_state: healthy`，`autostart: true`，`crash_count: 0`，cgroup 生效 |
| 内存占用 | 插件 cgroup 约 13 MB / 上限 96 MB；`/Plugin` 剩余约 49.5 MiB（底线 2.5 MiB）；占用约 9.0 MB |
| 进程 | 控制器 RSS 约 12.6 MB；`zerotier-one` 内核 RSS 约 6.0 MB |
| `zt` 接口 | 已创建，并成功分配网络托管地址（/24） |
| 控制面 | ZeroTier 内核已通过 UDP 9993 与根服务器建立连接 |
| 策略路由 | `ip rule` 存在 `41: from all iif br0 lookup 92`；原厂默认路由与策略规则未受影响 |
| 防火墙挂链 | `INPUT` 第 1 条按 `zt+` 跳 `ZTEPLUS_PLUG_ZEROTIER_IN`，`FORWARD` 第 1 条跳 `ZTEPLUS_PLUG_ZEROTIER_FWD`；两条计数随流量增长 |
| 端到端连通 | 同一 ZeroTier 网络内的 LAN 主机 ping 路由器 ZeroTier 地址：5/5 通，0% 丢包；首包约 300 ms（建直连），之后稳定 3–5 ms |
| 设备发现 | 宿主设备列表已将 `zt*` 接口上的成员标记为在线设备 |
| FFE 硬件加速 | 保持开启，`overflow_count: 0`，`dropped: 0`，无异常 |
| 整机健康 | `router_doctor` overall `ok`，外网 / DNS / 存储正常，`issues: 0` |

**尚未覆盖 / 待复验**

1. **ZeroTier 客户端 → 路由器后的 LAN 主机转发**：需要在 ZeroTier Central 为网络添加 LAN 网段的 Managed Route（Via 填路由器 ZeroTier 地址），再用外网设备实测。
2. **`stop` 清理**：停止插件后三条 `ZTEPLUS_PLUG_ZEROTIER_*` 链应消失、`pref 41` 规则应移除、`br0/forwarding` 应恢复原值。
3. **重启自启**：路由器重启后 `zt` 接口、策略路由与挂链是否自动恢复。
4. **LAN → 对端 ZeroTier 网段**的双向访问与多网络场景。

**说明**

- 宿主自带安全策略会拦截来自非 LAN 源地址对面板/MCP 端口的访问（ZeroTier 客户端访问路由器管理页被宿主拦截属预期），不影响访问 LAN 内的其他服务。
- 当前 MCP 会话未出现 `plugin_status_<id>` 动态诊断工具，待工具列表刷新后补充读取插件内存日志。

## 2026-12-31 · v0.1.1 变更说明（尚未上机复验）

背景：OpenWrt 上 ZeroTier 让外网访问 LAN 设备通常在防火墙区域开启「IP 动态伪装」（masquerade）。
v0.1.0 只提供了反向（LAN → ZeroTier 对端）的可选伪装，没有提供 `zt → LAN` 方向。

v0.1.1 新增并默认开启 `lan_access_masq`：在 `ZTEPLUS_PLUG_ZEROTIER_NAT`（`POSTROUTING` 首位）中加入
`-s <ZeroTier 下发的 IPv4 网段> -o <LAN 网桥> -j MASQUERADE`，只匹配 ZeroTier 网段且出接口为 LAN 网桥。

上机后的核对方法（脱敏）：

```sh
iptables -t nat -S ZTEPLUS_PLUG_ZEROTIER_NAT   # 期望出现 -s <zt网段> -o br0 -j MASQUERADE
ip rule show | grep 'iif br0 lookup 92'
```

再从外网 ZeroTier 客户端访问一台 LAN 主机（需先在 ZeroTier Central 添加 LAN 网段 Managed Route，Via 填路由器 ZeroTier 地址）。

## 2027-01-01 · v0.1.2 · 私服 planet 上传（已在 ZTE BE7200Pro+ 实测通过）

新增面板「根服务器（Planet）」：上传 ZeroTier planet 文件后控制器校验并存到 `${RPKG_DATA_DIR}/planet`，
每轮同步到 `${RPKG_DATA_DIR}/zerotier-one/planet`，内容变化时自动重启内核（1.4.6 启动时读取 `<home>/planet` 即替换内置 Earth）；
用 `zerotier-cli -j info` 的 `planetWorldId` + `planetWorldTimestamp` 回读确认是否生效（私服 planet 常沿用 Earth 的 world id，两者需同时一致）；
「恢复官方 Earth」删除两处 planet 文件并重启。也兼容手工把 planet 放到 `<home>/planet`（面板来源显示「手工放置」）。

真机验证（ZTE BE7200Pro+）：在 ZTEPlus 面板上传私服 planet → 内核自动重启 → 状态卡显示「私有 Planet（已生效）」；
`zerotier-cli -j info` 的 `planetWorldId` 与 `planetWorldTimestamp` 与上传文件一致，`listpeers` 出现私服 root；「恢复官方 Earth」可切回官方根。

本地验证：

- Go 单测覆盖 planet 解析（含官方 Earth 674 字节样本）、结构校验拒绝项、上传/同步/恢复生命周期与 `/api/planet` 接口。
- 用合成的 `zerotier-cli` 输出驱动控制器端到端验证：上传 → 同步 → `planet file changed; restarting zerotier-one` → 状态「私有 Planet（已生效）」→ 恢复官方；真实私服 planet（336 字节，2 个 root）解析与同步通过。
- 面板 UI 在本地浏览器验证了上传、恢复、非法文件报错与状态卡显示。

核对方法（脱敏）：

```sh
cat /var/run/zteplus/.../status.txt              # 期望「根服务器: 私有 Planet（world=…，ts=…，已生效）」
zerotier-cli -j -D<data-dir>/zerotier-one info   # planetWorldId / planetWorldTimestamp 与上传 planet 一致
zerotier-cli -D<data-dir>/zerotier-one listpeers # 出现私服 root 的 PLANET 对端
```

## 2027-01-01 · v0.1.2 · 托管地址/路由兜底（已在 ZTE BE7200Pro+ 实测通过）

问题：托管 IPv4 地址/路由“不能生效”，路由器已分配地址却无法与 ZeroTier 对端通信。

- **现象**：私服 planet 生效、网络 `status=OK`、`allowManaged=true`、`listnetworks` 已下发 `assignedAddresses=<172.x.x.x>/24` 与托管路由，
  但 `ip addr show dev zt*` 只有 `link/ether` 没有 `inet`，`ip route show dev zt*` 为空，同网络对端 ping 不通；
  手工 `ip addr add <地址>/24 dev zt*` 后立即恢复连通。
- **根因**：ZeroTier 1.4.6 内核用自带的 `LinuxNetLink` 安装托管 IP 与路由，添加前先按接口名查进程内 `_interfaces` 缓存；
  该固件上新创建的 zt tap 未进入缓存，`addAddress` / `addRoute` 被静默跳过（错误只在 `ZT_TRACE` 编译时打印），
  而 OneService 仍将其记入已下发列表、不再重试，因此托管 IP/路由永远不会出现在系统里。
- **解决**：由插件按 `listnetworks` 的结果用系统 `ip` 命令幂等补齐（见下），不修改官方内核二进制。

托管地址/路由兜底修复：

- 控制器把 `listnetworks` 的 `assignedAddresses`（IPv4）与带网关的托管路由写入 `net.env` 的 `ZT_ADDRS` / `ZT_ROUTES`；默认路由、与 LAN 网段
  冲突、网关不在已分配网段内、地址范围未被允许的托管路由跳过并在面板提示。
- 新增 `scripts/addr_sync.sh`：每轮 reconcile 与 `net_up.sh` 中以 `ip addr add` / `ip route replace` 幂等补齐缺失的托管地址与路由。
- `scripts/policy_sync.sh`：镜像到表 92 时保留 `via`（之前只写 `dev`，带网关路由在 LAN 客户端侧不可用）；表 92 清理逻辑兼容 `dst,via` 条目。

真机验证（ZTE BE7200Pro+）：更新后 `ip addr show dev zt*` 出现 `inet`、`ip route show dev zt*` 出现托管路由、
`ip route show table 92` 含 `via`（LAN 客户端可经网关访问对端网段），对端可 ping 通；与 LAN 冲突的托管路由被跳过并在面板提示。

本地验证：Go 单测覆盖地址/路由筛选与告警、`net.env` 字段；用伪 `ip` 跑通 `addr_sync.sh` 幂等、已存在不重复添加、非 zt 设备不动、
非法条目忽略，以及 `policy_sync.sh` 保留 `via`、陈旧表项清理、规则不重复。

## 2027-01-01 · v0.1.2 · 网络条目展开、peers 表格与时间戳时区（已在 ZTE BE7200Pro+ 实测通过）

- **planet 时间戳显示**：核对真实私服 planet（336 字节）文件头第 9–17 字节为 `1567191349589`，即 2019-08-30 18:55:49 UTC / 北京时间
  2019-08-31 02:55:49，与内核 `info` 返回的 `planetWorldTimestamp` 一致；该值是 planet 文件内记录的世界更新时间（沿用旧版官方 Earth 模板），
  不是上传时间，解析无误。面板改为显式标注时区（如 `UTC+8`），标题注明「文件内」，并在说明里解释该值的来源。
- **网络条目展开 + 对端刷新**：新增 `GET /api/peers`（现场执行 `zerotier-cli -j listpeers`，不缓存）；`parseZTPeers` 解析
  `address` / `role` / `versionMajor/minor/rev` / `latency` / `paths` / `lastSend` / `lastReceive`，按 PLANET 优先、已连接优先、延迟升序排序；
  `BuildZTPeerViews` 按捆绑 1.4.6 `one.cpp` 的 `peers` 命令逻辑换算成与 `zerotier-cli peers` 相同的列：
  `ztaddr / ver / role / lat / link / lastTX / lastRX / path`（有 `preferred` 路径即 `DIRECT`，`lastTX/lastRX = 查询时刻 - 首选路径 lastSend/lastReceive`，
  无首选路径为 `RELAY`、后三列 `-`；`ver` 取 `versionMajor.minor.rev`，`versionMajor<0` 时回退到 `version` 字符串或 `-`）。
  面板中点击已加入的网络条目可展开查看接口、MAC、类型、托管开关、托管路由与对端表格；展开时与点击「刷新」时都会重新拉取。

真机验证（ZTE BE7200Pro+）：面板展开网络条目显示与 `zerotier-cli peers` 同列的 peers 表格（PLANET 根服务器 / LEAF 对端）与托管路由，
点击「刷新」重新拉取并更新时间；planet 时间戳后带 `UTC+8` 时区标注，标题注明「文件内」。

本地验证：

- Go 单测：`TestParseZTPeers`（排序/角色大写/空路径）、`TestParseZTPeersEmpty`、`TestBuildZTPeerViews`（DIRECT/RELAY、ver 换算、
  lastTX/lastRX、path 与缺省值）、`TestAPIPeers`（伪 `zerotier-cli` 脚本验证两次 GET 触发两次 `listpeers`、表格字段、`updated_at`、
  POST 405、内核缺失 503）。
- 浏览器预览（伪内核）：展开网络条目显示与 `zerotier-cli peers` 同列的 peers 表格与托管路由，点击「刷新」重新请求 `/api/peers` 并更新时间。

核对方法：展开网络条目应看到 `PLANET`（私服 root）与 `LEAF` 对端；点「刷新」状态时间更新；planet 时间戳后应带 `UTC+8` 时区标注。
