# 分流守卫 · 完整安装包 1.1.3.0

构建日期：2026-11-29 22:25。安装包：`artifacts/AnyConnectSplitTunnelSetup-1.1.3.exe`。

- 大小：69 765 632 字节
- SHA-256：`32F0928B34692DD6EB2053118D46EB6496CE61D0DEF57736EB2A9DB07368CDFD`
- 校验文件：`AnyConnectSplitTunnelSetup-1.1.3.exe.sha256`
- 签名状态：**未签名**。首次运行 Windows 可能弹 SmartScreen「已保护你的电脑」，
  需要点「更多信息 → 仍要运行」。

## 这一版改了什么

**默认国外白名单整份重建。** 国内直连模式下默认走 VPN 的网站改为：

- AI：Gemini、OpenAI / Codex / ChatGPT、Claude、Cursor、Perplexity、Grok / xAI。
  OpenAI 和 Claude 的子域按官方公布的放行清单补齐（含 `claude.com`、`claudeusercontent.com`、
  `ws.chatgpt.com`、登录验证用的 WorkOS / Cloudflare 验证域名）。
- Google 系：Google、Gmail、YouTube。
- 社交与资讯：X / Twitter、Reddit、维基百科、Instagram / Facebook / WhatsApp、Discord、Telegram。
- 开发：GitHub、GitLab、Hugging Face、PyTorch、Docker Hub。
- 其他：Pornhub、Z-Library。

共 194 个域名。每组写主域名和常用子域：TUN 后端按后缀匹配，Cisco 静态后端只路由列出的具体域名。

**新增默认国外 IP 白名单。** 先收 Telegram 官方公布的 14 个 IP 段
（core.telegram.org/resources/cidr.txt）：Telegram 客户端直接连 IP，只加域名不够。
发布模板里的 `foreign_ip_exceptions` 段和域名名单一样由代码生成。

**同一服务器地址的重复站点合并。** 内置站点从 18 个减到 14 个（02 杭州、06 徐州同 01 上海，
05 贵州同 03 深圳，26 加拿大同 24 美国）。老配置里的重复项在加载时自动合并，
`preferred_site` 指向被合并站点时改到保留的那条。

覆盖安装**不改**已有的 `configs/config.yaml`：已经在用的白名单保持原样，新名单只用于全新安装；
想用新名单可以在白名单窗口里自己加。

## 安装包里有什么（payload 共 34 个文件）

- 主程序 `anyconnect-split.exe`、界面 `anyconnect-ui.exe`、卸载器 `uninstall.exe`
- 自带 OpenConnect v9.12-222-g6d2a883 与 sing-box 1.12.17（TUN 后端不需要另装任何东西）
- 默认配置 `configs/config.yaml`（发行模板，不含账号密码）
- 原生界面资源（背景图、品牌图、联系作者二维码）

**不含** Cisco Secure Client 安装包。只有想用「Cisco 静态路由」后端时才需要本机已安装它。

## 验证

- `go test ./cmd/... ./internal/...`（除会打开真实窗口的 `internal/ui`）全部通过；`go vet ./internal/config` 通过。
- 新增测试：内置名单里每个域名、每个 IP 段都必须是规范形式；发布模板解析出来的域名和 IP 名单
  必须与代码一致。
- 打包期用随包 sing-box 实跑 24 个生成配置，全部被接受。
- 本机覆盖安装 1.1.2.0 → 1.1.3.0（按安装向导同样的步骤）：卸载入口、主程序、界面、卸载器均为
  1.1.3.0；原配置保留（196 个域名、14 个 IP 段、线路「24.美国」）；装完 6 秒内程序和 sing-box
  起来，10 秒内 VPN 连上；`claude.ai`、`chatgpt.com`、`perplexity.ai` 出口 US，未列入白名单的
  `cloudflare.com` 出口 CN；Gemini、YouTube、X、Hugging Face、Telegram、百度均返回 200。
- 回滚素材：安装前的完整 `bin` 备份在 `.tmp/pkg-1.1.3/backup-bin-20261129-222633/`（本机，不在仓库里）。

## 注意

- 覆盖安装会先让旧程序正常退出，VPN 会短暂中断。
- 安装到 Program Files 以外的目录时，安装器会收紧该目录权限（普通用户只读）。
- 每次启动都会请求一次管理员权限（要改路由表和 TUN 设备）。
- 安装包不带账号：默认线路列表是公开的服务端地址，能不能用取决于你有没有对应账号。
- Z-Library 没有公开的官方域名清单，网址经常更换，换了新网址需要在白名单里补。
