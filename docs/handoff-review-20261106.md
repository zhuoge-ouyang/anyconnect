# Handoff：分流守卫代码审阅与改进计划（完整版）

| 项目 | 内容 |
|---|---|
| 文档版本 | v2：合并第一轮和第二轮审阅，取代之前的版本 |
| 日期 | 2026-11-06 |
| 代码基线 | 本对话 worktree 快照：HEAD `55c43e6` 加上会话开始前已有的未提交改动 |
| **不包含** | 你之后在 `D:\project\anyconnect` 里做的修改（本对话无权访问源目录） |
| 范围 | Windows 主程序（`cmd/`、`internal/`）、原生 UI（`native/ui-host/`）、安装与打包；Android 不在范围内 |

---

## 0. 怎么用这份文档

1. 先看 §1，了解基线和已经做过的检查。
2. 动手前先对 §3 的 6 个决策拍板。
3. 按 §5 分批执行。每个任务都写了位置、改法和验收标准，可以单独提交。§6 的对照表用来确认没有遗漏。
4. 每批结束后跑一遍 §7 的验证清单。
5. 改完想让我复核：在桌面程序里把 `D:\project\anyconnect` 加为本对话的只读参考目录，或者同步 worktree。我会按任务编号逐条核对。

---

## 1. 基线与验证记录

| 检查 | 结果 |
|---|---|
| `go vet ./cmd/... ./internal/...` | 通过 |
| `go test -count=1`（除 `internal/ui` 外的全部包） | 全部通过；`internal/credential` 没有测试文件 |
| `internal/ui` 原生 WinForms 测试 | 未运行：会在桌面上弹出真实窗口 |
| `go test -race` | 无法运行：本机 `CGO_ENABLED=0`，也没有 gcc |
| 实机运行、连接 VPN、修改路由 | 未执行 |

结论来自静态阅读加上表中的测试。标“需验证”的条目，实施前必须先实测（见 §8）。

---

## 2. 项目速览

```
托盘(internal/tray, systray) ─┐
管理台(native/ui-host C# WinForms) ── JSON 文件轮询 ──┤  命令 0.5s / 快照 1s（internal/dashboard）
monitor(internal/monitor, 每 5s 检测) ───────────────┼─ cmd/main.go：main() 约 1900 行闭包
                                                      │   负责连接、恢复、智能选线、白名单、模式切换
                                                      ├─ TUN 后端(internal/tun)：openconnect(Wintun) + sing-box TUN
                                                      └─ 静态后端(internal/vpn + internal/route)：vpncli + netsh 批量路由
安装器(cmd/installer) → 释放 payload、写注册表、建快捷方式；开机自启 = 计划任务 ONLOGON /RL HIGHEST
```

- 默认模式是 `split_mode: domestic_direct`：默认直连，只有国外白名单走 VPN。
- 打包的 sing-box 是 1.12.17（见 `docs/whitelist-audit-20260930.md`）。
- 风险最高的文件：
  - `cmd/main.go`：编排中心。
  - `internal/tun/session.go`：启动和结束进程，生成 sing-box 配置。
  - `internal/route/manager.go`：写系统路由。
  - `internal/monitor/vpn.go`：检测状态、解析网关。
  - `cmd/installer/main.go`：以管理员身份写入 Program Files。
  - `native/ui-host/Dashboard.cs`：管理台。

**改动时保留这些做法**：配置原子写入、路由操作可取消可恢复、凭据走 Credential Manager、日志和参数脱敏、OpenConnect 就绪文件门闩、原生 UI 用真实控件测试。

**必须遵守的约束**（来自 `agent.md`）：
- 发布配置只改 `configs/config.dist.yaml`，不要动个人用的 `configs/config.yaml`。
- 测试里不写真实系统路由。
- `third_party/systray` 不做大范围改动。
- 密码不落盘、不进日志，日志和 `data/applied_routes.json` 不进安装包。

---

## 3. 待决策事项（动手前先定）

| ID | 问题 | 影响的任务 |
|---|---|---|
| D1 | 中国 IP 库是**接入**分流（推荐），还是**删除**下载、更新和按钮？ | T1-4、T3-3、U5 |
| D2 | 多个节点名指向同一台服务器（01/02/06 → `api008621`，03/05 → `api008620`，24/26 → `api0001`），这是有意的吗？比如服务端是否按名称区分线路。**已定（2026-11-29）：同一地址就是同一条线路（连接时只发送地址，站点名只在本机显示），每个地址只保留第一个名字，02/05/06/26 已删除；老配置加载时自动合并，首选站点改到保留的同地址站点。** | T3-4（U2） |
| D3 | 打包的 OpenConnect 是哪个版本，是否响应 CTRL_BREAK 并正常注销会话？ | T2-9 |
| D4 | VPN 服务器是否限制同时在线的会话数？ | T2-9 的优先级 |
| D5 | 发布配置的默认国外白名单里有成人网站域名，发布版要不要保留？**已定（2026-11-07）：保留。** | `config.dist.yaml`、`config.go` 的 `defaultForeignDomains` |
| D6 | 是否允许安装到 Program Files 以外的目录？允许的话，安装器必须收紧该目录的权限（T2-11）；不允许的话，安装器要限制可选目录。 | T1-14、T2-11 |

---

## 4. 问题总表

优先级：P0 必修，P1 应修，P2 建议，P3 观察。括号里的“原 Nx”是第二轮审阅时的编号。

### 4.1 安全
| ID | 级别 | 问题 | 位置 |
|---|---|---|---|
| SEC1 | P1 | 开机自启以最高权限运行安装目录里的 exe；`config.yaml` 里的 `openconnect_path`、`sing_box_path`、`vpncli_path` 也会以管理员身份执行。安装目录如果普通用户可写（Program Files 以外），任何程序都能替换 exe 或改路径来提权。（原 N1） | `internal/autostart/windows.go` `Enable`；`internal/tun/session.go` `DetectExecutable`；`cmd/installer/main.go` `installPayload` |

### 4.2 网速
| ID | 级别 | 问题 | 位置 |
|---|---|---|---|
| S1 | P0 | 中国 IP 库只下载、从不使用（全仓没有调用 `ipdb.Load()`）。VPN 优先模式下名单外的国内网站全部绕 VPN。首次运行约 1 小时后、之后每 7 天，会无意义地刷新一次规则，导致全部连接中断。`http.Get` 没有超时，文件也不是原子写入。 | `cmd/main.go:1095`、`:1007`、`:2544`；`internal/ipdb/ipdb.go` |
| S2 | P0 | DNS：① VPN 优先模式下用 8.8.8.8 经 VPN 解析国内域名，会拿到海外 CDN；② 本地 DNS 写死为 114；③ TUN 只有 IPv4，白名单网站的 AAAA 结果会让流量经 IPv6 绕过 TUN。 | `internal/tun/session.go` 约 1085–1100 行 |
| S3 | P1 | `sniff_override_destination: true` 在 VPN 优先模式下可能让 IP 段直连规则对 HTTPS 失效（需验证）。 | `session.go:1178` |
| S4 | P1 | 每次改规则都要重启 sing-box，所有连接中断。 | `session.go:286` `Refresh` |
| S5 | P1 | netsh 批处理写路由：只要输出含“已存在”就把整批 200 条算作成功，可能漏写；速度慢；靠匹配本地化文案判断结果。 | `internal/route/manager.go:607` |
| S6 | P2 | 每次连接要启动大量 PowerShell、netsh、route 进程，每次 0.3–2 秒。 | `session.go`、`monitor/vpn.go`、`route/manager.go` |
| S7 | P3 | 两层 TUN，国内流量也要经过 sing-box 用户态栈。先测数据再决定。 | 架构 |
| S8 | P1 | VPN 优先模式下，每次连接都**逐个串行**解析约 150 个国内域名，每个超时 5 秒，且不能取消。TUN 已有域名后缀规则，这一步是多余的。 | `internal/domainroute/resolver.go`；`main.go` 中的 `tunDirectCIDRsForSite` |
| S9 | P3 | ISP 模式下 SOCKS 出口只支持 TCP，白名单网站的 QUIC/UDP 会先被拒绝再回落。（原 N10） | `session.go` 中 ISP 的 outbound |

### 4.3 稳定性
| ID | 级别 | 问题 | 位置 |
|---|---|---|---|
| R1 | P0 | 不感知网络切换和休眠唤醒：直连出口仍绑定旧网卡，保护路由仍指向旧网关；进程还活着，所以 monitor 认为一切正常，最长可能断网约 5 分钟。 | 架构，`session.go` |
| R2 | P0 | 只检测进程是否存活，不检测实际能否联网。 | `session.go` `Presence()` |
| R3 | P1 | 自动恢复只试 3 次，间隔 0/2/4 秒，总共约 6 秒。 | `main.go:1674` |
| R4 | P1 | 用 `taskkill /F` 强杀：不通知服务器注销会话，保护路由和 TUN 网卡会残留。 | `session.go:712` |
| R5 | P1 | OpenConnect 缺 `--non-inter`；可以考虑缩短 `--reconnect-timeout`。 | `session.go:726` |
| R6 | P1 | 共享的 `cfg`、`connectedSite` 等在多个 goroutine 中读写，没有统一的锁。 | `main.go:928`、`:1034` 等 |
| R7 | P1 | monitor 的 `SetState` 往有缓冲的通道阻塞写入，而通道的消费者自己也会调用 `SetState`，可能把自己锁死。 | `internal/monitor/vpn.go:246` |
| R8 | P1 | 托盘点击处理里同步执行“重新连接”，期间整个托盘菜单无响应。 | `internal/tray/tray.go:268` |
| R9 | P2 | 靠解析 `route print` 文本找网关：取第一行而不是跃点最小的那条；中文系统的“在链路上”会被当成网关；没有排除程序自己的 TUN。 | `monitor/vpn.go:408` |
| R10 | P2 | 再次启动程序时直接退出，用户看不到任何反应。 | `main.go` `ensureSingleInstance` |
| R11 | P1 | `vpncli -s` 进程绑定在操作的 context 上，context 一取消进程就被杀。具体触发点：智能选线在 60 秒到期或 `finish()` 时取消 context，Cisco 后端可能因此断线（原 N4，需实测）。 | `internal/vpn/connect.go` `ConnectContext`；`cmd/main.go` `switchToCodexMode`；`cmd/smart_runtime.go` `finish` |
| R12 | P1 | 配置文件解析失败后改用默认配置，随后多处 `cfg.Save()` 会把原文件覆盖，节点和白名单全部丢失。（原 N2） | `internal/config/config.go` `Load`；`cmd/main.go` 加载配置处 |
| R13 | P1 | 覆盖安装时用 `taskkill /T /F` 强杀旧程序，旧程序来不及清理路由和断开连接。（原 N3） | `cmd/installer/main.go` `prepareOverwriteScript` |
| R14 | P2 | 智能选线 60 秒预算不够（复测当前线路 3 轮 + 每个候选要重连再探测 4 轮），经常超时，结果是“没有可信推荐”。`Route` 字段写死为 `vpn-direct`，对它的检查等于没有。（原 N5） | `internal/smartselect`、`cmd/smart_runtime.go` |

### 4.4 报错处理
| ID | 级别 | 问题 | 位置 |
|---|---|---|---|
| E1 | P1 | 错误弹窗按 200 字节截断，大约 66 个汉字，还可能截出乱码。 | `main.go:302` |
| E2 | P1 | 错误没有分类：除了认证失败和 TUN 残留，其余一律显示英文原文加“换节点重试”。 | `main.go` `connectionFailureMessage` |
| E3 | P1 | 路由只写入了一部分时，状态仍显示“已连接”，进度窗口直接关闭。 | `main.go:1437` 等 |
| E4 | P2 | 很多地方忽略了 `cfg.Save()` 的返回值。 | `main.go` 多处 |
| E5 | P1 | Go 和 C# 两边都靠匹配中文状态文案来判断状态，其中一处还靠它来避免死锁。 | `Dashboard.cs:152`、`main.go:2261`、`cmd/connection_progress.go` 的 `dashboardRouteCountForStatus` |
| E6 | P3 | ISP 日志脱敏按用户名整串替换，用户名很短时会把正常日志也替换掉。（原 N10） | `internal/tun/isp.go` `redactISPLog` |

### 4.5 架构与工程
| ID | 级别 | 问题 | 位置 |
|---|---|---|---|
| A1 | P1 | `main()` 是一堆闭包，有十多把锁和原子变量，加锁顺序全靠默契。 | `cmd/main.go` |
| A2 | P2 | IPC 靠轮询 JSON 文件。装在 Program Files 以外时，普通进程可能也能往 data 目录写命令。 | `internal/dashboard/store.go` |
| A3 | P2 | sing-box 配置用了已弃用的字段：inbound sniff（1.13 移除）、旧版 DNS `address` 写法（1.14 移除）。 | `session.go` `BuildSingBoxConfig` |
| A4 | P2 | 版本号有多个来源：`cmd/maintenance.go:15` 写死 `1.0.13.0`；安装器默认 `1.0.7.0`，靠 `-X` 覆盖；主程序构建时没有注入版本；`winres.json` 里又是一份。（原 N7） | `tools/package.ps1:259`、`cmd/maintenance.go`、`cmd/installer/main.go` |
| A5 | P2 | 名单数据有多份副本：`config.go` 默认值、`config.dist.yaml`、`websites.go`、Android 的 `BuiltInWhitelist`。（原 N8） | 同左 |
| A6 | P3 | 测试缺口：`internal/credential` 没有测试；本机跑不了 `-race`；`internal/ui` 的测试需要桌面环境。（原 N12） | — |

### 4.6 界面
| ID | 级别 | 问题 |
|---|---|---|
| U1 | P1 | 主页状态单一：回退到静态路由或降级时，照样显示“分流已启用”；错误提示分散在三处。 |
| U2 | P2 | 节点重复，见 D2；下拉列表里没有延迟信息。 |
| U3 | P1 | 切换模式点一下就生效，不提示会断开连接；模式名称在三处写法不一致。 |
| U4 | P1 | 快捷添加不区分模式；**没有任何界面可以管理国内直连名单**（命令只有 `*_foreign_*`）。 |
| U5 | P1 | 设置页 10 个按钮一样大；“退出程序”紧挨着“更新 IP 数据库”（`Dashboard.cs:80`），点了也不确认。 |
| U6 | P2 | 托盘菜单有 14 项，和管理台大量重复，却没有“打开管理台”。 |
| U7 | P1 | 连接失败时进度窗口直接关掉，不显示原因。 |
| U8 | P3 | 网速栏占了 31% 的宽度；`ResizeContent` 手工计算坐标，维护成本高。 |
| U9 | P2 | 登录窗口：下拉框没选就关闭时会被强制重新展开，按 Esc 也关不掉；窗口 604×811，约三分之一是二维码和充值说明，小屏幕上要滚动。（原 N9，`native/ui-host/Host.cs` `LoginForm`） |
| U10 | P2 | 默认名单删不掉：每次加载都会把默认国内域名并回去；国外白名单清空后重启又会恢复默认。（原 N6，`config.go` `normalizeWith`） |

---

## 5. 任务清单

### 第 1 批：小改动、低风险（约 2–3 天）

**T1-1（E1）错误弹窗按字符截断**
- 位置：`cmd/main.go:300-303` 的 `showErrorDialog`。
- 改法：新增按 `[]rune` 截断的函数，上限改为约 500 字。
  ```go
  func truncateRunes(s string, n int) string {
      r := []rune(s)
      if len(r) <= n { return s }
      return string(r[:n]) + "…"
  }
  ```
- 验收：`main_test.go` 用超长中文测试，截断后 `utf8.ValidString` 为 true；现有的“TUN 残留”提示能完整显示。

**T1-2（R8）托盘回调改为异步**
- 位置：`internal/tray/tray.go` 的 `handleClicks`（约 258–300 行）。
- 改法：`OnDisconnect`、`OnReconnect`、`OnCodexMode`、`OnRestoreNormal` 改为用 `go` 调用，`OnDisconnect` 的错误在 goroutine 里记日志。`OnReconnect` 内部已经有 `modeSwitchMu.TryLock` 和 `manualConnectionBusy` 防重入，并发点击是安全的。
- 验收：从托盘点“重新连接”后，在登录框或连接过程中点“断开 VPN”能立即生效。

**T1-3（R7）monitor 通知不再阻塞**
- 位置：`internal/monitor/vpn.go:240-248` 的 `SetState`；消费者是 `cmd/main.go` 里的 `for change := range vpnMon.StateChanges()`。
- 改法：推荐改成容量为 1 的 `chan struct{}` 通知，消费者收到后读取 `State()`，再和上次处理过的状态比较。也可以保留现有结构，改成非阻塞写入并合并为最新状态。无论哪种，都不能直接丢掉 `StateCleaning`。
- 验收：新增测试，在消费者回调里连续调用 `SetState` 20 次不阻塞；断线后仍能进入恢复流程。

**T1-4（S1 应急部分）IP 库下载加固，停止无意义的刷新**
- 位置：`internal/ipdb/ipdb.go` 的 `Update`；`cmd/main.go:2540-2560`（定时更新）和约 2150 行的 `OnUpdateIPDB`；`shouldRefreshAfterIPDBUpdate`。
- 改法：
  1. 改用 `&http.Client{Timeout: 60 * time.Second}`。
  2. 先写到同目录的临时文件，再 `os.Rename`。
  3. 条目数低于阈值（例如 3000）时报错，不替换旧文件。
  4. 给 `shouldRefreshAfterIPDBUpdate` 增加 `usesIPDB` 参数。D1 落地之前一律传 false。
  5. `cfg.LastUpdate` 是零值时，用文件的修改时间代替。
- 验收：`ipdb_test` 覆盖超时、内容被截断、条目过少三种情况；已连接时手动更新 IP 库，sing-box 不会重启。

**T1-5（S2 第③点）VPN 方向的 DNS 只返回 IPv4**
- 位置：`internal/tun/session.go` 约 1088–1092 行的 `dns-vpn` 服务器。
- 改法：加上 `"strategy": "ipv4_only"`。
- 验收：
  - 更新 `session_test.go` 的预期；设置 `ANYCONNECT_PACKAGED_SINGBOX` 后，`go test ./internal/tun` 里的 sing-box 配置检查通过。
  - 实机：在有 IPv6 的网络下，`Resolve-DnsName www.google.com -Type AAAA` 查不到结果；打开 google.com 时 `netstat -n` 里看不到 IPv6 连接。

**T1-6（R5）OpenConnect 加 `--non-inter`**
- 位置：`session.go:726` 的 `OpenConnectArgs`。
- 改法：加上 `--non-inter`，同步更新相关测试。
- 验收：遇到需要额外交互的情况时很快失败，而不是等满 45 秒。

**T1-7（U3）切换模式先确认，名称统一**
- 位置：`native/ui-host/Dashboard.cs` 约 96–97 行和 167 行；`internal/tray/tray.go:196-204`。
- 改法：
  - 已连接时切换模式要弹确认：“切换会中断现有连接约 2 秒”。用户取消时，在 `hydrating` 保护下把选项改回去。
  - 名称统一为“国内直连 / VPN 优先”。
- 验收：`TestNativeWinFormsBehavior` 覆盖确认、取消后回滚、未连接时不弹确认三种情况。

**T1-8（U5 一部分）退出加确认，按钮挪位置**
- 位置：`Dashboard.cs:80`；托盘的“退出”可以复用 `internal/tray/prompt.go`。
- 改法：按钮移到页面最下方，用次要样式；确认文案为“退出将断开 VPN 并恢复系统路由”。
- 验收：原生控件测试覆盖确认和取消。

**T1-9（R10）再次启动时唤起管理台**
- 位置：`cmd/main.go` 的 `ensureSingleInstance` 和 `main()` 开头的提权逻辑。
- 改法：
  - 发现已有实例时，用 `SetEvent` 触发一个命名事件；首个实例里有 goroutine 在等这个事件，收到后打开管理台。
  - 把“通知已运行的实例”放到提权之前，这样双击桌面图标不会弹 UAC。事件对象要显式设置安全描述符，允许 Users 使用。
- 验收：程序运行时双击桌面图标，管理台出现在前台，不弹 UAC。

**T1-10（S8 一部分）TUN 模式不再预先解析国内域名**
- 位置：`cmd/main.go` 的 `tunDirectCIDRsForSite`。
- 改法：把 `includeDomainExceptions` 改为 false。
- 验收：VPN 优先 + TUN 连接时，日志里不再出现 “Resolved N domestic domain exception routes”，连接耗时下降。

**T1-11（R12）配置文件损坏时先备份**
- 位置：`internal/config/config.go` 的 `Load`；`cmd/main.go` 里打印 “failed to load config, using defaults” 的地方。
- 改法：
  - `Load` 在解析失败时返回一个可识别的错误（例如 `ErrConfigCorrupt`）。
  - `main` 收到这个错误后，**在任何 `Save` 之前**把原文件复制为 `configs/config.yaml.corrupt-<时间>`，再弹窗提示“配置文件损坏，已备份到…，当前使用默认配置”。
- 验收：写入一个坏的 YAML，确认 `Load` 返回该错误；备份文件内容和原文件一致；之后的 `Save` 不会影响备份。

**T1-12（U9）登录窗口修正**
- 位置：`native/ui-host/Host.cs` 中 `LoginForm` 的 `Sites.DropDownClosed`。
- 改法：
  - 去掉强制重新展开下拉框的逻辑。没有选择时保持原来的选项即可，ComboBox 默认就是这样。
  - “联系作者”和“充值说明”收成两个文字链接，窗口高度降到约 520。
- 验收：打开下拉框后按 Esc，下拉框保持关闭，选项不变。原生测试里“原站点下拉选择保护”那一项的预期要同步改。

**T1-13（A4）版本号统一**
- 位置：`cmd/maintenance.go:15`、`cmd/installer/main.go` 的 `releaseVersion`、`tools/package.ps1:259/288/295`、`winres.json`。
- 改法：
  - `guardianVersion` 从常量改为变量，开发默认值设为 `0.0.0.0`。
  - `package.ps1` 里三个 `go build` 都用同一个 `$Version` 通过 `-X` 注入。
  - winres 由 `$Version` 生成，或者在打包时校验两者一致。
- 验收：打包后三个 exe 的文件版本、诊断报告里的版本、注册表里的安装版本一致，并把这一项加进 `release-support` 检查。

**T1-14（SEC1 一部分）限制可执行文件的路径**
- 位置：`internal/tun/session.go` 的 `DetectExecutable` 和 `ResolveTools`；`config.ResolveVPNCLIPath`。
- 改法：配置里的工具路径先转成绝对路径并解析符号链接，再检查是否位于安装目录、`%ProgramFiles%` 或 `%ProgramFiles(x86)%` 下（比较时不区分大小写）。不在这些位置就拒绝，并记录日志。
- 验收：测试覆盖五种情况：安装目录内允许、Program Files 允许、用户目录拒绝、用 `..` 绕过拒绝、符号链接指向外部拒绝。

### 第 2 批：稳定性主线（约 2 周）

**T2-1（R1）监听网络变化和睡眠唤醒**
- 改法：
  - 新建 `internal/netwatch`：用 winipcfg 的 `RegisterRouteChangeCallback` 或 `NotifyRouteChange2` 监听 IPv4 默认路由的变化，去抖 3 秒。
  - 唤醒事件用 `PowerRegisterSuspendResumeNotification`，回调方式实现，不需要改 systray。
  - 检测到变化后，计算新的默认路由（排除自己的 TUN 和 Wintun 网卡），和当前会话用的出口比较。如果不一致且处于已连接状态，就在 `modeSwitchMu` 下做一次受控重连。
- 验收：Wi-Fi 和有线互相切换后 30 秒内恢复；休眠 10 分钟后唤醒，能自动恢复；日志里记录变化原因。

**T2-2（R3）先等网络就绪，再退避重试**
- 位置：`cmd/main.go` 约 1660–1700 行。
- 改法：
  - 先调用 `waitForNetwork(ctx, 2*time.Minute)`：要求默认路由存在，且服务器域名能解析。
  - 重试间隔为 2、4、8、16、30、30… 秒，总共约 5 分钟。
  - 认证失败时立即停止。
  - 界面显示“第 n 次，x 秒后重试”。
- 验收：`recovery_test.go` 用可注入的时钟测试；拔网线 60 秒再插上，能自动恢复。

**T2-3（R2）检测实际能否联网**
- 改法：
  1. 从 OpenConnect 输出里识别重连、DTLS 失败、DPD 失效等事件。识别用的关键字要先从真实日志里采集。
  2. 每 30 秒通过 VPN 网卡对外做一次 TCP 443 探测，连续 3 次失败就判为降级。
  3. 新增“降级”状态，在界面上显示，并触发 T2-2 的恢复流程。
- 验收：在测试机上用防火墙规则阻断 VPN 服务器，2 分钟内进入降级状态并开始恢复。

**T2-4（E5）显式的状态字段**
- 位置：`internal/tray` 的 `Status`、`dashboard.Snapshot`、`Dashboard.cs:152`、`main.go:2261`、`cmd/connection_progress.go`。
- 改法：
  - 新增 `state`（idle / connecting / connected / degraded / recovering / disconnecting / error）、`phase`、`error_code`、`error_action` 字段。
  - C# 端优先读 `state`，过渡期保留原来的正则作兜底。
  - `dashboardRouteCountForStatus` 改为根据 `state` 判断。
- 验收：快照能完整写入和读回；原生测试覆盖每种状态下按钮是否可用。

**T2-5（E2）错误分类**
- 改法：
  - 新建一个错误码包：`ErrToolsMissing / ErrServerUnreachable / ErrTLSCert / ErrAuth / ErrStageTimeout{Stage} / ErrTunAdapter / ErrRoutePartial / ErrCiscoService`。
  - 在错误发生的地方包装成这些类型。
  - `connectionFailureMessage` 用 `errors.As` 识别类型，显示“原因 + 建议 + 查看日志”。
- 验收：每一类错误都有表驱动测试。

**T2-6（E3 + U7）降级状态和进度窗口的失败态**
- 位置：`main.go` 约 1430–1440 行、`applySplitRoutes` 中 `errors > 0` 的分支，以及调用 `SetStatusError` 后直接 return 的分支；`ConnectionProgressForm.cs`。
- 改法：
  - 路由只写入一部分时，进入降级状态，并提示“有 x 条规则未生效”。
  - 进度窗口新增失败态：在原窗口里显示失败原因和 [重试] [查看日志] [关闭] 按钮，不再直接关闭。
- 验收：注入失败的路由执行器做测试；原生测试覆盖失败态。

**T2-7（U1）主页状态卡和错误横幅**
- 位置：`Dashboard.cs` 的 `ConnectPage`。
- 改法：
  - 状态卡显示状态、线路、后端（TUN / 已回退静态路由）、连接时长和健康状况。
  - 状态为 error 或 degraded 时，显示横幅：原因 + [重试] [换节点] [查看日志]。
  - 主按钮只保留一个，随状态显示“连接 / 取消 / 断开”。
  - 去掉 Go 端连接失败时置顶弹出的 MessageBox。
- 验收：在 100/125/150/200% 四档缩放下截图检查（沿用 `design-qa.md` 的流程）。

**T2-8（S4）规则文件热重载**
- 位置：`session.go` 的 `BuildSingBoxConfig` 和 `Refresh`。
- 改法：
  - 直连 IP 段和国外白名单写成本地规则集文件（source JSON），原子写入；路由规则和 DNS 规则通过 `rule_set` 引用这些文件。
  - 只有切换模式、开关分流或换网卡时才重启 sing-box。
- 先验证：sing-box 1.12.17 在运行中修改本地规则集文件后，会不会自动重新加载。
- 验收：连续添加 5 条白名单，期间 SSH 和下载不断开。

**T2-9（R4）进程正常退出（先确认 D3）**
- 改法：
  - 子进程用 `CREATE_NEW_PROCESS_GROUP` 启动。停止时先发 CTRL_BREAK，等 3 秒还没退出再强杀。
  - 停止后主动删除保护路由。
  - 重启 sing-box 之前，先等旧的 `AnyConnectSplitTun` 网卡消失，最多等 3 秒。
- 风险：主程序调用过 `FreeConsole`，而子进程用 `CREATE_NO_WINDOW` 启动，可能根本没有能接收 CTRL_BREAK 的控制台。要实测；如果不行，改用隐藏窗口的 `CREATE_NEW_CONSOLE`。
- 验收：反复断开、重连 20 次，不再出现 “file already exists”，也没有残留的保护路由。

**T2-10（R6 + E4）配置的并发安全**
- 改法：
  - 给 `cfg` 加 `sync.RWMutex`。读配置时用 `Snapshot()` 拿一份副本；写配置统一走 `Update(func(*Config)) error`，在锁内完成保存。
  - 所有调用 `cfg.Save()` 的地方都检查返回的错误，并上报到 `last_error`。
  - `connectedSite/Username/Password` 收进一个受锁保护的结构体。
  - `Makefile` 增加 `test-race` 目标（需要 cgo 和 gcc，见 T3-8）。
- 验收：`-race` 测试没有报告；保存失败时界面上能看到错误。

**T2-11（SEC1）收紧安装目录权限（先确认 D6）**
- 位置：`cmd/installer/main.go`；`native/ui-host/Installer.cs` 里选择目录的部分。
- 改法：
  - 安装目录不在 `%ProgramFiles%` 下时，禁用权限继承，只保留 SYSTEM 和 Administrators 完全控制、Users 读取和执行。可以用 `icacls` 或 `windows.SetNamedSecurityInfo`。
  - 主程序以管理员身份运行，写入不受影响。
- 验收：用非管理员账户写入 `<安装目录>\configs\config.yaml` 会被拒绝；主程序照常写日志和配置。

**T2-12（R13）覆盖安装前先让旧程序正常退出**
- 位置：`cmd/installer/main.go` 的 `prepareOverwriteScript`。
- 改法：
  - 先往 `<安装目录>\data\dashboard-commands` 写一条 `{"action":"quit"}`，格式和 `CommandWriter` 一样（先写 `.tmp`，再改名）。
  - 最多等 40 秒（主程序退出时的清理上限是 35 秒），超时再强杀。
- 验收：静态后端在已连接状态下覆盖安装，装完后 `route print` 里没有残留路由；TUN 后端没有残留网卡。

**T2-13（R11）vpncli 进程的生命周期**
- 位置：`internal/vpn/connect.go` 的 `ConnectContext`；`cmd/main.go` 里为了保住 ctx 而写的特殊处理（恢复流程、进度窗口、智能选线）。
- 改法：
  - 改用 `exec.Command` 启动，进程句柄单独保存。ctx 只控制等待连接成功的轮询；ctx 被取消时才主动结束进程。
  - 连接成功后进程交给 `Disconnect` 管理，删掉那些为了保住 ctx 而写的特殊逻辑。
- 先验证：杀掉 `vpncli -s` 是否真的会断开 VPN（§8 第 8 条）。
- 验收：Cisco 后端下，智能选线采用推荐线路后，连接能保持 10 分钟；取消连接时进程会被结束。

**T2-14（R14）智能选线的时间预算**
- 位置：`internal/smartselect/smartselect.go` 中的常量；`cmd/main.go` 的 `switchToCodexMode`；`cmd/smart_runtime.go` 的 `runSmartProbes`。
- 改法：
  - 时间按阶段分配：复测当前线路不超过 20 秒；每个候选重连不超过 30 秒、探测不超过 25 秒；总上限约 2 分钟。界面上“最多 60 秒”的文案同步修改。
  - `Route` 字段改为真实判断（例如出口 IP 是否和候选匹配），或者干脆删掉。
- 验收：单元测试覆盖超时分配；在 TUN 后端实机完整跑完 2 个候选。

### 第 3 批：架构和功能（约 3–4 周）

**T3-1（A1）抽出连接控制器，分三步走**
1. 把 `main()` 里的闭包原样搬到 `internal/session.Controller` 上成为方法，行为不变，靠现有测试兜底。
2. 引入单 goroutine 的事件循环。命令包括 Connect、Disconnect、SwitchSite、SetMode、UpdateRules、NetworkChanged、BackendDied、Quit。耗时操作在后台执行，结果作为事件发回事件循环。
3. 逐步删掉 `modeSwitchMu`、`routeApplyMu`、`disconnectMu`、`splitModeChangeMu`、`ipdbUpdateMu`、`routeOpsMu` 等锁。

**T3-2（S5、S6、R9，S8 剩余部分）用 winipcfg 替换外部命令**
- 路由：改用 `CreateIpForwardEntry2` / `DeleteIpForwardEntry2`，按错误码判断结果。
- 网关：用 `GetIpForwardTable2` 选跃点最小的默认路由，并排除自己的 TUN 网卡。
- 清理残留进程改用 Toolhelp32；网卡地址、MTU 等改用 winipcfg 设置。OpenConnect 回调脚本里的 PowerShell 部分，改为由主程序用 API 完成。
- `domainroute.Resolve` 改为最多 16 个并发，整体有截止时间，并且可以取消。
- 做完以后，可以放宽静态后端的 `route_entry_limit`。

**T3-3（S1 方案 a、S2 第①②点、S3）把“VPN 优先”做成“大陆直连、其余走 VPN”**
- 直连规则 = `db.Load()` ∪ `domestic_ip_exceptions`，通过 T2-8 的规则集文件下发。`route_entry_limit` 只对静态后端生效。
- DNS：
  - 国内域名用 geosite-cn 规则集，交给本地 DNS 解析。
  - 本地 DNS 改为 `dhcp://<本地网卡名>`，备用 `223.5.5.5`（需验证）。
  - 次选方案是给 dns-vpn 设置 `client_subnet`，代价是会把你的网段暴露给 Google。
- `sniff_override_destination`：国内直连模式下保持 true，VPN 优先模式下改为 false。
- VPN 优先模式给 TUN 加一个 IPv6 ULA 地址，把 IPv6 流量也接管过来；发往 VPN 方向的 IPv6 直接拒绝。
- “更新 IP 数据库”改名为“更新分流规则库”。
- 验收：用 sing-box 路由引擎构造两种连接：“国内 IP + 名单外的 SNI”和“名单外的国内域名”，都应走 `direct-local`。

**T3-4（U2、U4、U5 完整版、U6）调整界面结构**
- U4：VPN 优先模式下，快捷添加改为“需要单独直连？”。后端补上 `add/remove_domestic_domain`、`add/remove_domestic_cidr` 命令，`store.go` 的 `Validate` 和 `controller.go` 同步修改；白名单窗口分成两个名单页。
- U2：按 D2 的结论合并或标注重复的节点；下拉列表里显示最近一次测到的延迟。
- U5：设置页分组为：常规 / 线路 / 维护 / 高级信息（默认折叠）/ 关于，“退出”放在最下方。
- U6：托盘菜单只保留：状态、线路 ▸、连接/断开、分流模式 ▸、打开管理台（设为默认项）、查看日志、退出。

**T3-5（A2）IPC 改为命名管道**
- 命名管道加 ACL，只允许 SYSTEM、Administrators 和当前用户访问；状态快照改为主动推送。
- 在这之前，T2-11 收紧目录权限可以先挡住风险。

**T3-6（A3）迁移 sing-box 配置**
- 改用路由规则里的 `sniff` 动作和新的 DNS 服务器格式。
- `tools/package.ps1` 在打包时对每一份生成的配置都跑 `sing-box check`，任何一份失败就中止打包。

**T3-7（A5 + U10）名单只保留一份数据源，默认项允许删除**
- 位置：`config.go` 中的 `builtIn*` 和 `defaultForeignDomains`、`websites.go`、`config.dist.yaml`、Android 的 `BuiltInWhitelist.kt`。
- 改法：
  - 默认名单放进一个嵌入文件（例如用 `go:embed` 嵌入 `internal/config/defaults.yaml`）。`config.dist.yaml` 由工具生成；Android 端靠测试比对保持一致。
  - 新增 `removed_default_domains`，记录用户删掉的默认项，合并时跳过这些项。
  - 国外白名单只在首次初始化时写入默认值。
- 验收：有测试比对生成的结果和 dist 配置；删掉一个默认的国内域名后重启，它不会再出现。

**T3-8（A6、S9、E6）补测试和几处小修**
- 给 `internal/credential` 加读写往返测试，使用独立的 target 名称，测试结束后删除。
- 安装 MinGW-w64，或者在 CI 上跑 `-race`；`internal/ui` 的测试放到有桌面的 Windows runner 上。
- ISP 模式：在文档里说明 SOCKS 出口只支持 TCP；VPN 方向的 UDP 443 直接拒绝，让应用更快回落。
- `redactISPLog`：用户名太短时改为按字段脱敏，不再整串替换。

### 待办（暂不排期）
- U8：改用 TableLayoutPanel 或 FlowLayoutPanel 布局，网速栏在窄窗口下可以折叠。
- S7：用 §7 的测速项量化两层 TUN 的开销，再决定要不要改架构。

---

## 6. 问题 → 任务对照表

| 问题 | 任务 | 问题 | 任务 |
|---|---|---|---|
| SEC1 | T1-14、T2-11 | R11 | T2-13 |
| S1 | T1-4、T3-3 | R12 | T1-11 |
| S2 | T1-5、T3-3 | R13 | T2-12 |
| S3 | T3-3 | R14 | T2-14 |
| S4 | T2-8 | E1 | T1-1 |
| S5 | T3-2 | E2 | T2-5 |
| S6 | T3-2 | E3 | T2-6 |
| S7 | 待办 | E4 | T2-10 |
| S8 | T1-10、T3-2 | E5 | T2-4 |
| S9 | T3-8 | E6 | T3-8 |
| R1 | T2-1 | A1 | T3-1 |
| R2 | T2-3 | A2 | T3-5（T2-11 先止血） |
| R3 | T2-2 | A3 | T3-6 |
| R4 | T2-9 | A4 | T1-13 |
| R5 | T1-6 | A5 | T3-7 |
| R6 | T2-10 | A6 | T3-8 |
| R7 | T1-3 | U1 | T2-7 |
| R8 | T1-2 | U2、U4、U6 | T3-4 |
| R9 | T3-2 | U3 | T1-7 |
| R10 | T1-9 | U5 | T1-8、T3-4 |
| U7 | T2-6 | U8 | 待办 |
| U9 | T1-12 | U10 | T3-7 |

---

## 7. 验证清单

**自动化**
```powershell
go vet ./cmd/... ./internal/...
go test ./internal/... ./cmd/... -count=1
$env:ANYCONNECT_PACKAGED_SINGBOX="D:\project\anyconnect\bin\tools\sing-box.exe"; go test ./internal/tun -count=1
go test ./internal/ui -run '^TestNativeWinFormsBehavior$' -count=1 -v   # 会弹出真实窗口
go test -race ./cmd/... ./internal/...                                  # 需要 cgo 和 gcc
```

**实机**（每批结束后挑相关项执行，结果记到 `docs/manual-verification-checklist.md`）
- [ ] 以管理员身份启动，托盘和管理台都正常；再次双击图标能唤起管理台（T1-9）。
- [ ] 国内直连、VPN 优先两种模式都能连上；没有 TUN 工具时能回退到静态路由。
- [ ] Wi-Fi 和有线互切、休眠 10 分钟后唤醒、拔网线 60 秒再插上，都能自动恢复（T2-1、T2-2）。
- [ ] 手动结束 openconnect.exe 或 sing-box.exe，程序能检测到并恢复。
- [ ] 连续添加 5 条白名单，SSH 和下载不中断（T2-8）。
- [ ] 在有 IPv6 的网络上，白名单网站不走 IPv6 直连（T1-5）。
- [ ] 断开、退出、覆盖安装之后，`route print` 里没有残留路由，`Get-NetAdapter` 里没有残留的 TUN 网卡（T2-9、T2-12）。
- [ ] 把 `config.yaml` 改坏后启动，能生成备份文件并提示（T1-11）。
- [ ] 用非管理员账户无法改写安装目录（T2-11）。
- [ ] Cisco 后端下，智能选线采用推荐线路后连接保持不断（T2-13）。
- [ ] 用同一个测速源，记录改动前后的国内外速度、建立连接的耗时、CPU 占用（S7）。
- [ ] 日志里没有密码或令牌。

---

## 8. 未经验证的假设（动手前先确认）

1. VPN 优先模式下，`sniff_override_destination: true` 会让 `ip_cidr` 规则对 HTTPS 连接失效。（S3）
2. sing-box 1.12.17 在运行中修改本地规则集文件后会自动重新加载。（T2-8）
3. 旧版 DNS 服务器格式支持 `strategy: ipv4_only`，`dhcp://<网卡名>` 也能用。（T1-5、T3-3）
4. OpenConnect 的 Windows 版能响应 CTRL_BREAK，并正常注销会话。（T2-9）
5. OpenConnect 默认的 `--reconnect-timeout` 是 300 秒。（R1 里“最长约 5 分钟”的依据）
6. 识别 OpenConnect 输出用的关键字必须从真实日志里采集。（T2-3）
7. netsh 批处理中某一行出错后，后面的行是继续执行还是中止，决定了 S5 漏写路由的范围。改用 API 后这个问题就不存在了。
8. 杀掉 `vpncli -s` 会断开 Cisco VPN。这是代码注释的说法，没有实测过。（R11、T2-13）

---

## 9. 交接注意事项

- **复核方式**：本对话只能看到 worktree。改完以后，把 `D:\project\anyconnect` 加为只读参考目录，或者同步 worktree，我会按任务编号给出“已完成 / 有问题 / 未改”的清单。
- **提交粒度**：一个任务一个提交，提交信息带上任务编号（例如 `fix(T1-1): truncate dialog text by rune`），方便复核和回滚。
- **改动高风险文件**（`cmd/main.go`、`internal/tun/session.go`、`internal/route/manager.go`、`cmd/installer/main.go`）时，必须配合 §7 里对应的实机验证项，单元测试通过不等于实际可用。
- **不要提交**：个人用的 `configs/config.yaml`、`logs/`、`data/applied_routes.json`、凭据，以及 `configs/config.yaml.before-isp-*` 这类本机备份文件。
- **建议顺序**：先做第 1 批（其中 T1-4、T1-5、T1-11、T1-14 的收益最明显），再做第 2 批的 T2-1 到 T2-3（稳定性），然后是 T2-11 到 T2-13（安全和数据保护）。第 3 批等前两批稳定后再开始。

---

## 附录 A：代码位置速查

| 位置 | 内容 |
|---|---|
| `cmd/main.go:302` | 错误弹窗按字节截断（E1） |
| `cmd/main.go:928`、`:1034` | 网关检测 goroutine 直接写 `cfg`（R6） |
| `cmd/main.go:1007` | 启动时最多等 IP 库 10 秒（S1） |
| `cmd/main.go:1095` | `loadSplitCIDRsForSite`，没有使用 IP 库（S1） |
| `cmd/main.go:1437` | 路由部分失败时不结束进度窗口（E3） |
| `cmd/main.go:1674` | 自动恢复 3 次（R3） |
| `cmd/main.go:2261` | 用“正在”文案判断忙碌（E5） |
| `cmd/main.go:2544` | IP 库定时更新后刷新规则（S1） |
| `cmd/maintenance.go:15` | 写死的版本号（A4） |
| `internal/tun/session.go:286` | `Refresh` 重启 sing-box（S4） |
| `internal/tun/session.go:712` | `taskkill /F`（R4） |
| `internal/tun/session.go:726` | OpenConnect 启动参数（R5） |
| `internal/tun/session.go:1096` | 本地 DNS 114（S2） |
| `internal/tun/session.go:1178` | `sniff_override_destination`（S3） |
| `internal/route/manager.go:607` | 整批“已存在”都算成功（S5） |
| `internal/monitor/vpn.go:246` | `SetState` 阻塞写通道（R7） |
| `internal/monitor/vpn.go:408` | 解析 `route print`（R9） |
| `internal/tray/tray.go:268` | 托盘同步执行重新连接（R8） |
| `native/ui-host/Dashboard.cs:80` | “退出程序”按钮（U5） |
| `native/ui-host/Dashboard.cs:152` | 用正则推断状态（E5） |
| `tools/package.ps1:259` | 主程序构建时没有注入版本（A4） |
