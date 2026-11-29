# 国内直连新增白名单审计：Pinterest

日期：2026-09-30。用户报告：添加 `https://www.pinterest.com/` 后页面能打开，但空白、转圈或图片不显示；重连无效，国外直连可用。

## 结论

新增域名会进入配置、会话和生成的路由/DNS 规则；没有发现“新增条目完全不参与国内直连”的断链。规则只覆盖输入的主机及其子域，不自动覆盖父域、同级子域或第三方资源域。只添加 `www.pinterest.com` 无法让 `s.pinimg.com`、`i.pinimg.com` 走 VPN。这与用户描述的首页可开、资源不完整高度吻合。

针对内置 TUN 后端，建议将 `pinterest.com` 和 `pinimg.com` 作为两条国外白名单添加。现有 `www.pinterest.com` 可以保留。隔离规则测试确认这能覆盖下表中的三个域名；尚未在朋友电脑验证完整浏览、登录、图片及动态加载。

## 已检查的链路

- 原生输入解析：`native/ui-host/Host.cs` 的 `Target.Parse` 从网址提取原始 host，保留 `www`。
- 命令投递：`internal/dashboard/controller.go` 将添加命令派发给 `OnAddForeignDomain`。
- 添加与刷新：`cmd/main.go:1826` 更新配置和 `SetForeignWhitelist`，调用 `Save` 和 `refreshRoutesIfConnected`。
- 会话应用：`internal/tun/session.go:222` 的 `Refresh` 重启 sing-box；`startSingBoxLocked` 使用最新 `ForeignDomains`、`ForeignCIDRs` 生成配置。初始化也从配置传入这两个字段。
- 路由与 DNS：`BuildSingBoxConfig` 的国内直连分支将国外域名后缀规则指向 `vpn-direct`，DNS 指向 `dns-vpn`；未命中的流量走 `direct-local`。
- 静态后端另有局限：`internal/domainroute/resolver.go:32` 仅通过系统 DNS 解析所列的具体主机，生成当时的 IP 路由，不提供 TUN 式子域后缀覆盖，解析失败记录日志后跳过。因此不能把 TUN 测试结果泛化为 Cisco 静态后端结果。

## 实际规则引擎验证

使用本地 `bin/tools/sing-box.exe` 1.12.17，复用当前生成配置的路由结构，在临时副本里替换测试白名单。用 localhost DNS 返回测试地址 `203.0.113.9`，通过 localhost mixed 入站提交带真实 TLS ClientHello 的 IP 连接；两个出口替换为 localhost SOCKS 接收器，记录所选出口后主动拒绝，不连接真实目的站。

| 测试请求的 TLS 域名 | 仅添加 www.pinterest.com | 添加 pinterest.com 与 pinimg.com |
| --- | --- | --- |
| www.pinterest.com | vpn-direct | vpn-direct |
| s.pinimg.com | direct-local | vpn-direct |
| i.pinimg.com | direct-local | vpn-direct |

另外复现了独立边界：有白名单 DNS 查询，但后续 TLS 没有可识别域名时，国内直连仍选 direct-local；VPN 默认模式选 vpn-direct。临时配置仅开启 reverse_mapping 仍未修复该 TLS 用例，不能将此开关作为完整修复。该现象未被认定为朋友 Pinterest 故障的原因，也未模拟完整 ECH 浏览器握手。

该测试使用真实 sing-box 路由引擎，但没有启动 TUN、连接/断开 VPN、修改系统路由或生产配置；不等价于朋友电脑的浏览器端到端验收。

## 验证结果

- `go test ./internal/config ./internal/dashboard ./internal/domainroute -count=1` 对应包通过。
- 设置 `ANYCONNECT_PACKAGED_SINGBOX=D:\project\anyconnect\bin\tools\sing-box.exe` 后，`go test ./internal/tun -count=1` 通过，包含四种生成配置的 sing-box check。首次误填为 bin 根目录导致检查失败；修正路径后通过。
- `go test ./internal/ui -run '^TestNativeWinFormsBehavior$' -count=1` 通过，覆盖实际 WinForms 输入与 Go 命令协议校验。
- `go run artifacts/whitelist-config-audit-20260930.go`：在 Go 临时可执行文件目录中执行真实新增、Save、Load、规则生成；域名/IP/DNS 规则均保留并通过断言。
- `python artifacts/whitelist-audit-20260930.py`：14 个出口选择用例符合预期，结果见同名 JSON。

## 其他已发现问题与边界

保存白名单失败时，添加回调仅记录日志，仍返回成功并尝试刷新内存规则；白名单窗口也先显示已提交行。这可能造成“列表有条目”与“已持久化/已生效”混淆，但没有证据表明朋友此次触发了保存失败。

本机对 Pinterest 首页的普通 HTTPS 获取遇到连接重置，绑定现有 VPN 接口的独立 HTTP 探测超时；未取得当前完整页面资源清单。Pinterest 官方开发者代码确认使用 `s.pinimg.com` 提供脚本：https://developers.pinterest.com/docs/track-conversions/pinterest-tag/ 。这不是 Pinterest 所有浏览功能依赖域名的完整清单。

本轮仅新增审计脚本、结果和说明，没有修改产品代码、现有白名单、运行中的 VPN、安装包；工作区原有修改予以保留。
