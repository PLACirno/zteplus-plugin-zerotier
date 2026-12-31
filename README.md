# zteplus-plugin-zerotier

面向 **ZTEPlus（RPKG v1）** 的 ZeroTier 异地组网插件（v0.1.1，已在 BE7200 Max / SR7420 完成首次真机验证，详见 [docs/VERIFICATION.md](docs/VERIFICATION.md)）。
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
| `applet/` | 控制器源码：配置校验与 `local.conf` 渲染、ZeroTier 进程守护与网络同步、HTTP API、内嵌 Web 页面 |
| `scripts/net_up.sh` | 宿主 `net_up` 钩子：`zt*` 接口级转发、`ZTEPLUS_PLUG_ZEROTIER_{IN,FWD,NAT}` 链（含 `zt→LAN` 与可选 `LAN→zt` 两种源地址伪装）、调用策略路由 |
| `scripts/net_down.sh` | `net_down` 钩子：清理链、策略路由与 `br0_fwd` 归属；幂等 |
| `scripts/cleanup.sh` | `stop` 钩子（手动停止与崩溃清理都会执行）：转调 `net_down.sh` |
| `scripts/policy_sync.sh` | 把 `zt*` 上的路由镜像到专用表 **92**，加 `pref 41 iif br0 lookup 92` 规则，解决原厂双 WAN fwmark 策略路由抢占 LAN 流量 |
| `scripts/br0_fwd.sh` | 与 WireGuard / Tailscale / EasyTier 共享的 `br0/forwarding` 快照与恢复（owner: `zerotier`） |
| `scripts/status.sh` | 面板 `actions.status`：输出控制器写入的中文状态摘要 |
| `tools/verify_rpkg.py` | 离线 RPKG 校验器（零依赖，来自官方 MIT 插件仓库） |
| `pack.sh` | 测试 → 交叉编译 → 校验内核 SHA-256 → 打包 `.rpkg` → 离线校验 |

## 工作原理

1. **控制器**（`bin/zteplus-zerotier`）启动后写入 `${RPKG_DATA_DIR}/zerotier-one/local.conf`，前台拉起
   `zerotier-one -p<port> <home>`（`Pdeathsig` 保证控制器退出时内核随之退出）。
2. 每 2 秒经 `zerotier-cli`（通过 `argv[0]=zerotier-cli` 复用同一二进制，无需符号链接）读取
   `info` / `listnetworks` / `listpeers`；按 `settings.json` 自动 `join` / `leave` 网络。
3. 网络被授权且下发配置后，ZeroTier 创建 `zt*` 接口；控制器写入 `${RPKG_RUNTIME_DIR}/net.env` 并执行
   `scripts/net_up.sh`，之后周期性执行 `scripts/policy_sync.sh`；接口消失或进程退出时执行 `net_down.sh`。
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

## 构建与打包

需要：Go ≥ 1.24、Python ≥ 3.9、Git Bash（Windows）或 Linux shell。`xz` 非必需。

```bash
# Windows Git Bash（Go 工具链路径按本机环境替换）
GO_BIN="/path/to/go/bin/go.exe" ./pack.sh

# Linux / macOS / CI
./pack.sh
# 产物：dist/zteplus-plugin-zerotier-arm64.rpkg（未签名，可本地导入）
```

当前产物：约 **3.76 MiB**（展开 8.99 MiB，12 个文件），`tools/verify_rpkg.py` 与主仓官方
`go run ./cmd/rpkg lint` 均通过（`valid: true`；仅“未签名安装包”“申请高权限”两条预期告警）。

`pack.sh` 依次执行：`go vet ./...`、`go test ./...`、`GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w"`、
校验 `bin/zerotier-one` 的 SHA-256（缺失时自动从官方下载地址拉取 1.4.6 static-binaries 并校验）、
按固定 USTAR 布局与固定 mtime 打包（可复现）、`tools/verify_rpkg.py --in` 离线校验。

## 真机验证状态

2026-12-31 在 **BE7200 Max / SR7420**（ZTEPlus 2.4.3，Linux 5.4.196）完成首次上机验证：
插件启动健康、`zt*` 接口拿到托管地址、UDP 9993 控制面建链、`ip rule` 的 `pref 41 iif br0 lookup 92` 生效、
`ZTEPLUS_PLUG_ZEROTIER_{IN,FWD}` 挂链计数增长、同网络主机 ping 通、FFE 无溢出/丢包。
详见 [docs/VERIFICATION.md](docs/VERIFICATION.md)（记录已省略真实 IP / MAC / 网络 ID 等敏感信息）。

v0.1.1 在此基础上增加 `zt→LAN` 源地址伪装（`lan_access_masq`，默认开启），尚未上机复验。
尚未覆盖：ZeroTier 客户端经路由器访问其后的 LAN 主机、`stop` 后的清理复位、重启自启、LAN→对端网段。
首次安装仍请保留 SSH 兜底，并准备 `ZTEPlus-Tool` 救援（全局禁启插件 / 恢复原厂直连）。

## 安装（面板）

1. 先按项目 README 完成原厂冷备（`ZTEPlus-Tool`）。
2. 打开 ZTEPlus 面板 → **插件** → **导入 `.rpkg`** → 选择 `dist/zteplus-plugin-zerotier-arm64.rpkg`。
   未签名本地包会标注 `unsigned`，属正常状态。
3. 启动插件 → 打开 **ZeroTier** 页面 → 填入 Network ID（每行一个，16 位十六进制）→ **保存并应用**。
4. 首次启动会生成设备身份（约 10–30 秒），状态卡出现 `ZeroTier 地址` 后到
   [ZeroTier Central](https://my.zerotier.com/) 对该节点勾选 **Authorize**。
5. 外网设备访问家里局域网：在 ZeroTier Central 的 Managed Routes 中添加家里 LAN 网段（如 `192.168.5.0/24`），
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
ip rule show | grep 'iif br0 lookup 92'
ip route show table 92
# 3) 状态与日志
cat /var/run/zteplus/.../status.txt  # 或面板「查看组网状态」动作
zerotier-cli -D<data-dir>/zerotier-one info
# 4) 连通性：ZTEPlus 面板内网探测或 LAN 终端 ping 对端 ZT IP / 对端网段
```

停止插件后复查：三条 `ZTEPLUS_PLUG_ZEROTIER_*` 链应消失、`ip rule` 无 `pref 41`、`br0/forwarding` 恢复原值。

## 已知限制 / 待办

- **真机验证仍不完整**：启动、建链、策略路由与挂链已实测通过；`stop` 清理、重启自启、外网客户端访问 LAN 网段待复验，见 [docs/VERIFICATION.md](docs/VERIFICATION.md)。首次安装请保留 SSH 兜底，并准备 `ZTEPlus-Tool` 救援。
- **v0.1.1 新增的 `zt→LAN` 源地址伪装（`lan_access_masq`）尚未上机实测**：请在面板更新后按验证清单确认 `ZTEPLUS_PLUG_ZEROTIER_NAT` 链出现对应 `MASQUERADE` 规则，并用外网 ZeroTier 客户端实测 LAN 主机。
- `zt→LAN` 伪装只覆盖 IPv4；IPv6 依赖路由与局域网设备自身防火墙。
- 内核使用 **1.4.6 官方静态二进制**（2.42 MiB，`DT_NEEDED=0`）。官方最新 1.16.2 的 arm64 包为动态链接
  （依赖 `/lib/ld-linux-aarch64.so.1`、libstdc++、openssl），未确认与原厂固件兼容，故未默认捆绑；
  如验证可用，可在 `bin/zerotier-one` 替换并更新 `tools/zerotier-one.sha256`。
- 策略路由表 **92 / pref 41** 为预留值（EasyTier 使用 40/91），不要与其他插件冲突。
- `LAN_CIDR` 由 `RPKG_LAN_IP` 按 `/24` 推导；非 `/24` 掩码需改为从宿主 SDK 获取（当前骨架未接 SDK）。
- 未接 `host_api`（notify / summary:write）；`mcp.expose_status` 仅暴露只读诊断。
- 未包含 ZeroTier 网络控制器（controller）功能，仅作节点（client）使用。

## 许可

- 插件代码：MIT（见 `LICENSE`）。
- 捆绑的 `bin/zerotier-one`：ZeroTier One v1.4.6 官方未修改静态二进制，ZeroTier, Inc. 版权所有，
  适用 ZeroTier BSL 1.1（Change Date: 2026-01-01，此后按 Apache-2.0）；详见 `THIRD_PARTY_LICENSES.txt`。
