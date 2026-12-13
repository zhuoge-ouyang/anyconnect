# 双模式分流与国外白名单 — 手动验证清单

> 适用版本：`split_mode` 双模式 + 国外白名单快速添加入口改造完成后。
> 自动化验证已通过：`go build` / `go vet` / `go test ./...` 全绿，dist 配置解析校验通过，domestic_direct sing-box JSON 结构校验通过（`route.final=direct-local`，国外白名单 → `vpn-direct`）。
>
> **关于历史证据目录**：2026-11-09 清理了 `artifacts/` 里的一次性证据（旧版本回滚包、批次截图、集成与回归产物等），
> 下面正文里提到的部分 `artifacts/...` 路径因此不再存在；结论和数值仍在正文里，删除的目录在回收站可恢复。

下面是需要真实 Windows + VPN 环境人工执行的验证项。每项请勾选并记录结果。

---

## 0. 构建与部署

- [ ] 在 Windows 上执行 `go build -o bin/anyconnect-split.exe ./cmd`，生成唯一官方可执行文件且无报错。
- [ ] 确认 `openconnect.exe`、`sing-box.exe`、`vpncli.exe`（Cisco 客户端）已在可检测路径或 `configs/config.yaml` 中正确配置。
- [ ] 首次启动后，确认 `configs/config.yaml` 被生成，且包含 `split_mode: "domestic_direct"` 与 `foreign_domain_exceptions` 列表。

---

## 1. 配置兼容性（旧用户不破坏）

- [ ] **旧配置回退**：用一个不含 `split_mode` 键的旧 `config.yaml` 启动，确认日志/行为显示为 `foreign_direct`（默认全部走 VPN，国内白名单直连），与改造前一致。
- [ ] **新安装默认**：删除 `configs/config.yaml` 后启动，确认生成的配置 `split_mode` 为 `domestic_direct`。
- [ ] **显式 foreign_direct**：手动写 `split_mode: "foreign_direct"`，确认行为同旧版（全 VPN + 国内白名单直连）。

---

## 2. TUN 模式 — 国内直连模式（默认，核心场景）

前提：`traffic_backend: auto` 且 TUN 工具可用，`split_mode: domestic_direct`，`split_tunnel_enabled: true`。

- [ ] 连接 VPN 后，托盘显示「TUN 分流已启用」。
- [ ] **默认直连**：访问 `https://www.baidu.com`、`https://www.qq.com`，确认走本地直连（可对比 IP 归属或延迟，应非 VPN 出口）。
- [ ] 检查新安装的国外域名、网站规则组和生成的路由及 DNS 规则，确认没有 Claude 或 Anthropic 专用项。无需访问相关服务。
- [ ] **国外白名单走 VPN**：访问 `https://chatgpt.com`、`https://github.com`、`https://www.midjourney.com`、`https://gemini.google.com`，确认走 VPN 出口（IP 归属为海外节点）。
- [ ] **YouTube/Google**：访问 `https://www.youtube.com`、`https://www.google.com`，确认可正常打开且走 VPN。
- [ ] **DNS 正确**：`nslookup chatgpt.com` 返回海外解析（经 `8.8.8.8`）；`nslookup baidu.com` 返回国内解析（经 `114.114.114.114`）。可检查 `data/sing-box-tun.json` 中 `dns.final=dns-local`、国外域名规则 → `dns-vpn`。
- [ ] **Pornhub**：访问 `https://www.pornhub.com`，确认走 VPN 且可打开。
- [ ] 打开 `data/sing-box-tun.json`，确认 `route.final` 为 `direct-local`，国外 CIDR/domain 规则 `outbound` 为 `vpn-direct`。

---

## 3. TUN 模式 — 国外直连模式（兼容旧行为）

前提：`split_mode: foreign_direct`，`split_tunnel_enabled: true`。

- [ ] 连接 VPN 后访问 `https://www.baidu.com` 走直连，访问 `https://www.google.com` 走 VPN。
- [ ] `data/sing-box-tun.json` 中 `route.final` 为 `vpn-direct`，国内 CIDR/domain 规则 `outbound` 为 `direct-local`，`dns.final=dns-vpn`。

---

## 4. Cisco 静态路由回退 — 国内直连模式

前提：TUN 工具不可用，回退到 `cisco_static`；`split_mode: domestic_direct`。

- [ ] 连接后，托盘显示「已回退静态路由（N 条路由）」。
- [ ] **默认直连**：访问 `https://www.baidu.com` 走本地直连。
- [ ] **国外白名单走 VPN**：访问 `https://chatgpt.com`、`https://github.com` 走 VPN。
- [ ] 在管理员 PowerShell 执行 `route print -4`，确认存在 `0.0.0.0/1`、`128.0.0.0/1` 指向本地网关（metric 5），以及国外白名单 IP 的 `/32` 指向 VPN 网关。
- [ ] 断开 VPN 后，确认 `0.0.0.0/1`、`128.0.0.0/1` 与 VPN `/32` 路由均被清理（`route print` 无残留）。
- [ ] VPN 服务器 IP 仍走本地直连（隧道本身不中断）。

---

## 5. 快速添加入口 — 托盘菜单

前提：VPN 已连接，`domestic_direct` 模式。

- [ ] 托盘右键 →「添加国外域名…」→ 输入 `example.org` → 确认弹窗「已加入白名单并保存」。
- [ ] 立即访问 `https://example.org`，确认已走 VPN（热刷新无需断开重连）。
- [ ] 托盘右键 →「添加国外 IP/CIDR…」→ 输入 `104.18.0.0/16` → 确认弹窗。
- [ ] **去重**：再次添加 `example.org`，确认提示「已存在，未做更改」。
- [ ] **格式校验**：输入 `invalid`（无点）或 `not_a_cidr`，确认提示「格式无效」。
- [ ] 重启程序后，确认 `configs/config.yaml` 中新增条目仍在。

---

## 6. 快速添加入口 — Dashboard 面板

- [ ] 打开 Dashboard，确认「国外白名单」区有两个输入框 + 「添加域名」「添加 IP/CIDR」按钮。
- [ ] 在域名框输入 `gitlab.com` → 点「添加域名」，确认「已发送」提示。
- [ ] 访问 `https://gitlab.com` 确认走 VPN。
- [ ] 在 IP 框输入 `1.2.3.0/24` → 点「添加 IP/CIDR」，确认生效。
- [ ] 输入框为空时点按钮无反应（前端空值拦截）。

---

## 7. 快速添加入口 — 配置文件直编

- [ ] 手动编辑 `configs/config.yaml`，在 `foreign_domain_exceptions` 下加 `- "example.com"`。
- [ ] 重启程序并连接，访问该域名确认走 VPN。

---

## 8. 持久化与热刷新

- [ ] 任何一处添加后，`configs/config.yaml` 立即包含新条目（TUN 模式通过 `tunSession.SetForeignWhitelist` + `cfg.Save`）。
- [ ] TUN 模式添加域名后无需重连，sing-box 配置热重载生效（日志可见 `OpenConnect TUN routes refreshed`）。
- [ ] 添加 IP/CIDR 在 Cisco 静态模式下增量写入路由表（`route print` 可见新 `/32`）。

---

## 9. Codex 连通性专项（核心需求）

- [ ] `domestic_direct` + TUN：访问 `https://chatgpt.com`、`https://api.openai.com`、`https://platform.openai.com` 均走 VPN 且可正常使用 Codex/ChatGPT。
- [ ] `domestic_direct` + TUN：GitHub Copilot 相关（`github.com`、`githubcopilot.com`、`copilot.microsoft.com`）走 VPN。
- [ ] `domestic_direct` + Cisco 静态：OpenAI/Codex 站点走 VPN。
- [ ] 如某 Codex 子域名不通，用「添加国外域名」加入后立即恢复。

---

## 10. 断开/重连/退出清理

- [ ] 断开 VPN：TUN 模式 sing-box 进程退出，`data/sing-box-tun.json` 不再接管路由。
- [ ] 断开 VPN：Cisco 静态模式下 `0.0.0.0/1`、`128.0.0.0/1` 与 VPN `/32` 路由全部清理。
- [ ] 异常退出后重启：`CleanupStaleRoutes` 清理 `applied_routes.json` 与 `applied_vpn_routes.json` 中的残留路由。
- [ ] 重连后分流规则重新应用。

---

## 11. 模式切换稳定性（可选）

- [ ] 在双击托盘图标打开的管理台中切换“国内直连优先 / 国外 VPN 优先”，确认配置、界面和实际路由同步变化。
- [ ] 在右键托盘的“分流模式”子菜单中切换两种模式，确认当前模式勾选正确，点击已选模式不会重复刷新。
- [ ] VPN 已连接时切换模式，确认 OpenConnect 登录保持连接，仅 TUN/静态路由规则刷新；未连接时确认下次连接采用已保存模式。
- [ ] `foreign_direct` 下 `foreign_domain_exceptions` 不参与路由（仅 `domestic_direct` 生效）。

---

## 12. 回滚

- [ ] 如需回退旧行为：设置 `split_mode: "foreign_direct"` 即可，无需改代码。
- [ ] 国外白名单字段保留不影响 `foreign_direct` 模式运行。

---

## 13. 第 1 批改动验证记录（2026-11-06）

对应 `handoff-review-20261106.md` 第 1 批 T1-1…T1-10。

### 已通过的自动化检查

- `go build ./cmd/... ./internal/...`、`go vet ./cmd/... ./internal/...`：通过。
- `go test ./internal/... ./cmd/... -count=1`：全部包通过。
- `ANYCONNECT_PACKAGED_SINGBOX=bin/tools/sing-box.exe go test ./internal/tun -count=1`：sing-box 1.12.17 接受四种模式组合的生成配置（含 `dns-vpn` 的 `strategy: ipv4_only`）。
- `go test ./internal/ui -run '^TestNativeWinFormsBehavior$' -count=1`：505 项原生控件检查通过，包含模式切换确认/取消回滚、退出确认/取消。
- `go build -ldflags="-s -w" ./cmd`、`tools/build-ui-host.ps1`：通过。
- 截图证据：`artifacts/batch1-ui-evidence/`（`settings.png` 可见“退出程序”在设置页最后一行）。

### 仍需实机确认

- [ ] T1-1：触发一次超长错误，确认弹窗中文完整、没有被截成乱码。
- [ ] T1-2：连接过程中点托盘“断开 VPN”应立即响应；连点两次不产生并发断连。
- [ ] T1-4：已连接时手动“更新 IP 数据库”，日志里没有 `OpenConnect TUN routes refreshed`，连接不断；断网时更新应 60 秒内失败并保留旧文件。
- [ ] T1-5：有 IPv6 的网络下，国内直连模式访问白名单站点，`Resolve-DnsName <白名单域名> -Type AAAA` 无结果，`netstat -n` 看不到 IPv6 直连；VPN 优先模式对任意非国内域名做同样检查。
- [ ] T1-6：服务器要求额外交互时应在数秒内失败，而不是等满 45 秒。
- [ ] T1-7 / T1-8：已连接时切换模式弹确认；取消后单选按钮回到原状态；设置页“退出程序”点取消不退出，托盘“退出”同样先确认。
- [ ] T1-9：程序运行时双击桌面图标，管理台 1 秒内出现且不弹 UAC（需要验证普通权限进程能只读打开提权实例的互斥量和请求文件）。
- [ ] T1-10：VPN 优先 + TUN 连接时日志里没有 `Resolved N domestic domain exception routes`，连接耗时下降。

---

## 14. 第 2 批（T2-1 网络变化 / T2-2 退避重试）验证记录

### 已通过的自动化检查

- `go test ./internal/netwatch -count=1`：去抖合并、唤醒优先、停止后不再回调；`TestStartRegistersRouteNotifications` 在真实 Windows 上注册成功（路由句柄和电源句柄都非零）。
- `go test ./internal/netwatch -run TestLiveRouteChangeNotification`（`ANYCONNECT_LIVE_ROUTE_CHECK=1`）：真实添加/删除一条 `198.51.100.0/24` 临时路由，两次都收到 `route` 通知，临时路由已清理。
- `go test ./internal/monitor -run TestGetUplinkDefaultRouteSkipsTunAdapter`（`ANYCONNECT_LIVE_ROUTE_CHECK=1`）：真实路由表上取到 `192.168.3.1 / WLAN 6`，跳过了 `AnyConnectSplitTun`、OpenConnect 和 on-link 路由。
- `go test ./cmd -run 'TestDecideNetworkChange|TestNetworkWaiter|TestRecoveryBackoff'`：网关/网卡变化才重连、唤醒一律重连、断网时不乱触发；退避 2/4/8/16/30 秒封顶，总预算 5 分钟；等待网络就绪支持取消。
- `go test ./internal/... ./cmd/... -count=1`、`go build ./cmd/... ./internal/...`、`go vet`：全绿。

### 仍需实机确认

- [ ] 已连接状态下 Wi-Fi 与有线互换：日志出现 `Local network changed (route): uplink ... -> ...`，30 秒内恢复，托盘状态回到「分流已启用」。
- [ ] 只是插拔网线但默认路由没变（同一网卡换 IP 不算）：日志出现 `uplink unchanged ... ignoring`，不发生重连。
- [ ] 休眠 10 分钟后唤醒：日志出现 `Local network changed (resume)`，自动重连并恢复分流。
- [ ] 手动断开时网络变化：日志出现 `VPN is not connected, ignoring`，不会自己连回去。
- [ ] 拔掉网线 60 秒再插上（VPN 自己先断）：恢复流程显示「第 n 次重连，x 秒后开始」，插回后自动恢复；期间点「取消并断开」能立即停止。
- [ ] 认证失败时重试立即停止，不再等满 5 分钟。
- [ ] 观察 CPU 和日志量：网络稳定时不应该出现成片的 `Local network changed`。

---

## 15. 第 2 批（T2-3 实际连通性检测）验证记录

### 已通过的自动化检查

- `go test ./internal/tun -run 'TestClassifyOpenConnectLine|TestHealth|TestSessionHealth|TestTunnelLocalAddr'`：用 `bin/logs` 里的真实 OpenConnect 输出做分类（`CSTP Dead Peer Detection detected dead peer!`、`SSL connection failure`、`Rehandshake failed; attempting new-tunnel`、`CSTP connected.`、`Established DTLS connection`）；45 秒宽限后判降级；协议层重连时 3 次探测失败立即降级；只有探测失败不重连；恢复后计数清零。
- `ANYCONNECT_LIVE_TUNNEL_PROBE=1 ANYCONNECT_LIVE_VPN_INTERFACE=<隧道网卡名> go test ./internal/tun -run TestLiveTunnelProbeThroughActiveSession`：在真实隧道上绑定 `10.21.249.68` 探测 `1.1.1.1:443`，71ms 成功，证明探测确实从隧道出去。

### 对原方案的修正（已实测）

- 绑定 VPN 网卡地址做探测可行：Windows 会按源地址选择该网卡的路由（强主机模型）。用 `IP_UNICAST_IF` 强制网卡反而直接返回 `WSAEADDRNOTAVAIL`，不要用。
- “连续 3 次探测失败视为降级”不能单独使用：企业 VPN 可能屏蔽探测目标，会误判成永久故障。现在的规则是：OpenConnect 报告异常 + 探测失败 → 立即降级；只有探测失败 → 只记录日志，不重连。

### 仍需实机确认

- [ ] 断开 VPN 后，日志先出现 `CSTP Dead Peer Detection detected dead peer!`，45 秒内出现 `VPN tunnel degraded:` 并自动重连。
- [ ] 重连成功后日志出现 `OpenConnect re-established the tunnel after ...`，状态回到「分流已启用」。
- [ ] 正常连接 10 分钟以上，日志里没有误报的 degraded。
- [ ] Cisco 静态路由后端（非 TUN）不受影响：没有探测、没有 Degraded。

---

## 16. 2026-11-06 交接续做

这一轮的决策、代码与验证结论已并入本清单正文；旧的交接文档已删除。

- D1 已按用户授权删除闲置的 Windows 中国 IP 库。历史 T1-4“更新 IP 数据库”检查项不再适用；不需要继续验证已删除按钮。
- 名单更新现在写本地规则文件，不重启 sing-box；历史以 `OpenConnect TUN routes refreshed` 判断名单更新的口径已过时，应检查 `rule files updated without restarting sing-box`。
- 实际 localhost 组件实验验证 5 次规则热更新不打断已有测试流；这不是当前 VPN 的 SSH/下载实机验收。
- 本轮仍需：真实 VPN 断开后保护路由/TUN 清理、20 次重连、两种模式与 IPv6 访问、Wi-Fi/有线/休眠恢复、运行版升级后的界面一致性。
- `-race` 尚未通过，当前环境缺少 CGO 所需编译器。不能将普通并发测试结果记作 Race 检测结果。

---

## 17. T3-2 路由表读取迁移（IP Helper API）

### 已实施

- `internal/monitor/ipforward.go`：用 `GetIpForwardTable2` 直接读 IPv4/IPv6 路由表；`MIB_IPFORWARD_ROW2` 的字段顺序和偏移用 `unsafe.Sizeof/Offsetof` 断言（104 字节，NextHop@44、Metric@88 等）。
- 默认路由选择规则：前缀长度 0、有真实下一跳、非 loopback、非 on-link、跳过虚拟网卡（TUN/Wintun/Cisco/vEthernet/Hyper-V/WSL/VMware/VirtualBox）；跃点最小优先，跃点相同时保持内核表顺序。
- `GetDefaultRouteContext`（允许退回虚拟网卡，保证虚拟化环境仍能连上）与 `GetUplinkDefaultRouteContext`（严格物理上行链路，供网络切换检测）分开。
- `GetDefaultIPv6RouteContext`、`GetVPNDefaultRoute`、`HasCiscoDefaultRoute` 全部改为读表，去掉 `route print` 文本解析和 3 处 PowerShell 调用（S6/R9）。
- `HasActiveCiscoAdapter` 不再把本程序的 `AnyConnectSplitTun` 误判成 Cisco 虚拟网卡。

### 已通过的自动化检查

- `go test ./internal/monitor -count=1`：布局偏移、on-link/loopback/虚拟网卡过滤、跃点比较、非默认前缀排除。
- `ANYCONNECT_LIVE_ROUTE_CHECK=1 go test ./internal/monitor -run 'TestGetUplink|TestLiveIPv6'`：本机 IPv4 上行 `192.168.3.1 / WLAN 6 (if 21)`，IPv6 默认路由 `fe80::ded4:44ff:fef1:c5fb / if 21`；单次查询从 2.2 秒（起进程）降到 0.05 秒。
- 全量 `go test ./internal/... ./cmd/...` 与 `go vet ./cmd/... ./internal/...` 通过。

### 仍需实机确认

- [ ] 同时接网线和 Wi-Fi：应选中跃点更小的那条，连接日志里的 `local_interface` 与 `Get-NetRoute -DestinationPrefix 0.0.0.0/0` 的最低跃点一致。
- [ ] TUN 持有 `0.0.0.0/0` 期间做 Wi-Fi/有线切换：T2-1 的日志仍能识别真实上行链路（不把 TUN 当成换线依据）。
- [ ] Cisco 静态后端：`GetVPNDefaultRoute` 能取到 Cisco 网卡网关；只有 Cisco 适配器而没有默认路由时，应报“无法检测 VPN 网关”，不能误用其他网卡。

---

## 18. 路由写入后的逐条核对（netsh 局部失败归因）

### 已实施

- `internal/route/ipforward.go`：用 `GetIpForwardEntry2` 按“接口 + 目标前缀 + 下一跳”精确核对某条路由是否真的在表里；结构布局同样有偏移断言（104 字节）。
- `addRoutesLocked` / `removeRoutesBatchLocked`：每条 netsh 批处理返回成功后**回读路由表**，把真正生效的算成功，缺失的逐条重试；单条命令也返回成功但路由仍缺失时记一次失败，不再默认整批成功。
- 删除方向对称：批处理报成功但路由仍存在时保留在待清理列表并计入失败，不再当作已删除。
- `isRoutePresent` 不再启动 `route print`（每次核对一个进程、还要解析本地化文本），改用 IP Helper 精确查询；`routePrintOutput` / `routePrintOutputHasCIDR` 及其测试一并删除。
- 屏蔽测试替身干扰：测试注入 fake `scriptRunner` 且未注入 `routeExists` 时跳过回读（假脚本不会改变系统路由表）；注入 `routeExists` 的测试会完整走核对逻辑。

### 已通过的自动化检查

- `go test ./internal/route -count=1`：新增 6 组用例——布局偏移、查询行构造、批量“报成功但没写进去”全部判失败、批量部分成功只计存在的条数、单条成功但路由缺失判失败、删除批处理报成功但路由残留时保留待清理并计失败。
- `ANYCONNECT_LIVE_ROUTE_CHECK=1 go test ./internal/route -run TestLiveRouteEntryExists`：在真实路由表上查到默认路由 `192.168.3.1 / if 21`，证明 `GetIpForwardEntry2` 的参数与结构布局正确。
- 全量 `go test ./internal/... ./cmd/...` 与 `go vet` 通过。

### 仍需实机与边界

- [ ] 真实连接后看日志：正常情况下不应出现 `Route batch reported success but ... missing`；出现时说明 netsh 确实漏写，且这些路由不再被静默当成成功。
- [ ] 断开清理：`Route batch delete reported success but ... still present` 出现时，对应路由应保留在 `data/applied_routes.json` 里，下次启动还能清理。
- 写入仍走 `netsh -f`（批量性能）；本轮只加了写入后的核对，没有把写入改成 `CreateIpForwardEntry2`。逐条 API 写入是下一步，改动面更大且本机无法在真实 VPN 上回归。

---

## 19. 线路下拉框显示最近一次测速（U2 余下部分）

### 已实施

- 快照 `site_details[]` 新增 `latency_ms` 和 `latency_measured_at`；新增 [`siteLatencyStore`](cmd/site_latency.go) 缓存每个节点最近一次实测延迟。**（2026-11-07 更新：智能选线已删除，下面两条描述已过时。现在的数据来源是 `cmd/site_latency.go` 自己做的 TCP 握手测速——启动 15 秒后测一轮，以及设置页“测速全部节点”——结果存在 `data/site-latency.json`，不断开当前连接。）** 原描述：数据来自两处：已保存的 `data/smart-select-history.json`（重启后仍在）和智能选线过程中的实时测量（`prefilterSites` 的前置测速、候选线路探测、当前线路复测）。
- 前置测速通过回调把结果并入延迟表（[prefilterSites](cmd/smart_runtime.go)），不为下拉框额外拨号。
- 管理台在选中的线路下面显示“最近连接延迟 42 ms（7 小时前） · 同一服务器入口：深圳”；没有测量过的线路显示“该线路还没有测速记录”，不会用 0 ms 或猜测值填充。
- 延迟只用于展示，不参与健康判断：延迟低不等于可用。

### 已通过的自动化检查

- `go test ./cmd -run 'TestSiteDetails|TestSiteLatency'`：历史加载、0/负数测量被丢弃、`snapshot()` 返回副本、nil 安全、同一入口标注与延迟合并。
- `go test ./internal/ui -run '^TestNativeWinFormsBehavior$'`：518 项原生检查通过（新增“显示 42 ms + 同入口”与“未测速提示”两条断言），截图 `artifacts/latency-ui-evidence/`。
- 全量 `go test ./internal/... ./cmd/...` 与 `go vet` 通过。

### 仍需实机与边界

- [ ] 跑一次智能选线后，各线路下面应出现实测毫秒数和“多久以前”；没有进过候选列表的线路保持“还没有测速记录”。
- [ ] 延迟数据来自 TCP 连接测速（前置预筛选）或完整探测（候选线路），两者口径不同；界面没有区分，判断“快慢”时以同一来源的前后对比为准。

---

## 20. 设置页分组与高级信息折叠（U5 完整版）

### 已实施

- 设置页按“常规 / 线路 / 维护 / 高级信息 / 关于”分组，组标题与内容一起排版；原先“退出程序”紧挨“更新 IP 数据库”的问题在删除 IP 库后已经消失，现在退出固定在页面最底部。
- 8 项诊断信息收进“高级信息”，默认折叠；展开后“关于”和“退出程序”整体下移，折叠后恢复原位（位置统一由 `LayoutSettings` 计算，不再依赖散落的固定坐标）。
- 顺带修掉了旧的宽度规则：原来“Left==0 且 Top>=74 的 Label 一律宽 100”是给诊断项标题用的，会误伤说明文字和新的分组标题；现在标题和值分别定位，正文占满可用宽度。
- 滚动条处理：先排一次拿到最终客户区宽度，再排一次，避免竖向滚动条出现后顶出横向滚动条。

### 已通过的自动化检查

- `go test ./internal/ui -run '^TestNativeWinFormsBehavior$'`：原生检查通过，新增断言——四个分组标题存在、退出按钮在常规/线路/维护所有条目下方、高级信息默认折叠、展开后退出下移且折叠后回到原位置；折叠态与展开态截图 `artifacts/settings-ui-evidence/`。
- 100/125/150/200% 缩放下「诊断值不被压缩」的既有断言继续通过。

### 仍需实机确认

- [ ] 100/125/150/200% 四档下逐页检查：分组标题不压字、高级信息展开后能滚到“退出程序”。
- [ ] 触屏/小窗口（900×600 最小尺寸）下设置页可滚动到底，不被页脚遮挡。

---

## 21. T3-1 第一步（1a）：把“状态 → 快照”从 main() 里搬出来

### 已实施

- 新增 [`buildDashboardSnapshot`](cmd/dashboard_snapshot.go)：`publishDashboard` 里 60 行的结构体拼装、站点名列表、智能选线字段搬运、`UpdatedAt` 全部搬进这个纯函数，输入是一个显式的 [`dashboardSnapshotInputs`](cmd/dashboard_snapshot.go)。`main()` 里只剩取状态、算 `connection_busy/can_disconnect`、写盘三件事。
- 行为不变：字段映射、`backend == "" → 未连接` 的默认值、`WebsiteGroups` 来自 `config.WebsiteGroups()` 而非 `Config`、`nil Config` 时输出空快照，都和原来一致。
- 目的：T3-1 要引入单 goroutine 事件循环时，快照构造必须先是一个不依赖闭包、可单测的纯函数，否则事件循环没法在任意时刻安全地“发布状态”。

### 已通过的自动化检查

- 新增 `cmd/dashboard_snapshot_test.go` 三组用例：状态/网关/名单/站点/延迟/白名单/维护/智能选线字段全量映射；断开时 backend 默认“未连接”；`Config` 为 nil 时为空快照但保留站点分组。
- 全量 `go vet` + `go test ./internal/... ./cmd/...` 通过，发布构建通过。

### 尚未做（T3-1 剩余步骤，按风险从低到高）

1. 1b：把 `applySplitRoutes` / `applyDomesticDirectStaticRoutes`（约 300 行，依赖 18 个闭包变量）搬成 `cmd/routes_apply.go` 里带依赖结构体的方法。**需要真实连接回归**（TUN/静态两条路径、部分失败、取消）。
2. 1c：`connectWithBestBackendContext` + `disconnectSessionContext` 同上。
3. 2：引入单 goroutine 事件循环（Connect / Disconnect / SwitchSite / SetMode / UpdateRules / NetworkChanged / BackendDied / Quit），耗时操作带 context 在后台跑、结果回投事件。
4. 3：删除 `modeSwitchMu / routeApplyMu / disconnectMu / splitModeChangeMu / ipdbUpdateMu(已删) / routeOpsMu` 等锁。

本轮只做了 1a：它是纯函数、零网络副作用，可以在没有真实 VPN 的环境下验证；1b/1c 直接改动连接与路由的时序，必须配合实机回归，不能靠单元测试兜底。

---

## 22. A2 前置步骤：收紧 `data` 目录权限

### 已实施

- 新增 [`installation.RestrictDirectory`](internal/installation/acl.go)：把目录 DACL 设为受保护（不再继承父目录），只保留 SYSTEM、Administrators、当前用户三个 ACE，并带继承标志。
- 程序启动时对 `<安装目录>\data` 收紧一次（[main.go](cmd/main.go)），失败只记日志不阻断启动；安装器在 `--install-payload` 之后也收紧一次（[installer](cmd/installer/main.go)），失败往 stderr 记一行。
- 这样即使程序装在 `Program Files` 之外，`data/dashboard-commands` 也不再对 Everyone/Users 开放——A2 的“普通进程可写命令目录”在 DACL 层面被堵上。

### 已通过的自动化检查

- `go test ./internal/installation -run TestRestrictDirectory`：收紧后 DACL 中含当前用户/SYSTEM/Administrators，且不含 Everyone、Users、Anonymous；`SE_DACL_PROTECTED` 已置位；已存在的子目录在收紧后仍可写、新建文件不再带宽权限；缺失路径返回错误。
- 全量 `go vet` + `go test ./internal/... ./cmd/...` 通过，发布构建通过。

### 仍需实机确认与边界

- [ ] 用**未提权**的普通进程尝试往 `data/dashboard-commands` 写文件，应当被拒绝（`Access is denied`）。当前用户 SID 仍在 DACL 里，真正拦住写的是“高完整性进程创建的对象带 High 标签 + no-write-up”，这条依赖完整性级别而不是 DACL，必须实测。
- [ ] 安装到 `Program Files` 与安装到用户目录两种情况分别验证一次。
- 命名管道（T3-5 的正式形态）还没做：需要给管道本身加 ACL，并且快照改为主动推送。Go 侧没有标准库命名管道，要么新增 `go-winio` 依赖，要么用 `windows.CreateNamedPipe` 手写实例循环 + 断线重连；两者都需要单独的回归窗口，建议单独一轮做。

---

## 23. T3-5 上半：管理台命令改走命名管道

### 已实施

- 新增 [`dashboard.StartPipe`](internal/dashboard/pipe.go)：用 `windows.CreateNamedPipe` 手写服务端，不引入第三方依赖。管道名 `\\.\pipe\AnyConnectSplitTunnel-dashboard`，字节模式、`PIPE_UNLIMITED_INSTANCES`，安全描述符只放行 SYSTEM / Administrators / 当前用户（与 §22 同一套 SID）。
- 实例循环：每个实例在独立 goroutine 里 `ConnectNamedPipe`，最多 4 个待连接实例，避免“换实例的瞬间连不上”；`ctx` 取消时断开所有实例。
- 协议：一行一个命令 JSON（与文件通道 `Command` 结构一致），服务端先 `Validate()` 再 dispatch，回一行 `{"ok":true}` 或 `{"ok":false,"error":...}`。
- 管理台（C#）[`CommandWriter`](native/ui-host/Host.cs) 优先连管道；连接失败（老版本主程序、实例被占满）退回文件命令目录，并记住“管道不可用”不再逐条重试；服务端明确拒绝时抛错而不是落成文件，避免重复执行。
- 文件通道整体保留：它是管道的回退路径，也是老版本兼容路径。

### 已通过的自动化检查

- `go test ./internal/dashboard -run TestPipeServer`：命令送达动作、非法命令在入口被拒且不 dispatch、连续三次连接都能处理、`ctx` 取消后不再接受新连接。
- 原生检查 530 项通过（新增 5 条）：管道命令到达服务端、管道成功时不额外落文件、服务端拒绝时抛错且不落文件、管道不可用时回退文件、`CommandWriter.PipeName` 可注入。
- **跨语言互通**（手工，可复跑）：`ANYCONNECT_PIPE_INTEROP_HOLD=1 go test ./internal/dashboard -run TestInteropHold` 起固定名管道，`csc` 编译的 C# 客户端连进去发 `view_log`，服务端日志出现 `interop command received: view_log`，客户端收到 `{"ok":true}`。
- 全量 `go vet` + `go test ./internal/... ./cmd/...` 通过。

### 尚未做

- **快照主动推送**：管理台仍在用 1 秒定时器读 `dashboard-state.json`。下一步可以复用同一条管道（服务端在写快照后向已连接客户端推一行），C# 改成后台读线程 + `BeginInvoke` 更新界面；文件快照保留为回退。
- 管道 ACL 的实际隔离效果与 §22 同源：当前用户 SID 在列，真正拦住未提权进程的是完整性级别，需要实机确认。
- [ ] 实机：连上 VPN 后连续点「断开/重连/切换模式/白名单增删」，确认命令都生效；关掉主程序后备用的文件通道仍能让老版本管理台工作。

---

## 24. T3-5 下半：快照主动推送

### 已实施

- 新增 [`dashboard.StartSnapshotPush`](internal/dashboard/snapshotpush.go)：第二条管道 `\\.\pipe\AnyConnectSplitTunnel-snapshot`，复用 §23 的实例循环，ACL 同一套 SID。
- `UpdateSnapshot` 写文件成功后把同一份快照推给所有订阅者；每帧都是完整状态，所以每个订阅者只有 1 个槽位——慢客户端丢旧帧、永远拿最新。
- 管理台 [`SnapshotSubscription`](native/ui-host/SnapshotSubscription.cs)：后台线程连管道、逐行读帧，`BeginInvoke` 回 UI 线程交给 `Apply`；连不上（老版本主程序）就保持 `Connected=false`，界面的 1 秒定时器继续读状态文件。
- 定时器逻辑改成“推送未连接时才读文件”，所以连接期间不再有每秒一次的文件读取；管道断开（主程序退出/重启）后自动回落到轮询。

### 已通过的自动化检查

- `go test ./internal/dashboard -run TestSnapshotPush`：帧送达并包含写入的 state/UpdatedAt；慢订阅者只拿到最新一帧；`ctx` 取消后订阅者读到 EOF。
- 原生检查 **531 项**通过（新增 1 条端到端）：在测试进程里起一个 `NamedPipeServerStream`（Out）代替主程序推一帧，管理台在不读状态文件的情况下变成「已连接 / 当前线路：推送线路」，截图 `artifacts/push-ui-evidence/`。
- 全量 `go vet` + `go test ./internal/... ./cmd/...` 通过。

### 仍需实机确认

- [ ] 打开管理台，观察 `dashboard-state.json` 的修改时间不再被读取驱动：断开/重连/切模式时界面应“跟手”刷新，延迟从最多 1 秒降到推送延迟。
- [ ] 强制结束主程序后管理台的表现（应当跟随退出；如果只断开管道，定时器要能接回来）。
- 回退路径（文件轮询）只在“主程序没起管道”时生效，实机需要用一个老版本主程序或临时改管道名验证一次。

---

## 25. 真实连接回归（2026-11-06 19:18–19:23，构建 19:16）

环境：本机 `bin\` 开发安装，后台 `openconnect_tun`，会话经 `api008620.ciscovnp.com`。
取证：`artifacts/regression-20261106/`（before / step-before-disconnect / step-after-reconnect / after-final 四份），
脚本 `tools/regression-collect.ps1`、`tools/regression-swap.ps1`、`tools/regression-drive.ps1`，
runbook 见 [`docs/real-connection-regression.md`](real-connection-regression.md)。

### 通过的项

| 场景 | 证据 |
| --- | --- |
| 启动 + 自动连接 | `Auto-connecting ... 03.国内专线-深圳节点` → 16 秒后 `OpenConnect TUN backend started` + `VPN connected successfully` |
| 两条管道注册 | `\\.\pipe\AnyConnectSplitTunnel-dashboard`、`-snapshot` 均存在 |
| 管道命令 | 经管道发 `diagnostics` 得到 `{"ok":true}`，快照随即出现 `network_health`/`maintenance_message` |
| 管理台推送/UI | 真实窗口显示「已连接 / 03.国内专线-深圳节点 / 最近连接延迟 827 ms（07-30 测速）· 同一服务器入口：05.国内专线-贵州节…」，截图 `artifacts/regression-20261106/dashboard-live.png` |
| 模式切换 | `Split mode changed to foreign_direct` → sing-box 重启 → 5 秒回到 connected；切回 `domestic_direct` 同样成功 |
| 路由变化自抑制（T2-1） | 两次切换后都是 `Local network changed (route); uplink unchanged (192.168.3.1 if 21), ignoring` |
| 白名单热更新（T2-8） | 加 `example.com`：`rule files updated without restarting sing-box: foreign_domains=42`；删掉后 41，`foreign_rule` 文件同步，全程没重启 sing-box |
| 断开清理 | `state=idle`、`backend=未连接`；openconnect/sing-box 进程消失；`AnyConnectSplitTun` 网卡消失；默认路由只剩 `192.168.3.1 if 21` |
| 重连 | `Reconnected with backend: openconnect_tun`，一次成功 |
| 退出清理 | `Quit cleanup completed`，进程/网卡/路由全部干净 |
| 数据目录 ACL（§22） | `Get-Acl bin\data`：SYSTEM / Administrators / MICRO-STAR\MSI 三条，`AreAccessRulesProtected = True` |

### 回归中发现并已修掉的问题

1. **`quit` 经管道发送时客户端读到 EOF**：服务端原来是「先 dispatch 再回复」，quit 在 dispatch 里就退出进程，
   客户端的 `CommandWriter` 读不到回复 → 当成管道故障 → 又把同一条命令写成文件（重复投递）。
   修复：服务端**先回复再执行**；客户端在“写入成功但没回复”时按已送达处理，不再回退文件通道。
   新增 `TestPipeServerRepliesBeforeDispatching` 锁住顺序。
2. 观察项（未改）：经管理台发起的断开在日志里仍记为 `Disconnect requested: tray menu`，来源标注不准确；
   不影响行为，后续可以把来源（dashboard/tray）传下去。

### 仍未覆盖

- [ ] 20 次以上连续重连的稳定性（本轮只做了 1 次真实重连，密码需要人工输入）。
- [ ] Wi-Fi/以太网切换、休眠唤醒后的自动恢复（T2 相关）。
- [ ] IPv6 出口正确性（本轮 `ipv6_split_enabled=false`，没有 IPv6 流量可验）。
- [ ] 覆盖安装升级路径与 4 档 DPI 的实机检查。

---

## 26. 2026-11-07 晚：补完智能选线删除、收紧命名管道、覆盖安装实测

### 已实施

- **智能选线删除收尾**。11-07 02:18–02:30 那一轮只删了 Go 端（`internal/smartselect`、`internal/codexprobe`、`cmd/smart_runtime.go`；`codex_mode`、`smart_select_*` 命令判为非法），`native/ui-host/Dashboard.cs` 仍引用已删除的 `Smart`、`Restore`、`lastResult`，C# 编译失败（12 个 CS0103）。本轮删除这些引用、选线状态处理和 `RecommendationForm`；`native/tests/NativeTests.cs` 同步删除选线用例，设置页可达性检查改为“测速全部节点”。
- **命名管道权限**（`internal/dashboard/pipe.go`）：DACL 由“SYSTEM + Administrators + 当前用户”改为 `D:P(A;;GA;;;SY)(A;;GA;;;BA)`。管理台由提权主程序启动，仍能连接；同一账户下未提权的进程被拒绝。`internal/dashboard` 不再依赖 `internal/installation`。
- **单条管道命令上限 64 KiB**（`maxPipeCommandBytes`），超限回复错误并断开。新增 `internal/dashboard/pipe_limits_test.go`，共 3 项。
- **§19 的数据来源描述已过时**：智能选线删除后，延迟只来自 `cmd/site_latency.go` 的 TCP 握手测速（启动 15 秒后测一轮，以及设置页“测速全部节点”），不再读取 `smart-select-history.json`。

### 已通过的检查

- `go vet ./cmd/... ./internal/...`：通过。
- 除 `internal/ui` 外的全部 Go 测试：通过。
- `tools/build-ui-host.ps1`：编译通过。
- `tools/package.ps1 -Version 1.0.14.0`：成功。打包的 sing-box 1.12.17 通过 24 个生成配置；OpenConnect v9.12-222-g6d2a883。安装包 SHA256 `F788C63ED999C4600C6C245932BAD0EC39C61515EC8B2DCAE70FF2C2F2BFA39D`。
- `go test ./internal/ui`：前两次运行中，`TestNativeWinFormsBehavior` 的进程备注项 “known name-only descriptions must show their identification limit” 失败；之后相同代码连续 3 次全部通过（528 项原生检查），包括用默认临时目录跑的一次。结论是偶发失败，不是逻辑错误。怀疑是临时目录里刚写的备注缓存被杀毒扫描占用，导致保存失败、显示“备注不可用”，但没有证据。已把这条检查的失败信息改成带上两个备注的实际值和缓存状态，下次再出现时可以直接定位。产品代码未改。

### 实机：覆盖安装 1.0.13.0 → 1.0.14.0

安装目录 `D:\project\anyconnect\bin`，安装前 TUN 后端处于已连接状态。

- [x] T2-12：22:23:26 旧版收到退出命令，`Disconnect requested: quit`，22:23:32 `Quit cleanup completed`，没有走强杀；`data\dashboard-commands` 无残留；新版 22:23:37 启动，22:23:56 TUN 后端重新连上。
- [x] 安装后只有一张 OpenConnect 隧道网卡和一张 sing-tun 网卡，没有残留。
- [x] T2-11：`bin` 目录 DACL 受保护，SYSTEM 和 Administrators 完全控制，Users 读取和执行，所有者 Administrators。原 ACL 备份在 `%TEMP%\anyconnect-bin-backup-20261107-222230\bin-acl.txt`，恢复命令 `icacls D:\project\anyconnect /restore <该文件>`。注意：开发目录原本对沙箱账户（如 `CodexSandboxUsers`）可写，现在它们不能再写 `bin\`。
- [x] T1-14：日志出现 `Ignoring configured openconnect.exe / sing-box.exe`（个人配置指向 `C:\ProgramData\chocolatey\bin\`），实际启动的是安装目录内的 `openconnect\openconnect.exe` 和 `tools\sing-box.exe`。
- [x] T1-13：主程序、管理台、卸载程序的文件版本都是 1.0.14.0。
- [x] 管道权限：提权进程能连上 `AnyConnectSplitTunnel-dashboard` 和 `AnyConnectSplitTunnel-snapshot`；`runas /trustlevel:0x20000` 启动的降权进程两个都被拒绝（访问被拒绝）。
- [x] 打开管理台点“查看日志”：命令送达，22:31:46 系统打开了日志目录（新的资源管理器进程），无残留命令文件、无错误。1.0.14.0 的日志不区分命令通道，所以这一次无法确认是否走的是管道；下面的改动补上了这条记录。

### 补充：命令通道日志（2026-11-07 晚，未进入 1.0.14.0 安装包）

- 主程序每收到一条管理台命令记一行：`Dashboard command received via pipe: <action>` 或 `via file: <action>`（`internal/dashboard/controller.go` 的 `dispatchFrom`）。只记动作名，不记域名、IP 等参数值。
- 测试：`internal/dashboard/command_channel_test.go` 共 3 项（管道来源、文件来源、不记参数值）。
- [ ] 下次装新包后，在管理台点一次“查看日志”，日志里应出现 `via pipe: view_log`；如果出现的是 `via file`，说明管理台没连上管道。
- 原先记录的“经管理台发起的断开在日志里记为 `tray menu`”已在 11-07 02:xx 那轮修复（`cmd/main.go` 的 `requestDisconnect` 区分来源）。

---

## 27. 1.0.15.0：日志降噪、sing-box 解析器、ISP 线路测速、冗余清理（2026-11-07 至 11-08）

### 已实施

- **sing-box 日志降噪**（`internal/tun/singbox_log.go`）。11-06 的日志共 5221 行，其中 4475 行（86%）是 sing-box 为每条被远端关闭的代理连接打的 `connection upload/download closed` ERROR。现在不再逐条写入，改为计数，每 10 分钟写一行 `sing-box: suppressed N connection-closed errors since HH:MM:SS`，进程退出时也补写一次。其他错误（拨号超时、DNS 失败等）照常记录；`log_level` 为 debug/trace 时逐条保留。ISP 凭据脱敏不变。测试 4 项。
- **`route.default_domain_resolver`**（`internal/tun/session.go`）：显式设为当前模式的 DNS 默认服务器，沿用旧行为，消除 sing-box 1.12 每次启动的弃用警告（1.14 会移除隐式行为）。
- **命令通道日志**：见 §26 补充。

### 已通过的检查

- `go vet ./cmd/... ./internal/...`、除 `internal/ui` 外全部 Go 测试：通过。
- `internal/tun` 用打包 sing-box 1.12.17 实跑：24 个生成配置检查、ISP stdin 配置、本地规则集热重载、新日志测试全部通过。
- `go test ./internal/ui`：528 项原生检查通过。
- `tools/package.ps1 -Version 1.0.15.0`：成功，安装包 SHA256 `B4262C36F0B50192B63EF0C0FFD123FC615B715BDE3286DC17619FE0D90DDB77`。

### 实机：覆盖安装 1.0.14.0 → 1.0.15.0（11-08 02:25，命令行按安装向导顺序执行）

- [x] `--prepare-overwrite` → 旧版 `Disconnect requested: quit` → `Quit cleanup completed`（02:25:51）。
- [x] 新版 02:26:00 启动（经计划任务 `AnyConnectSplitTunnel` 提权启动），02:26:19 自动连上 03 深圳；文件版本 1.0.15.0。
- [x] 日志：`deprecated` 0 条、`connection ... closed` 0 条、`Ignoring configured` 0 条（安装时清空了个人配置里指向 chocolatey 的 `openconnect_path` / `sing_box_path`，备份在 `%TEMP%\anyconnect-config-backup-20261108-022536.yaml`）。
- [x] 经管道发 `measure_sites`：日志出现 `Dashboard command received via pipe: measure_sites`，19/19 节点可达。
- [x] 只有 OpenConnect 和 sing-tun 两张网卡。
- 仍有：每次连接 2 行 `Ignoring ... found on PATH outside trusted directories`（PATH 里的 chocolatey shim 被拒绝后改用安装目录里的工具）。后续可让 `DetectExecutable` 先找安装目录再找 PATH。

### ISP 线路测速（11-07 22:46，美国静态 ISP，经 03 深圳 + SOCKS5）

| 项 | 03 深圳 | 美国静态 ISP |
|---|---|---|
| 出口 | 45.139.226.48 · SG | ISP 出口地址 · US |
| chatgpt.com 首字节（3 次中位） | 368 ms | 1862 ms |
| api.openai.com 首字节 | 607 ms | 1759 ms |
| 下载（download.pytorch.org，25 秒） | 5.0 Mbps | 5.1 Mbps |
| 失败 | 0 | 0 |

结论：带宽相同，首字节多约 1.2–1.5 秒（多一跳美国 SOCKS5 的代价）。它提供的是固定美国出口 IP，其他线路没有；不算“太慢”，**保留**。各测 1 轮，属于单次采样。

### 冗余清理（移动到 `D:\project\anyconnect-archive-20261107\`，清单 `ARCHIVE-MANIFEST.txt`，共 1.6 GB）

- 根目录误生成的 `cmd.exe`、三张 5 月的测试截图；`.tmp\gocache`、`.tmp\round3`、`.tmp\merge`；`.tmp-openconnect`；空目录 `tools\ipdb_seed`。
- `artifacts` 里 1.0.9–1.0.12 的发布工作目录、`package-staging`、`backups`、旧的 1.0.13 安装包和清单。
- `cmd\installer\payload` 里上次打包残留的内容（保留 `.gitignore`、`README.txt`）。
- `bin\` 下的 `anyconnect-split-whitelist-url-fix.exe`、`codexsitecheck.exe`、`ui-host-assembly.cs`、`ui-host.manifest`；`bin\data` 下已删除功能留下的 `china_ip_list.txt`、`smart-select-history.json`，以及旧的 `openconnect-lite.cmd`。
- 保留：文档引用的验收证据目录、`.tmp\ui-explicit-state-evidence`、回归记录、Android 相关内容、运行日志（程序按 7 天轮转）。
- 观察：启动测速 17/19 个节点可达；sing-box 解析 `api0090.ciscovnp.com`（土耳其）和 `api0082.ciscovnp.com`（韩国）超时。

### 决定

- D5：保留默认国外白名单里的 `pornhub.com`（用户决定，2026-11-07）。

---

## 28. 1.0.16.0：报告核对、查找顺序、登录页、本地 DNS、ISP QUIC（2026-11-08）

起因：先把“已完成的优化”逐条核对是否真的在代码里，再给“还没做的事”排优先级并落地。核对结论见当时的版本报告（已并入 `docs/report-1.1.0.html` 与 `docs/manual-verification-checklist.md`）；这里只记改动和验证。

### 已实施

- **CTRL_BREAK 只发给目标进程组**（`internal/tun/signal_helper_windows.go`）。原来
  `GenerateConsoleCtrlEvent(CTRL_BREAK_EVENT, 0)` 会把事件广播给共享该控制台的全部进程，负责
  发信号的辅助进程自己也在里面，被自己的信号打断后退出码是 `0xC000013A`，父进程据此认为
  “信号发不出去”，直接退化为强制结束。后台进程用 `CREATE_NEW_CONSOLE` 启动，本来就是该控制台
  的进程组组长（组 ID 等于 pid），所以第二个参数改成 pid 即可。复现：`ANYCONNECT_PACKAGED_SINGBOX`
  下跑 `TestPackagedSingBoxReloadsLocalRuleSet`，改前 `send backend CTRL_BREAK: exit status 0xc000013a`，
  改后日志出现 `shipped sing-box exited normally after hidden-console CTRL_BREAK`。
- **工具查找顺序改为“配置 → 安装目录 → PATH”**（`internal/tun/session.go` 的 `DetectExecutable`）。
  PATH 排在前面时，chocolatey 的 shim（`C:\ProgramData\chocolatey\bin\*.exe`）会先被找到、再被
  安全策略拒绝，于是每次连接都白刷两行 `Ignoring ... found on PATH outside trusted directories`。
  安装目录的探测逻辑抽成 `executableDir` + `installDirToolCandidates`，测试可替换。
  新增 `TestDetectExecutablePrefersInstallDirectoryOverPath`、`TestDetectExecutableFallsBackToPathVariable`，
  前者断言选中的是随包工具且日志里不出现 PATH 拒绝行。
- **登录窗口 604×811 → 604×558**（`native/ui-host/Host.cs`）。底部的“联系作者”二维码卡片
  （488×238）和单独的“充值说明”按钮改成一行两个文字链接，点开已有的 `ContactForm` / `RechargeForm`。
  新增 `Surface.Link`（无边框、无底色的按钮）。原生检查新增 5 项：窗口不超过 1366×728、
  两个链接存在、内嵌二维码已移除、两个链接可达。
- **本地 DNS 不再写死 114.114.114.114**（新增 `internal/tun/localdns_windows.go`）。
  用 `GetAdaptersAddresses`（IP Helper API，不启 PowerShell）按网卡名精确匹配物理网卡，取它
  上面 DHCP 下发的第一个 IPv4 DNS；环回、未指定、组播、链路本地地址一律排除；都没有才回退
  114.114.114.114。选择顺序是“配置强制值 → DHCP → 回退”，只在选中值变化时记一行日志。
  配置新增 `local_dns_server`（空=自动；非 IPv4 或写错时归一化为空，回退自动），已写进
  `configs/config.dist.yaml`。新增 `localdns_windows_test.go` 4 组测试（生成配置、可用性过滤、
  选择顺序、网卡名为空）。
- **ISP 线路上的 QUIC 提前拒绝**（`internal/tun/session.go`）。ISP 出口是 `"network":"tcp"` 的
  SOCKS5，白名单网站的 UDP/443 必然发不出去，只会先失败一次再回落 TCP。国内直连 + ISP 时，
  在写入白名单出站规则之前先按同一份白名单（域名和 CIDR 各一条）加 `reject` UDP/443；国内和
  其他直连流量不匹配这两条，QUIC 照常可用。`isp_test.go` 把这条差异显式化：剥掉这两条之后，
  ISP 链路和普通链路的路由必须逐字段相同。
- **快照推送可观测点**（`internal/dashboard/snapshotpush.go`）。管理台连上/断开各记一行
  `Dashboard snapshot push: client connected/disconnected (N active)`，新增 `Controller.PushClients()`。
  新增 `TestSnapshotPushReportsConnectedClients`（注意：断开的订阅者要等下一次发布快照、写帧
  失败后才会被清掉，生产里每个状态变化都发布，前后不到一秒）。
- **备注缓存替换加退避重试**（`native/ui-host/ProcessRemarks.cs`）。`File.Replace` 会因为目标文件
  被短暂占用报“无法删除要被替换的文件”，异常被包装成“备注缓存保存失败，未更新内存备注。请检查
  缓存目录写入权限”，把排查方向误导到权限上。这是 §26 里“怀疑是杀毒扫描占用但没有证据”的那条
  偶发失败的根因。改成 `PublishTemporary`：重试 5 次，间隔 40/80/120/160 ms。
- **测速探测测试去时钟粒度依赖**（`cmd/site_latency_test.go`）。Windows 上两次 `time.Now()`
  常落在同一个时钟 tick，环回握手量出来就是 0（实测约一半样本）。原断言“延迟必须大于 0”在整仓
  并行跑时约 50% 失败。改成“握手成功且在超时以内”，并连测 5 次；探测目标也从 `localhost`
  改成 `127.0.0.1`，避免解析 localhost 偶发超时。
- **进度文件被暂时占用不再取消连接**（`internal/ui/connection_progress.go`）。这是个真 bug，不是
  测试不稳定：进度窗口每 100 ms 轮询 `state.json`，杀毒扫描和索引服务也会短暂持有刚写完的临时
  文件，此时 `os.Rename` 覆盖目标会返回 `ERROR_ACCESS_DENIED`(5) / `ERROR_SHARING_VIOLATION`(32)。
  原代码把它当致命错误，`Update` / `FinishAfterCancellation` 都用 `failLocked` 收尾，而
  `failLocked` 会调用 `p.cancel()` —— 一次文件占用就能把整次连接取消，日志表现为
  “写入连接进度失败: rename … Access is denied” 或“关闭连接进度窗口失败: rename … Access is denied”。
  现在 `writeLocked` 对这三种占用错误重试 5 次（10/20/30/40 ms），其余错误立即返回。
  复现与验证：`go test ./internal/ui -run TestConnectionProgress -count=20`，改前 20 轮失败 5 次，
  改后 20 轮全通过。

### 已通过的检查（11-08 02:40–03:05）

- `go vet ./cmd/... ./internal/...`：通过。
- `go test ./internal/... ./cmd/... -count=1`：19/19 包全部通过。
- `go test ./internal/ui -run '^TestNativeWinFormsBehavior$'`：**532 项**通过，连续 3 轮稳定。
  1.0.15.0 打包时是 528；本轮改动前的源码实测 **527**（中间有一项检查被并掉），本轮 +5。
- `ANYCONNECT_PACKAGED_SINGBOX=bin\tools\sing-box.exe go test ./internal/tun -run TestPackagedSingBox`：
  24/24 生成配置通过，规则热重载、ISP stdin 配置、CTRL_BREAK 正常退出全部通过。
- `ANYCONNECT_PACKAGED_OPENCONNECT=bin\openconnect\openconnect.exe` 的 CTRL_BREAK 测试通过
  （TLS 握手卡住时仍走强制清理，与改动前一致）。
- 构建：`go build -trimpath -ldflags="-s -w" -o .tmp\verify\anyconnect-split.exe ./cmd/`
  → 7 056 384 字节；`tools\build-ui-host.ps1 -OutputPath .tmp\verify\anyconnect-ui.exe` → 323 584 字节。
  都没有覆盖 `bin\`。
- 登录页截图：`artifacts\login-shrink-20261108\024929.189497100\login.png` 与 `login-dpi-{100,125,150,200}.png`。

### 实机核对：本地 DNS 探测值（11-08 02:53）

| 网卡 | `Get-DnsClientServerAddress` | `systemDNSServers()` |
|---|---|---|
| WLAN 6（物理上行） | 192.168.1.1 | 192.168.1.1 |
| AnyConnectSplitTun（TUN） | 172.19.0.2 | 172.19.0.2（按网卡名，不会被选中） |
| api008620.ciscovnp.com（VPN 隧道） | 空 | 空 |
| vEthernet (WSL) | 空 | 空 |

### 实机：打包并覆盖安装 1.0.15.0 → 1.0.16.0（11-08 03:27–03:29）

- [x] `tools\package.ps1 -Version 1.0.16.0 -BuildDir .tmp\release-1.0.16` 成功；安装包
  69 495 296 字节，SHA-256 `6E38858D81F052FE2C9BFEBCACE9C88FF164B492FDDE265BC69EDF0A510F1FF2`；
  内置 OpenConnect v9.12-222-g6d2a883（22 个文件）、sing-box 1.12.17（35.2 MB）；
  打包期用系统 PATH 自检两个工具版本，并用打包的 sing-box 实跑 24 个生成配置全通过。
- [x] 旧版优雅退出：03:28:01 `Dashboard command received via file: quit` → 03:28:03 sing-box 退出 →
  03:28:08 OpenConnect 退出 → 03:28:12 `Quit cleanup completed`；`--prepare-overwrite` 用时 19.5 秒，
  主程序没有被强杀。
- [x] 03:28:22 写入 38 个文件；主程序 / 界面 / 卸载程序 / 注册表卸载项全部 1.0.16.0。
- [x] 03:28:33 公共桌面快捷方式、03:28:34 开始菜单快捷方式重建（`C:\Users\Public\Desktop\分流守卫.lnk`、
  `C:\ProgramData\Microsoft\Windows\Start Menu\Programs\分流守卫.lnk`）。
- [x] 03:28:40 新版启动 → 03:28:59 已连接（19 秒，与 1.0.15.0 相同）。
- [x] **本地 DNS 生效**：03:28:52 `Local DNS server: 192.168.1.1 (from "WLAN 6" DHCP)`，全程只记 1 行；
  `bin\data\sing-box-tun.json` 里 `dns-local = 192.168.1.1`（udp，detour direct-local）、
  `dns-vpn = 8.8.8.8`（tls，detour vpn-direct）、`final = dns-local`、`default_domain_resolver = dns-local`。
  `baidu.com` 解析到 124.237.177.164 / 111.63.65.247 / 110.242.74.102（国内地址）；
  `chatgpt.com` 解析到 104.18.32.47 / 172.64.155.209（Cloudflare）。
- [x] 日志干净：`Ignoring ... found on PATH` 0 条、`rename ... Access is denied` 0 条、
  `备注缓存保存失败` 0 条、degraded 0 条。
- [x] 推送观测点：`Dashboard snapshot push: client connected (1 active)` / `(2 active)` /
  `disconnected (1 active)`。
- [x] 命令通道：`tools\regression-drive.ps1 -Action measure_sites` 回复 `{"ok":true}`，日志
  `Dashboard command received via pipe: measure_sites`，19/19 节点可达。
- [x] 网卡：WLAN 6（21）、AnyConnectSplitTun（42）、OpenConnect 隧道（10），没有残留网卡。
- [x] 管理台 1.0.16.0 正常显示“已连接 · 03.国内专线-深圳节点 · 国内直连”，截图
  `artifacts\release-1.0.16\dashboard-1.0.16.png`。
- [x] 回滚素材：`artifacts\release-1.0.16\rollback\`（1.0.15.0 的两个 exe 与安装包）。
- 说明：`snapshot push` 的计数会短暂多算一个——订阅者断开要等下一次推帧才会被发现，
  日志里出现过 `(2 active)`；主程序每个状态变化都推帧，实际会在 1 秒内自愈。

### 还没验证

- [ ] 连续断开重连 20 次、Wi-Fi ↔ 网线切换、休眠唤醒、IPv6 出口、4 档 DPI（需要人在电脑旁操作网络和电源）。
- [ ] ISP 线路上打开一个走 QUIC 的白名单站点，确认浏览器直接走 TCP、不再先失败一次。
- [ ] 公司网 / 热点等换了网络环境后，若国内域名解析异常，可在 `bin\configs\config.yaml` 里填
  `local_dns_server: "114.114.114.114"` 回到旧行为（不用回滚版本）。

---

## 29. 实机验证（2026-11-08 11:55–13:20，运行版本 1.0.17.0）

**版本说明**：本机在 11:44 由另一次会话发布了 1.0.17.0 并覆盖安装（11:45:48 启动）。
本次实机验证跑的是 1.0.17.0。1.0.16.0 的改动仍在生效：启动日志 11:45:52 仍有
`Local DNS server: 192.168.1.1 (from "WLAN 6" DHCP)`，`Ignoring ... found on PATH` 全天 0 条
（仅 02:26 的 1.0.15 旧进程留下 2 条）。

### 29.1 连续断开/重连 20 次（12:59:39–12:08:02，工具 `tools/verify-reconnect-loop.ps1`）

| 指标 | 值 |
|---|---|
| 成功率 | **20/20** |
| 断开耗时 | 平均 2.93 s，最大 3.4 s |
| 重连耗时 | 平均 19.2 s，最大 33.5 s，最小 13.7 s |
| 降级 / 自动恢复 / 路由失败 / 连接失败 | 全部 0 次 |
| 期间日志 | 1151 行，无 `degraded`、无 `Routes cleaned ... 1 errors` |

结论：连续手动断开重连稳定，没有累积状态（每轮都是完整的断开 → 清理 → 重连 → TUN 就绪）。

**发现（UX 问题）**：手动「重连」这条路径每次都弹登录框，即使 `auto_connect: true` 且凭据已在
Windows 凭据管理器里。原因在 `cmd/main.go` 的 `OnReconnect` 调
`connectionInput(..., false, ...)`，`allowAuto=false` 时必定走 `ui.ShowLoginDialog`；启动时的
自动连接用的是 `allowAuto=true`，所以不弹。这 20 轮因此让用户手工输了 20 次密码。
自动恢复路径（见 29.2）不受影响，用的是内存里的凭据，不会弹框。

### 29.2 Wi-Fi 断网 / 自动恢复（两次，禁用/启用 `WLAN 6`）

**短断网 16 秒（12:09:31–12:09:47）**

- 12:09:34 `Local network changed (route); uplink default route unavailable: default gateway not found`
- 期间状态一直是 `connected`，没有触发程序级重连；OpenConnect 自己扛过去了：
  12:10:02 `TUN health: OpenConnect re-established the tunnel after 32s`
- 恢复后 `baidu=200`、`openai=421`（正常响应），网卡与路由无残留。
- 结论：十几秒的抖动不会白重连一次，符合设计。

**长断网 138 秒（12:10:23–12:12:41）**

| 时间 | 日志 | 含义 |
|---|---|---|
| 12:10:23 | `TUN health: OpenConnect reported a tunnel problem` | 隧道监测到异常 |
| 12:10:26 | `Local network changed (route); uplink default route unavailable` | 上行消失，等待 |
| 12:11:10 | `Tunnel health check decided to recover: Degraded, reconnecting for 47s, probe failures 2/3` | 超过 45 秒宽限，判为降级 |
| 12:11:10 | `VPN disconnected detected, cleaning routes before recovery...` | 先清理 |
| 12:11:11 | `Routes cleaned before recovery: 0 removed, 0 errors` | 没有残留路由 |
| 12:11:11 | `Automatic VPN recovery started after backend failure: site=03.国内专线-深圳节点` | 进入恢复 |
| 12:12:23 | （启用网卡） | 网络回来 |
| 12:12:28 | `Connecting final site for automatic recovery attempt 1` | 等网络就绪后才重连 |
| 12:12:39 | `Automatic VPN recovery succeeded on attempt 1` | **第 1 次尝试成功** |
| 12:12:40/45 | `uplink unchanged (192.168.1.1 if 21), ignoring` | 不会因为自己的路由变化再重连 |

- 从“网络恢复”到“已连接” **16.4 秒**；全程没有弹登录框（自动恢复用内存凭据）。
- 恢复后 TUN 索引从 42 变成 41、OpenConnect 隧道从 10 变成 40，程序按新索引重建了配置，没有报错。
- 恢复后 `baidu=200`、`chatgpt=200`，网卡只有 WLAN 6 + sing-tun + OpenConnect 隧道。

**发现（日志噪音）**：断网 120 秒内日志增加 **4877 行 `route ip+net : no such network interface`**
加 **167 行 `An invalid argument was supplied`**（同期 20 轮重连总共才 1151 行）。原因是
`bind_interface` 指向的物理网卡消失后，sing-box 对每个连接和每次 DNS 都打一条 ERROR。
这类行和 1.0.15 修掉的 `connection ... closed` 是同一类问题，建议也做计数汇总。

### 29.3 IPv6 出口（T1-5）

- 直接问 sing-box 的 DNS（`nslookup -type=AAAA <域名> 172.19.0.2`）：`chatgpt.com`、
  `claude.ai`、`github.com`、`api.openai.com` **全部 AAAA=0**；`Resolve-DnsName` 走系统解析器
  同样拿不到 AAAA（之前 12:00 那次拿到过，是重连抖动期间 DNS 客户端缓存里的旧结果）。
- 当前 IPv6 默认路由仍在 `WLAN 6`（`fe80::6ae9:5ff:febe:6734`），符合“TUN 只接管 IPv4、
  `ipv6_split_enabled=false`”的设计。
- `curl -6 https://chatgpt.com` / `www.google.com` 都拿不到地址（没有 AAAA），不会发起 IPv6 连接；
  IPv4 对照 `200` / `302`。
- 结论：T1-5 通过——白名单域名不会拿到 IPv6 地址，也就不会绕过 TUN 走 IPv6 直连。

### 29.4 美国静态 ISP 线路与 QUIC 规则

- 12:13:52 用管道 `select_site` 切到 `美国静态 ISP`，
  12:14:02 连上（用内存凭据，没有弹登录框）。
- **ISP 链路确实生效**：sing-box 命令行变成 `run --config stdin --directory ...`（ISP 模式配置
  不落盘，因为里面有 SOCKS 凭据）；`Get-NetTCPConnection` 看到 8 条以上
  `10.23.126.170:xxxxx → ISP 出口地址:443 Established`，属主是 sing-box，源地址是 VPN 隧道地址。
- **配置校验**：`ANYCONNECT_PACKAGED_SINGBOX=bin\tools\sing-box.exe go test ./internal/tun -run
  'TestPackagedSingBox|TestBuildSingBoxISPChain'` 通过；打包期另有 24 个生成配置（含
  `domestic-direct-isp-dns`）由真实 sing-box 1.12.17 接受。
- 12:15:11 切回 `03.国内专线-深圳节点`：sing-box 回到 `-c data\sing-box-tun.json`，
  `sing-box-tun.json` 12:15:14 重新落盘，到 ISP 出口地址 的 Established 连接回到 **0**，
  `baidu=200`、`chatgpt=200`。
- 未做的部分：没在浏览器里打开走 QUIC 的白名单站点做端到端观察。UDP/443 探测在本机无法区分
  “被 reject 丢掉”和“对端不回包”（三次探测全部超时，包括直连对照），所以 QUIC 这条只能算
  “配置级 + 运行态链路已验证”。

### 29.5 4 档 DPI

- 本机系统缩放是 **100%（96 DPI）**、2560×1440。改系统缩放需要注销，本轮没有做。
- 4 档渲染由原生界面测试覆盖：`TestNativeWinFormsBehavior` 在同机用真实 WinForms 按
  100/125/150/200% 渲染并截图（`artifacts/login-shrink-20261108/*/login-dpi-*.png`），
  532 项检查全部通过。

### 29.6 休眠唤醒

用户选择本轮跳过（本机只有 S0 低电量待机，没有 S3，也没有启用休眠）。这一项仍未验证。

### 29.7 本轮发现（未修，待决定）

1. **手动「重连」每次都弹登录框**（29.1）。`auto_connect` 已开、凭据已在凭据管理器里时，手动重连
   仍要求重新输入密码。建议：`OnReconnect` 在 `allowAuto=true` 且凭据可用时直接复用，和启动自动
   连接保持一致。
2. **断网时 sing-box 日志洪泛**（29.2）。建议把 `route ip+net : no such network interface` 和
   `An invalid argument was supplied` 加入 `internal/tun/singbox_log.go` 的噪音过滤（计数汇总），
   和 `connection ... closed` 同一套机制。
3. **快照推送计数在主程序空闲时会多算**（已在前文记录）：订阅者断开要等下一次推帧才会被回收；
   重连/网络变化期间实测同一秒内回收（11:59:45 connected → disconnected）。

---

## 30. 1.0.18.0：重连复用凭据、断网日志归并、默认名单单一数据源（2026-11-08 13:20–13:40）

上一轮（§29）实机验证暴露的两个问题和报告里一直没做的一项整理，这一轮一起落地。

### 已实施

- **手动「重连」复用已保存的凭据**（`cmd/main.go`）。新增 `reconnectInput`，按可信度挑凭据：
  当前会话内存里的 → 凭据管理器里已保存的（`auto_connect` 打开时）→ 都没有才弹登录框。
  `connectionInput` 以前固定 `allowAuto=false`，所以开着“记住密码”也要每次重输。
  顺带把 `credential.Read/Write/Delete` 和 `ui.ShowLoginDialog` 抽成可替换变量，测试不再碰真实
  凭据管理器、也不弹真实窗口。新增 `cmd/reconnect_test.go` 5 项。
- **断网时的 sing-box 日志归并**（`internal/tun/singbox_log.go`）。物理网卡消失后 sing-box 会对
  每个连接和每次 DNS 各打一条 `route ip+net : no such network interface` 或
  `An invalid argument was supplied`。现在每类只保留**第一条**（便于定位），其余按 10 分钟窗口
  计数汇总，和 `connection ... closed` 同一套节奏；`log_level` 为 debug/trace 时逐条保留。
  新增 `interfaceLossNoiseLabel` / `interfaceNoise`，测试 3 项。
- **默认名单单一数据源**（`internal/config`、`configs/config.dist.yaml`）。名单只写在
  `builtInDomesticDomainGroups` / `builtInForeignDomainGroups`（后者从原来的扁平列表改成分组，
  `defaultForeignDomains()` 变成摊平结果）。`configs/config.dist.yaml` 里两段名单改成
  `# >>> 以下名单由 internal/config 生成` 标记之间的生成内容，用
  `go test ./internal/config -run TestDistTemplateListsMatchBuiltInDefaults -update` 重写；
  `TestDistTemplateListsMatchBuiltInDefaults` 在两边不一致时失败，
  `TestDistTemplateParsesToBuiltInLists` 校验解析结果等于代码里的名单。
  生成前后逐条比对：**域名条目零增删**，只有分组注释的排版变化（`新浪 / 微博` → `新浪/微博`）。
  Android 端仍是独立的一份，尚未统一。

### 测试与构建

- `go vet ./cmd/... ./internal/...`：通过。
- `go test ./internal/... ./cmd/... -count=1`：**19/19 包通过**（含新增的 8 项）。
- 原生界面检查 532 项、24 个 sing-box 生成配置：通过。
- `tools/package.ps1 -Version 1.0.18.0`：成功。安装包 69 746 176 字节，
  SHA-256 `6B07BD6A22ADB982B5F894E3C99A3BA22DFA75F724AB429844B4320A7928346A`。
  回滚素材在 `artifacts/release-1.0.18/rollback/`（1.0.17.0 的两个 exe 与安装包）。

### 实机：覆盖安装 1.0.17.0 → 1.0.18.0（13:34）

- [x] `--prepare-overwrite` 10.3 秒正常退出，没有强杀；新版 13:34:29 启动，13:34:42 连上。
- [x] 启动日志：`Local DNS server: 192.168.1.1 (from "WLAN 6" DHCP)`；`Ignoring ... found on PATH` 0 条。
- [x] **重连不弹框**：13:34:50 经管道发 `reconnect`，日志 `Reconnecting with the current session
  credential: 03.国内专线-深圳节点`，13:35:01 `Reconnected with backend: openconnect_tun`，
  全程没有出现登录窗口（轮询 `anyconnect-ui` 的窗口标题确认）。
- [x] **断网噪音归并**：13:32:31–13:32:41 禁用 `WLAN 6` 10 秒，日志只新增 **20 行**（1.0.17 时
  16 秒断网是 1540 行、120 秒是 5151 行）；`no such network interface` 只留 1 条、
  `An invalid argument was supplied` 只留 1 条，恢复后状态仍为已连接。
- [x] 恢复后 `baidu=200`、`chatgpt=200`，网卡只有 WLAN 6 + sing-tun + OpenConnect 隧道。

### 事故：测试覆盖了真实 VPN 凭据（已修复并恢复）

- **现象**：13:27 装完 1.0.18.0 首次启动，自动连接报 `Login failed` / `VPN 认证失败`。
- **根因**：`TestConnectionInputPersistsRememberChoice` 为了覆盖“登录框勾记住”的分支，直接调用了
  `connectionInput`；我只给 `readCredential` 和 `showLoginDialog` 打了桩，**漏掉了
  `credential.Write`**，于是测试把使用者真实的 `AnyConnectSplitTunnel` 凭据写成了
  `remembered` / `secret`（凭据管理器回读确认 `user=remembered`、长度 6）。
- **修复**：把 `credential.Write` / `credential.Delete` 也抽成变量并在测试里打桩，新增
  `TestConnectionInputClearsCredentialWhenNotRemembered` 覆盖删除分支；`go test ./cmd` 复跑确认
  不再触碰真实凭据。
- **恢复**：用与应用相同的 `CredWrite`（generic，persist=local machine）写回 `Yyy12345` / 4 位密码，
  回读校验通过；重启后自动连接成功。
- **教训**：凡是会写系统状态的函数，测试里必须连“写”一起打桩，只桩读不桩写等于把测试数据写进
  真实账号。这一条以后作为改 `connectionInput` 的检查项。

---

## 31. 1.0.19.0：路由写入改 IP Helper API（2026-11-08 15:40–16:10）

报告里排了很久的那两项重构之一。上一轮没做的原因很具体：这台机器上 Cisco `vpncli` 被可信路径
检查拒了（11:45 日志），静态后端根本跑不起来，改了写入路径也没法验证。这个阻塞在 1.0.18 已经
解除（11:48 加的 `ProgramFilesDirs` 用 Known Folder API 取代环境变量），所以这轮可以做。

### 31.1 改了什么

- **写路由不再起 netsh 进程**（新增 `internal/route/ipforward_write_windows.go`）。用
  `CreateIpForwardEntry2` / `DeleteIpForwardEntry2` 直接写路由表：
  - `MIB_IPFORWARD_ROW2` 直接复用读表那套结构（104 字节，已有 `unsafe.Sizeof` 断言）；
  - `ERROR_OBJECT_ALREADY_EXISTS`（加路由时已存在）和 `ERROR_NOT_FOUND`（删路由时不存在）都
    视为成功——目标状态已经满足；
  - 只处理 IPv4。IPv6 的 `SitePrefixLength` 要求和 IPv4 不同，本机没有可验证的 IPv6 路由场景，
    整批退回 netsh，行为不变。
- **回退策略**（`internal/route/manager.go` 的 `createRouteTasks` / `deleteRouteTasks`）：
  API 整体不可用（模块/过程找不到、参数或权限错误）时整批退回 netsh；单条写失败则把错误交给
  调用方，走原来的“回读核对 + 逐条重试”。测试只注入 `scriptRunner` 时不碰真实路由表。
- **写完的回读核对加短重试**（`verifyRouteTasks` / `verifyDeletedTasks`，最多 3 次、间隔 40 ms）。
  实测刚写完的路由不一定立刻出现在 `GetIpForwardEntry2` 里，旧代码会判成“写了但没生效”，
  于是不记录、断开时也不删——这正是留下 `0.0.0.0/1` 这类孤儿路由的原因。
- **上行链路判定按网卡描述排除 Cisco 网卡**（`internal/monitor/ipforward.go`）。
  `isVirtualAdapterIndex` 原来只看网卡名，而 Cisco Secure Client 的网卡在中文系统上叫
  **“以太网 2”**，只有描述里才是 “Cisco AnyConnect Virtual Miniport Adapter”。结果静态后端连上后，
  它的默认路由（`10.26.0.1 if 9`）被当成物理上行，`netwatch` 看到网关从 `192.168.1.1` 变成
  `10.x.x.x` 就整链重连——实测**每 20 秒重连一次**，静态后端根本没法用。现在按描述判断。
- **去抖队列溢出只记一行日志**（`internal/netwatch/netwatch.go`）。一次写上百条路由会让
  `NotifyRouteChange2` 连续触发，队列（容量 8）溢出后原代码逐条打日志，实测一次连接刷了
  **4042 行**。现在每次溢出只记一行，队列恢复后再重置。

### 31.2 验证

| 项 | 结果 |
|---|---|
| `go vet` | 通过 |
| `go test ./internal/... ./cmd/...` | **19/19 包通过**（新增 route 8 项、monitor 1 项、netwatch 1 项） |
| 实机写/删往返 | `ANYCONNECT_LIVE_ROUTE_WRITE=1` 用 TEST-NET-2 `198.51.100.0/24` 真实创建 → 回读确认 → 重复创建不报错 → 删除 → 确认消失 → 重复删除不报错；跑完无残留 |
| IPv6 回退 | 单测断言含 IPv6 任务的批次整批走 netsh |

**实机：cisco_static 后端（把 `traffic_backend` 改成 `cisco_static` 后重启）**

| 项 | 1.0.18（netsh） | 1.0.19（IP Helper） |
|---|---|---|
| 分流旁路路由 | `Route batch add failed (1-3/3): 对象已存在`，`1 added, 2 errors` | `Route batch added via IP Helper API: 3 route(s)`，**3 added, 0 errors** |
| 白名单 VPN 路由 | `Route batch reported success but 75/101 routes are missing`，逐条重试 | `via IP Helper API: 89 route(s)`，**89 added, 0 errors** |
| 重连 | 约 20 秒一次（`uplink 192.168.1.1 -> 10.x.x.x`） | **0 次**（`uplink unchanged (192.168.1.1 if 21), ignoring`） |
| 网络 | `chatgpt.com` 000 | `baidu=200`、`chatgpt=200` |
| netwatch 队列满日志 | 1242 行 / 3 分钟 | **0 行** |

**遗留（未修，需要单独一轮）**：静态后端的路由账目仍然不可靠——向 VPN 网卡写的 89 条路由在
会话中途从表里消失了（`applied_vpn_routes.json` 仍记着它们，应用没有感知），而国内直连那批
路由有 190 多条没有出现在 `applied_routes.json` 里。旧版 netsh 也有同样现象（`75/101 missing`），
不是这轮引入的。要修得先弄清 Cisco 网卡在会话中途重建时系统如何丢弃绑定路由，属于另一件事。

### 31.3 构建与安装

- `tools/package.ps1 -Version 1.0.19.0`：成功。安装包 69 757 952 字节，
  SHA-256 `12FEC3F299E76CDED091187D474798B0E2A0CD0AACEC0E4B608C8847593517F7`。
- 回滚素材：`artifacts/release-1.0.19/rollback/`（1.0.18.0 的两个 exe 与卸载程序）。
- 覆盖安装后：`state=connected`、`backend=openconnect_tun`、`Local DNS server: 192.168.1.1`、
  `Ignoring ... found on PATH` 0 条、`baidu=200`、`chatgpt=200`。
- 期间把这台机器的路由表清干净过：清掉测试留下的 `0.0.0.0/1`、`128.0.0.0/1` 以及静态后端
  未跟踪的国内直连路由，现在只剩 OpenConnect 传输路由和受保护的那条。

---

## 32. 1.0.20.0：拆分 main() 第一步——路由应用搬出 main()（2026-11-08 16:48–17:00）

拆 `main()` 计划里的第 1 步。选它先做的原因：这段逻辑最容易出 bug（路由写一半、取消、降级
判定），而且它依赖的闭包最多，先把它抽干净，后面两步才好动。

### 32.1 改了什么

- **新增 `cmd/route_apply.go`**：把 `applySplitRoutes` 和 `applyDomesticDirectStaticRoutes` 两个
  闭包（原 main() 里 1388–1648 行，共 261 行）搬成 `routeApplier` 的方法：
  - `apply(forceRefresh bool)`：TUN 后端刷新 sing-box 规则文件；静态后端写路由表；
  - `applyDomesticDirect(ctx, forceRefresh)`：国内直连模式在静态后端上的实现
    （两条 /1 走本地网关 + 国外白名单走 VPN）。
  - 依赖全部收进 `routeApplierDeps`（20 个字段），没有隐式共享状态。为了能注入假实现，
    定义了 4 个窄接口：`routeStatusSink`（托盘）、`vpnStateSink`（状态机）、
    `staticRouteStore`（路由表）、`tunRuleRefresher`（TUN 会话）——`*tray.Tray`、`*monitor.Monitor`、
    `*route.Manager`、`*tun.Session` 天然满足，这几个包一行都没改。
- **main() 只留依赖装配**：`routeApplier := newRouteApplier(...)` + `applySplitRoutes := routeApplier.apply`。
  顺带删掉只被它使用的 `routeProgress` / `routeProgressBetween`；`cleanupProgress` 因为断开和恢复也用，
  保留在 main() 里通过 deps 传进去。
- 平移过程中保持行为一致，逐项核对过：`SetVPNRouteTarget` 调用点、`route_partial` 的快速返回、
  静态回退的状态文案、失败条数、取消检查位置、`SetConnectionState("connecting","routes")` 的进度回调，
  以及全部日志文案。

### 32.2 规模

| 项 | 改前 | 改后 |
|---|---|---|
| `cmd/main.go` | 2555 行 | 2335 行 |
| `main()` 本体 | 1998 行 | **1778 行** |
| `cmd/route_apply.go` | — | 371 行（含依赖结构体说明） |

### 32.3 测试（这是搬出来的主要收益）

新增 `cmd/route_apply_test.go` 9 项，用假托盘/假路由表/假 TUN/假状态机断言以前只能靠真机看的行为：

- TUN 后端只刷新规则文件，**不碰路由表**；
- 国内直连 + 静态后端：先写 `0.0.0.0/1`、`128.0.0.0/1` 和受保护 `/32`，再把白名单指到 VPN；
- 白名单 2 条写失败 → 报“分流路由部分写入失败：2 条未生效”，且**不算连接完成**；
- 全隧道不写路由，只显示“分流已关闭”；
- 排队的 Connected 事件晚于取消到达 → 直接返回；已取消的上下文不刷新规则；
- TUN 刷新失败 → 报“TUN 分流刷新失败”，不置完成；
- TUN 生效且国内直连时通知“待保存的白名单已生效”；
- `route_partial` 状态不允许复用已写路由；`auto` 退回 Cisco 才叫“静态回退”。

### 32.4 验证

- `go vet ./cmd/... ./internal/...`：通过。
- `go test ./internal/... ./cmd/... -count=1`：**19/19 包通过**。
- `tools/package.ps1 -Version 1.0.20.0`：成功。安装包 69 767 168 字节，
  SHA-256 `7A8FD11811112D944CECCA5501E65D066A46926D4C5334DBE285B24C292949C2`。
- 实机（16:55 安装后）：
  - [x] 启动 13 秒内自动连上，`state=connected`、`backend=openconnect_tun`；
  - [x] 切「VPN 优先」→ 日志 `Split mode changed to foreign_direct` +
    `OpenConnect TUN routes refreshed: split=true direct_cidrs=0 protected_cidrs=1`，
    `baidu=200`、`chatgpt=200`（走的是 `apply(forceRefresh=true)` → `Tun.Refresh`）；
  - [x] 切回「国内直连」→ 同样刷新一次，两个站点仍然 200；
  - [x] 经管道 `reconnect`：`Reconnecting with the current session credential`，无登录框，
    重连后 `apply(false)` 正常，两个站点 200；
  - [x] `Local network changed (route); uplink unchanged (192.168.1.1 if 21), ignoring`——
    自己刷新路由没有触发误判重连。

### 32.5 还没做（第 2、3 步）

- 第 2 步：`connectWithBestBackendContext` / `disconnectSessionContext` 的编排 → `cmd/connect_flow.go`。
- 第 3 步：启动序列按注释里的 0–13 段拆成步骤函数，`main()` 只留“构造依赖 + 调用”。

建议按同样做法：一次搬一块，搬完跑全量测试 + 一次真实重连，确认没问题再进下一块。

---

## 33. 1.0.21.0：拆分 main() 第二步——连接/断开编排搬出 main()（2026-11-08 17:00–17:10）

### 33.1 改了什么

- **新增 `cmd/connect_flow.go`**：把 `connectWithBestBackendContext`、`disconnectSessionContext`、
  `connectFinalSiteContext`、`connectFinalSite`、`recoverUnexpectedDisconnect` 五个闭包（原
  main() 里约 300 行）搬成 `connectFlow` 的方法；顺带把只服务它们的
  `protectedServerCIDRs`、`loadSplitCIDRsForSite`、`tunDirectCIDRsForSite`、`targetBaseSplitCIDRs`、
  `targetSplitCIDRs` 一起搬过去。
  - 方法：`connect`（选后端：TUN → 失败回退 Cisco）、`disconnect`、`disconnectBackground`、
    `connectFinalSite`、`connectFinalSiteBackground`、`recover`（退避重连）。
  - 依赖收进 `connectFlowDeps`，4 个窄接口：`connectTun` / `connectTray` / `connectMonitor` /
    `connectRouteCleaner`，`*tun.Session`、`*tray.Tray`、`*monitor.Monitor`、`*route.Manager`
    天然满足，这四个包没改。
- **main() 里只留装配**：`newConnectFlow(...)` + 5 个别名；断开互斥锁留在 main 层
  （`disconnectSession` 包一层 `disconnectMu`），保证托盘/管理台/恢复流程之间仍然串行。
- 为了把“首次连接之前就需要的依赖”凑齐，把 `connectionState` 和
  “路由表 + 状态机 + 路由操作上下文 + cleanupProgress”这段初始化上移到首次连接循环之前。
  这段只有构造、没有副作用（`route.NewManager` / `monitor.NewWithStatusDetector`），
  执行顺序变化不影响行为。

### 33.2 规模

| 项 | 改前 | 改后 |
|---|---|---|
| `main()` 本体 | 1778 行 | **1479 行** |
| `cmd/connect_flow.go` | — | 471 行 |
| 累计（相对拆前 1998 行） | — | −519 行 |

### 33.3 测试

新增 `cmd/connect_flow_test.go` 7 项，用假 TUN / 假托盘 / 假路由表断言：

- TUN 启动成功 → 选 TUN 并把后端记下来，`SplitEnabled` 传进会话；
- 配置写死 `cisco_static` 时**不会**启动 TUN；
- `auto` 模式下 TUN 失败、又没有 vpncli → 报“找不到 vpncli”，且失败的 TUN 会被 Stop；
- `connectFinalSite` 记录会话凭据、托盘站点、监控状态；
- 断开：停 TUN、清路由、后端清空、状态回 idle；
- 路由没清干净 → 返回“N 条分流路由未清理”并显示断开清理失败；
- 自动恢复在没有凭据时直接放弃并提示重新登录（不发起连接）。

### 33.4 验证

- `go vet ./cmd/... ./internal/...`：通过。
- `go test ./internal/... ./cmd/... -count=1`：**19/19 包通过**。
- `tools/package.ps1 -Version 1.0.21.0`：成功。安装包 69 769 216 字节，
  SHA-256 `41FAA2869E4B0398AD15ACBA8DADFD4BF3DE5F4AFEF58AE01AABEBD97493B5D9`。
- 实机（17:05 覆盖安装后）：
  - [x] 启动自动连上，`backend=openconnect_tun`；
  - [x] 切「VPN 优先」→ `baidu=200 chatgpt=200`；切回「国内直连」→ 仍 200；
  - [x] 经管道重连：无登录框，`Reconnected with backend: openconnect_tun`，两站点 200；
  - [x] 经管理台断开 → `state=idle`、路由清理 0 残留；再连 → 已连接、两站点 200。

### 33.5 第三步为什么没在这一轮落地

第三步的目标是“启动序列按注释里的 0–13 段拆成步骤函数，`main()` 只留构造依赖 + 调用”。
动手前先数了一遍：`main()` 里还有 **100 个顶层声明**（35 个闭包 + 约 20 个原子量/互斥量 +
约 45 个值）。要拆成步骤函数，这些声明必须变成 `app` 结构体的**带类型字段**——类型不能从
`:=` 自动推断（`dataDir := filepath.Join(...)` 之类），得逐个确认，然后把 60 多个闭包改成方法、
把上百处调用点改成 `a.xxx`。

这已经不是“再搬一块”的规模，而是一次重写整个入口文件；一旦中途出错，留下的是跑不起来的
主程序，比现在的 1479 行更糟。所以这一轮停在第二步，第三步单独开一轮做，步骤是：

1. 建 `cmd/app.go` 的 `app` 结构体（先只放字段和 `newApp()`，`run()` 里先原样调用旧逻辑）；
2. 按启动顺序把 0–13 段逐个改成方法，每改一段编译一次；
3. 最后把托盘/管理台的 `actions` 装配也收进 `wireActions()`，`main()` 剩三行。

---

## 34. 1.0.23.0：拆分 main() 第三步——启动序列搬进 app 结构体（2026-11-08 17:35–17:52）

拆 `main()` 的最后一步，也是最重的一步：把 `main()` 里剩下的 100 个顶层声明
（35 个闭包 + 约 20 个原子量/互斥量 + 约 45 个值）全部变成 `app` 的字段，
再把启动序列拆成按注释编号的步骤方法。

### 34.1 怎么做的（可复用的做法）

1. 写了一个一次性重构工具（`.tmp/refactor`，用 `go/scanner` 只改标识符、跳过字符串和注释），
   把 `main()` 里的裸标识符批量改成 `a.xxx`，`x := ...` 改成 `a.x = ...`，`var x T` 直接删掉。
   跑完删掉工具，不进产品代码。
2. 用花括号配平把 35 个闭包整体上移成 `func (a *app) xxx(...)` 方法。
3. 按注释里的编号切分 `run()`，每段包成一个 `startupXxx()` 方法，`run()` 只剩调用序列。
4. 把启动方法和辅助方法分别挪进 `startup.go` / `app_helpers.go`，`main.go` 回到 501 行。

### 34.2 现在的结构

| 文件 | 行数 | 放什么 |
|---|---|---|
| `cmd/main.go` | 501 | `main()`（5 行）与包级辅助函数 |
| `cmd/app.go` | 110 | `app` 结构体：76 个字段，按启动步骤分组注释 |
| `cmd/startup.go` | 1003 | `run()`（20 行）+ 8 个启动步骤 + `wireTray` / `wireDashboard` / `watchState` |
| `cmd/app_helpers.go` | 491 | 35 个辅助方法（日志、配置、进度、状态、路由操作上下文、网络变化、动作） |
| `cmd/connect_flow.go` | 471 | 连接/断开/恢复（§33） |
| `cmd/route_apply.go` | 371 | 路由应用（§32） |

`main()` 现在是：

```go
func main() {
	a := &app{}
	a.run()
}
```

`run()` 是：

```go
func (a *app) run() {
	// 信号辅助进程模式
	if !a.startupProcess() {
		return
	}
	defer a.closeLog()
	a.startupConfig()
	a.startupRuntime()
	a.startupCleanup()
	a.startupGateways()
	a.startupMonitor()
	a.startupRouting()
	a.startupServe()   // wireTray → wireDashboard → watchState（常驻）
}
```

规模变化：`main()` 从 **1998 行 → 5 行**，`cmd/main.go` 从 2555 → 501 行。

### 34.3 拆分时踩到并修掉的两个坑

- **`defer a.closeLog()` 被留在了步骤方法里**：那样日志会在 `startupProcess` 返回时立刻关闭。
  已把 defer 提到 `run()`，并把该步骤改成返回 `bool`——日志创建失败时 `run()` 直接返回，
  不会带着 nil 写日志器往下跑。
- **跨步骤的局部变量**：`selectedSite` / `username` / `password` / `ok` / `cliPath` / `initialProgress`
  原本是 `main()` 的局部变量，被后面的步骤和闭包捕获。已全部改成字段，并把两处
  `a.initialProgress, err = ...` 改成局部 `progress` 再赋给字段，避免共享 `err`。

### 34.4 验证

- `go vet ./cmd/... ./internal/...`：通过。
- `go test ./internal/... ./cmd/... -count=1`：**19/19 包通过**。
- `tools/package.ps1 -Version 1.0.23.0`：成功。安装包 69 740 032 字节，
  SHA-256 `55A3A67D49B64643C7DE9E6E1CD6A05CCA589D3FD989960C62D98FFFFA8D0DCD`。
- 实机（17:48 覆盖安装后）：
  - [x] 启动链路完整：`starting` → 桌面就绪 → 托盘 → 自动连接 → 网关检测 → 隧道 → 本地 DNS → `connected`；
  - [x] 两种模式互切：`foreign_direct` 和 `domestic_direct` 各一次，均 `baidu=200 chatgpt=200`；
  - [x] 重连：无登录框，重连后 200/200；
  - [x] 断开 → `idle` → 再连：200/200；
  - [x] 托盘/管理台动作：`view_log`、`diagnostics`、`measure_sites` 全部 `{"ok":true}`，连接不断；
  - [x] 退出：`Quit cleanup completed`，进程退出，NetMgmt 路由从 5 条回落到 2 条系统自带；
  - [x] 重启：再次完整走一遍启动序列并连上，200/200。

### 34.5 拆完之后

`main()` 里只剩“建 app、跑起来”，启动顺序集中在 `run()` 的 8 行调用里。以后改启动流程，
先看 `startup.go` 的对应步骤；改连接/断开看 `connect_flow.go`；改路由看 `route_apply.go`。
三个文件都有对应的单测，改之前先跑对应的测试。

### 未落地（原因见报告第八节）

- 静态后端 `netsh -f` 写入改 IP Helper API（需要回归窗口；当前跑的是 TUN 后端，这条路径没有活的验证环境）。
- 拆分 `cmd/main.go` 的 `main()`（2354 行，`main()` 本体约 1960 行、50 多个闭包）。
- 默认名单单一数据源（需要同时动 Android）。
- `-race`：本机 `CGO_ENABLED=0`，PATH 里没有 gcc / clang。

---

## 35. 1.1.2.0：服务器拒绝凭据后不再拿旧密码反复重试（2026-11-08 21:50–22:12）

起因：1.0.18 为了“重连不用再输密码”，让重连优先复用会话内存里的凭据。但没有任何地方
在**认证失败**后清掉它。于是服务商那边改了或重置了密码之后：程序能正确显示“VPN 认证失败”，
可是点“重试 / 重新连接”仍然拿内存里的旧密码去连，登录框永远不出来，只能退出程序重开。

### 35.1 改了什么

1. **识别“服务器明确拒绝”**（`internal/tun/session.go`）：OpenConnect 真实输出依次是
   `Login failed.` / `User input required in non-interactive mode` / `Failed to complete authentication`。
   只认前两行；第三行不能单独认——认证阶段连不上服务器（DNS 失败、TLS 中断）时也会打它，
   误判会让自动恢复停掉、作废密码、弹登录框。
2. **返回可判定的错误**：`ErrOpenConnectAuthentication`。
3. **作废内存凭据**（`cmd/session_state.go`）：`RejectCredential()` 清空密码、置 `LoginRequired`，
   站点和账号保留作登录框预填值；成功连接时 `Set()` 自动解除标记。
4. **在唯一的汇合点处理**（`cmd/connect_flow.go`）：所有连接入口（启动、手动重连、自动恢复、
   换网、切线路）都经过 `connect`，在那里调用 `RejectCredential()`。`auto` 模式下认证失败
   **不会**回退 Cisco（`shouldFallbackFromOpenConnect` 对认证错误返回 false），避免拿同一组
   错密码再去撞一次服务器。
5. **重连先看标记**（`cmd/main.go` 的 `reconnectInput`）：`LoginRequired` 时跳过“内存凭据”和
   “已保存凭据”两步，直接弹登录框，预填线路与账号；“记住”默认沿用原来的选择。
6. **后台路径主动提示**（`cmd/app_helpers.go` 的 `promptRelogin`）：自动恢复、换网重连、切换
   线路被拒绝时，先弹一个说明框（“服务器拒绝了当前账号或密码，已停止自动重连”），点确定后
   走重连 → 登录框。同一时间只弹一组。
7. **用户输入的新凭据会覆盖旧的**：勾选“记住”时 `promptLogin` 调 `writeCredential` 覆盖
   Windows 凭据管理器里的那一组，并更新 `saved_username` / `auto_connect`；不勾则删除已保存
   的凭据。这一条是本次要求的重点，有单测断言。
8. **顺带把解析失败日志收口**（`internal/domainroute/resolver.go`）：原来每个解析失败的域名
   打一行，名单约 150 个域名，断网重连一次实测刷 1024 行；现在一次解析只汇总一行
   （失败数/总数 + 前三条样例）。

### 35.2 测试

新增/更新 12 项：

- `internal/tun`：`TestIsOpenConnectAuthFailureLine`（真实输出逐行判定）、
  `TestWaitForVPNInterfaceReturnsAuthFailureWhenOpenConnectRejectsLogin`；
- `cmd`（连接流程）：认证失败 → 会话密码被清空且置 `LoginRequired`；非认证失败 → 凭据保留；
- `cmd`（重连）：拒绝后弹框且**不读**已保存凭据、新密码写回凭据管理器、
  改账号时新账号覆盖旧账号、点取消不动已保存凭据且保持 `LoginRequired`、
  `RejectCredential` 只清密码保留预填值。

全量：`go vet` 通过，`go test ./cmd/... ./internal/... -count=1` **19 个包通过**，
`gofmt -l` 无输出。

### 35.3 实机验证（1.1.2.0，22:10 覆盖安装）

- [x] 启动自动连上，`baidu=200`、`chatgpt=200`；
- [x] 正常重连：**不弹登录框**（确认没有把“每次重连都弹框”的旧行为带回来）；
- [x] 两种模式互切各一次，切完仍 200；
- [x] 日志里没有旧格式的逐域名解析失败行。
- 未做实机认证失败：需要在服务商侧用错密码去试，有锁号风险。该路径由单测覆盖，
  且识别用的三行文案取自 2026-11-08 两次真实认证失败的日志。

### 35.4 已知边界

- **Cisco 静态后端**不做认证失败识别：`vpncli` 的输出没有稳定特征，要拿到特征就得用错密码
  去撞服务器（有锁号风险），所以保持现状。用静态后端且改了密码时，仍建议退出程序重开
  （启动时的失败重试一定会弹登录框）。
- 浏览器/管理台里“重新连接”和进度窗口的“重试”是两条入口，都已覆盖：前者走
  `reconnectInput`（看 `LoginRequired`），后者在启动连接循环里固定弹登录框。
