# 1.0.6 新机安装、界面缩放与网速排查

## 本次确认的原因

1. 原生窗口在控件尚未全部创建时启用自动 DPI 缩放，管理台的重排又使用另一套按 DPI 计算的尺寸。125% 等隔离缩放测试能复现网速栏越出窗口。修复统一为构造完成后的一次缩放，布局与网速数字刷新复用同一比例；小工作区保留最小可读画布并允许滚动，不把控件强行挤窄。保持原有界面样式，不修改 Windows 显示设置。
2. `domestic_direct` 的默认出口虽为本地网卡，旧配置仍在末尾追加 UDP/443 拒绝规则，阻断未命中国外白名单的直连 QUIC/HTTP3。修复只对默认走 VPN 的模式保留既有拒绝策略，未改国外白名单、DNS、MTU、DTLS、认证或自动降级策略。

第二项是确定的配置错误，但不能据此证明它是同事机器吞吐下降的唯一原因，也不能用配置单测代替真实下载复测。

## 安装包依赖核查

| 组件 | 当前包情况 | 用户是否要另装 |
| --- | --- | --- |
| OpenConnect | v9.12-222-g6d2a883，GnuTLS 3.8.6，含 DTLS；第三方静态 DLL 依赖均在包内 | 正常内置后端不需要另装 Cisco 客户端 |
| Wintun | `openconnect/wintun.dll` 0.14.1，签名有效；sing-box 自身另有内嵌副本 | 正常 Wintun 路径不需要另外安装 TAP |
| sing-box | 1.12.17，Windows amd64，CGO disabled | 不需要 Node、Python 或其他第三方解释器 |
| 原生界面 | .NET Framework 4.8 或更高；安装器启动向导前已有版本检查 | 较旧 Windows 可能需要从 Microsoft 安装；缺失会明确提示 |
| 网络配置辅助组件 | Windows PowerShell、WSH/JScript、netsh、route | 属 Windows 组件；企业策略禁用时须由管理员处理 |

旧包的所有第三方静态 DLL 依赖检查未发现缺失，未发现 `vcruntime` / `msvcp` 导入。OpenConnect 与 sing-box 在仅保留 Windows 系统目录的进程 PATH 下均可查询版本。sing-box 1.12.17 使用 sing-tun v0.7.3，其内嵌 Wintun 0.14.1 的完整 427,552 字节与包内已签名 DLL 相同，不需要再向 `tools` 目录复制一份。

这不等于全新虚拟机验收：版本查询不会创建 TUN，也不验证同事机器的驱动首次加载、企业策略、防病毒影响或网络可达性。

1.0.6 的完整打包流程新增内置组件的系统 PATH 隔离启动检查；失败即停止打包，不改用外部组件。未使用关闭安全防护、添加排除项或安装来源不明运行库的方式处理问题。

## 同事升级后的复测

- 断开 VPN、退出旧托盘和管理台，然后运行完整安装包。不要仅替换主 EXE。
- 在原 Windows 分辨率/缩放下检查登录、选站点、添加规则、设置和网速区；工作区不足时可滚动访问。
- 用同一网络、同一站点、同一下载地址比较断开/连接后的实际速度，分开记录国内和国外地址。不要将不同时间或不同测速服务器的结果直接归因于客户端。
- 界面以 `MB/s`（字节/秒）显示；测速工具常用 `Mbps`（位/秒），例如 10 MB/s 约等于 80 Mbps。
- 若仍明显变慢，请提供 Windows 版本、分辨率/缩放、站点、两组速度和时间，以及该时段日志中连接/DTLS/DNS/超时相关段落；先删去用户名、网址隐私和其他敏感信息。不要发送密码。
- 没有同事端证据前，不盲目更换 DNS、降低 MTU、禁用 IPv6 或更改传输协议。站点负载、网络对 UDP/DTLS 的限制和 DNS 延迟仍是待区分因素。

## 官方依据

- [OpenConnect Windows 驱动要求](https://www.infradead.org/openconnect/building.html)
- [OpenConnect 传输与选项](https://www.infradead.org/openconnect/manual.html)
- [Wintun 分发说明](https://www.wintun.net/)
- [sing-tun v0.7.3 内嵌 Wintun](https://github.com/SagerNet/sing-tun/blob/v0.7.3/internal/wintun/dll_windows_amd64.go)
- [Microsoft .NET Framework 系统要求](https://learn.microsoft.com/dotnet/framework/get-started/system-requirements)
- [sing-box 路由动作](https://sing-box.sagernet.org/configuration/route/rule_action/)
