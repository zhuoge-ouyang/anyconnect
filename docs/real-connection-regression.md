# 真实连接回归（2026-11-06）

目的：在真实 VPN 会话下验证本轮改动的关键路径没有回归，并采集可核对的证据。
覆盖：连接/断开/重连、模式切换、白名单热更新、管理台管道（命令 + 快照推送）、
退出清理、数据目录权限、路由写入核对。

## 0. 准备（已由代理完成）

| 项 | 位置 |
| --- | --- |
| 待测构建 | `artifacts/regression-20261106/build/anyconnect-split.exe`、`anyconnect-ui.exe` |
| 旧版备份（回滚用） | `artifacts/regression-20261106/rollback/`（执行替换时生成） |
| 替换脚本 | `tools/regression-swap.ps1 -Source artifacts\regression-20261106\build` |
| 取证脚本 | `tools/regression-collect.ps1 -Phase before|after [-Label 名称]` |
| 取证产物 | `artifacts/regression-20261106/<phase>-<label>-<时间>/` |

替换脚本会：备份当前二进制 → 投递 `quit` 命令让旧版优雅退出（断开并清理）→
覆盖 `bin\` 下的两个 exe → 启动新版。旧版若 40 秒内没退出会强制结束。

## 1. 操作步骤（需要人做的部分）

每完成一步，建议执行一次取证脚本并带 `-Label`，例如
`powershell -ExecutionPolicy Bypass -File tools\regression-collect.ps1 -Phase step -Label reconnect2`。

1. **登录并连接**：新版启动后会出现登录框，选 `03.国内专线-深圳节点`（或常用节点），输入密码，连接。
   等托盘显示「TUN 分流已启用」。停 1 分钟，随便打开一个国内网站和一个白名单国外网站。
2. **断开 + 重连 ×2**：托盘或管理台点「断开连接」，等状态回到未连接；再点「登录 / 重新连接」，
   重新输入密码连接。重复两次。
3. **模式切换**：管理台连接模式下切到「VPN 优先」（应弹确认），等它重连完成；再切回「国内直连」。
4. **白名单热更新**：在管理台「需要单独走 VPN？」里添加 `example.com`，等提示保存成功；
   然后到「分流规则」删除刚才那条。
5. **管理台本身**：确认打开管理台时状态多久刷新（推送应当 ≤1 秒）；点一次「断开」再「重连」；
   打开「设置 → 高级信息」展开/收起；看线路下面是否显示「最近连接延迟」。
6. **退出清理**：托盘「退出」（会弹确认），确认后等程序退出。

## 2. 采集

- 开始前：`-Phase before -Label prebuild`（已采过一份，见 `before-prebuild-*`）。
- 第 2、4、6 步后各采一次 `step`。
- 全部结束后：`-Phase after -Label final`。

## 3. 我会核对的判据

- 日志不应出现：`Route batch reported success but ... missing`、`still present after a successful delete`、
  `Failed to restrict data directory permissions`、`Dashboard command pipe unavailable`、
  `Dashboard snapshot push unavailable`。
- 连接日志应有：`OpenConnect TUN backend started`、`Tunnel health`（无异常时不该出现 degraded）。
- 断开/退出后：`route print` 无 `0.0.0.0/1`、`128.0.0.0/1`、白名单 `/32` 残留；
  `Get-NetAdapter` 无 `AnyConnectSplitTun`；无 `openconnect.exe` / `sing-box.exe` 进程。
- 取证的 `dashboard-state.json` 应包含 `state`/`phase`/`error_code`/`error_action` 字段（新版格式），
  且 `backend`、`route_count`、`current_site` 与实际一致。
- 管道若不可用会退回文件通道，功能仍可用，但要能解释原因（权限/版本）。

## 4. 回滚

```
copy artifacts\regression-20261106\rollback\anyconnect-split.exe bin\ /y
copy artifacts\regression-20261106\rollback\anyconnect-ui.exe bin\ /y
```

回滚前先退出新版（托盘「退出」），否则文件被占用。

## 5. 当前已知边界

- 本轮改动未提交，替换只影响 `bin\` 目录，不影响 `C:\Program Files` 下的安装版。
- `bin\data\china_ip_list.txt` 是旧版遗留文件，新版不再读取（D1 已删除 IP 库功能），可以忽略。
- 数据目录 ACL 在启动时收紧到 SYSTEM / Administrators / 当前用户；若安装目录在用户目录下，
  未提权进程能否写入取决于完整性级别，这一步的实测结果请记录在第 6 步之后。
