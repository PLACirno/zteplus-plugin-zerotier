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
