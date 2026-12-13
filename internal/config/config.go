package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	DefaultPreferredSite      = "03.国内专线-深圳节点"
	TrafficBackendAuto        = "auto"
	TrafficBackendOpenTun     = "openconnect_tun"
	TrafficBackendCiscoStatic = "cisco_static"
	DefaultRouteEntryLimit    = 2000

	// SplitModeDomesticDirect: 默认全部直连，仅国外白名单走 VPN。
	SplitModeDomesticDirect = "domestic_direct"
	// SplitModeForeignDirect: 默认全部走 VPN，仅国内白名单直连（兼容旧行为）。
	SplitModeForeignDirect = "foreign_direct"
)

type VPNSite struct {
	Name     string `yaml:"name"`   // 站点名称，如 "深圳"、"香港"、"美国"、"日本"
	Server   string `yaml:"server"` // 服务器地址
	ISPProxy bool   `yaml:"isp_proxy,omitempty"`
}

type DomainGroup struct {
	Key     string
	Name    string
	Domains []string
}

type Config struct {
	OriginalGateway        string   `yaml:"original_gateway"`
	OriginalInterfaceIndex int      `yaml:"original_interface_index"`
	OriginalIPv6Gateway    string   `yaml:"original_ipv6_gateway"`
	OriginalIPv6Interface  int      `yaml:"original_ipv6_interface_index"`
	SplitTunnelEnabled     bool     `yaml:"split_tunnel_enabled"`
	IPv6SplitEnabled       bool     `yaml:"ipv6_split_enabled"`
	AutoStart              bool     `yaml:"auto_start"`
	AutoConnect            bool     `yaml:"auto_connect"`
	PreferredSite          string   `yaml:"preferred_site"`
	SavedUsername          string   `yaml:"saved_username"`
	DomesticDomains        []string `yaml:"domestic_domain_exceptions"`
	// RemovedDefaultDomesticDomains 记录用户主动删掉的内置国内域名。每次加载
	// 都会把内置名单并回去，没有这份记录的话默认项永远删不掉（U10）。
	RemovedDefaultDomesticDomains []string  `yaml:"removed_default_domestic_domains,omitempty"`
	DomesticCIDRs                 []string  `yaml:"domestic_ip_exceptions"`
	ForeignDomains                []string  `yaml:"foreign_domain_exceptions"`
	ForeignCIDRs                  []string  `yaml:"foreign_ip_exceptions"`
	SplitMode                     string    `yaml:"split_mode"`
	RouteEntryLimit               int       `yaml:"route_entry_limit"`
	LogLevel                      string    `yaml:"log_level"`
	VPNSites                      []VPNSite `yaml:"vpn_sites"` // 多个 VPN 站点配置
	VPNCLIPath                    string    `yaml:"vpncli_path"`
	TrafficBackend                string    `yaml:"traffic_backend"`
	OpenConnectPath               string    `yaml:"openconnect_path"`
	SingBoxPath                   string    `yaml:"sing_box_path"`
	// LocalDNSServer 是“国内直连 / 国内域名”的自定义本地 UDP DNS。留空表示
	// 默认使用阿里加密公共 DNS（https://223.5.5.5/dns-query）；仅在公司内网
	// 必须使用自建 DNS 服务器时再填具体 IPv4 地址。
	LocalDNSServer string `yaml:"local_dns_server,omitempty"`

	ISPProxy ISPProxyConfig `yaml:"isp_proxy"`
}

func DefaultConfig() *Config {
	return &Config{
		SplitTunnelEnabled: true,
		IPv6SplitEnabled:   false,
		AutoStart:          false,
		AutoConnect:        false,
		PreferredSite:      DefaultPreferredSite,
		DomesticDomains:    defaultDomesticDomains(),
		LogLevel:           "warn",
		VPNSites:           defaultVPNSites(),
		TrafficBackend:     TrafficBackendAuto,
		SplitMode:          SplitModeDomesticDirect,
		ForeignDomains:     defaultForeignDomains(),
		ForeignCIDRs:       defaultForeignCIDRs(),
		RouteEntryLimit:    DefaultRouteEntryLimit,
		ISPProxy:           defaultISPProxyConfig(),
	}
}

func DefaultDomesticDomainGroups() []DomainGroup {
	groups := make([]DomainGroup, 0, len(builtInDomesticDomainGroups))
	for _, group := range builtInDomesticDomainGroups {
		groups = append(groups, DomainGroup{
			Key:     group.Key,
			Name:    group.Name,
			Domains: append([]string(nil), group.Domains...),
		})
	}
	return groups
}

func defaultDomesticDomains() []string {
	return flattenDomainGroups(builtInDomesticDomainGroups)
}

var builtInDomesticDomainGroups = []DomainGroup{
	{
		Key:  "baidu",
		Name: "百度",
		Domains: []string{
			"baidu.com",
			"bdstatic.com",
			"bdimg.com",
			"baidubce.com",
			"hao123.com",
		},
	},
	{
		Key:  "sina_weibo",
		Name: "新浪/微博",
		Domains: []string{
			"sina.com",
			"sina.com.cn",
			"sinaimg.cn",
			"weibo.com",
			"weibo.cn",
			"t.cn",
		},
	},
	{
		Key:  "wechat_tim",
		Name: "微信/TIM/腾讯基础服务",
		Domains: []string{
			"qq.com",
			"wechat.com",
			"weixin.qq.com",
			"wx.qq.com",
			"mp.weixin.qq.com",
			"res.wx.qq.com",
			"weixin110.qq.com",
			"tim.qq.com",
			"gtimg.cn",
			"gtimg.com",
			"qpic.cn",
			"idqqimg.com",
			"qlogo.cn",
			"myqcloud.com",
		},
	},
	{
		Key:  "bilibili",
		Name: "哔哩哔哩",
		Domains: []string{
			"bilibili.com",
			"bilibili.tv",
			"biligame.com",
			"biliapi.net",
			"bilivideo.com",
			"hdslb.com",
			"b23.tv",
		},
	},
	{
		Key:  "alibaba_ecommerce",
		Name: "淘宝/天猫/闲鱼/阿里云",
		Domains: []string{
			"taobao.com",
			"tmall.com",
			"tmall.hk",
			"goofish.com",
			"2.taobao.com",
			"alipay.com",
			"alicdn.com",
			"tbcdn.cn",
			"mmstat.com",
			"alibaba.com",
			"alibaba-inc.com",
			"alibabausercontent.com",
			"aliyun.com",
			"aliyuncs.com",
			"alyasset.com",
		},
	},
	{
		Key:  "jd",
		Name: "京东",
		Domains: []string{
			"jd.com",
			"360buy.com",
			"360buyimg.com",
			"jdcdn.com",
			"jcloud.com",
			"jdcloud.com",
		},
	},
	{
		Key:  "xiaohongshu",
		Name: "小红书",
		Domains: []string{
			"xiaohongshu.com",
			"xhscdn.com",
			"xhslink.com",
		},
	},
	{
		Key:  "douyin",
		Name: "抖音/字节",
		Domains: []string{
			"douyin.com",
			"iesdouyin.com",
			"douyinpic.com",
			"douyinvod.com",
			"douyinstatic.com",
			"amemv.com",
			"snssdk.com",
			"bytedance.com",
			"byteimg.com",
			"bytednsdoc.com",
			"toutiao.com",
		},
	},
	{
		Key:  "pinduoduo",
		Name: "拼多多",
		Domains: []string{
			"pinduoduo.com",
			"yangkeduo.com",
			"pddpic.com",
			"pddcdn.com",
		},
	},
	{
		Key:  "banks",
		Name: "常用银行",
		Domains: []string{
			"icbc.com.cn",
			"abchina.com",
			"boc.cn",
			"bankofchina.com",
			"ccb.com",
			"bankcomm.com",
			"psbc.com",
			"cmbchina.com",
			"cmbc.com.cn",
			"cebbank.com",
			"citicbank.com",
			"spdb.com.cn",
			"cib.com.cn",
			"hxb.com.cn",
			"bank.pingan.com",
			"pingan.com",
			"cgbchina.com.cn",
			"bankofbeijing.com.cn",
			"bankofshanghai.com",
			"nbcb.com.cn",
			"srcb.com",
			"hsbank.com.cn",
			"czbank.com",
			"hrbb.com.cn",
		},
	},
	{
		Key:  "domestic_games",
		Name: "国内游戏公司",
		Domains: []string{
			"game.qq.com",
			"wegame.com.cn",
			"start.qq.com",
			"tencent.com",
			"163.com",
			"netease.com",
			"neteasegames.com",
			"game.163.com",
			"mihoyo.com",
			"mhyurl.cn",
			"yuanshen.com",
			"hoyoverse.com",
			"hoyolab.com",
			"bhsr.com",
			"wanmei.com",
			"perfectworld.com",
			"37.com",
			"4399.com",
			"xoyo.com",
			"seasunwbl.com",
			"ztgame.com",
			"youzu.com",
			"lilith.com",
		},
	},
	{
		Key:  "platform_11",
		Name: "11 对战平台",
		Domains: []string{
			"5211game.com",
			"www.5211game.com",
		},
	},
}

// builtInForeignDomainGroups 是国内直连模式下默认走 VPN 的国外白名单，按用途分组。
// 它是这份名单唯一的数据源：configs/config.dist.yaml 里的那段由
// RenderDistListsTemplate 生成，改名单只改这里。
//
// TUN 按后缀匹配。静态后端只解析具体主机，因此还需列出登录、接口和资源主机。
// Gemini Canvas、Nano Banana 和 ChatGPT Images 通过各自产品的现有入口访问。
var builtInForeignDomainGroups = []DomainGroup{
	{
		Key:  "gemini",
		Name: "Gemini",
		Domains: []string{
			"gemini.google.com",
			"gemini.google",
			"aistudio.google.com",
			"generativelanguage.googleapis.com",
			"cloudcode-pa.googleapis.com",
			"ai.google.dev",
			"geminicli.com",
			"deepmind.google",
			"deepmind.com",
		},
	},
	{
		Key:  "openai",
		Name: "OpenAI / Codex / ChatGPT",
		Domains: []string{
			"openai.com",
			"chatgpt.com",
			"chat.com",
			"oaistatic.com",
			"oaiusercontent.com",
			"oaistatsig.com",
			"openaimerge.com",
			"sora.com",
			"api.openai.com",
			"auth.openai.com",
			"auth0.openai.com",
			"platform.openai.com",
			"cdn.openai.com",
			"cdn.platform.openai.com",
			"chat.openai.com",
			"ws.chatgpt.com",
			"cdn.oaistatic.com",
			"files.oaiusercontent.com",
			// 登录与人机验证：放进同一条线路，避免登录时出口地区前后不一致。
			"workos.com",
			"workoscdn.com",
			"workos.imgix.net",
			"challenges.cloudflare.com",
		},
	},
	{
		Key:  "canva",
		Name: "Canva",
		Domains: []string{
			"canva.com",
			"www.canva.com",
			"canva.ai",
			"canvacode.com",
			"canva-apps.com",
			"canva.link",
		},
	},
	{
		Key:  "midjourney",
		Name: "Midjourney",
		Domains: []string{
			"midjourney.com",
			"www.midjourney.com",
			"cdn.midjourney.com",
			"docs.midjourney.com",
		},
	},
	{
		Key:  "tapnow",
		Name: "TapNow 国际站",
		Domains: []string{
			"tapnow.ai",
			"www.tapnow.ai",
			"app.tapnow.ai",
			"docs.tapnow.ai",
			"mcp.tapnow.ai",
		},
	},
	{
		Key:  "pinterest",
		Name: "Pinterest",
		Domains: []string{
			"pinterest.com",
			"www.pinterest.com",
			"api.pinterest.com",
			"pinimg.com",
			"i.pinimg.com",
			"s.pinimg.com",
			"pin.it",
		},
	},
	{
		Key:  "hyper3d",
		Name: "Hyper3D / Rodin",
		Domains: []string{
			"hyper3d.ai",
			"docs.hyper3d.ai",
			"api.hyper3d.com",
		},
	},
	{
		Key:  "gmail",
		Name: "Gmail",
		Domains: []string{
			"gmail.com",
			"googlemail.com",
			"mail.google.com",
			"inbox.google.com",
		},
	},
	{
		Key:  "google",
		Name: "Google",
		Domains: []string{
			"google.com",
			"google.com.hk",
			"googleapis.com",
			"gstatic.com",
			"ggpht.com",
			"googleusercontent.com",
			"gvt1.com",
			"gvt2.com",
			"withgoogle.com",
			"recaptcha.net",
			"goo.gl",
			"g.co",
			"www.google.com",
			"accounts.google.com",
			"www.gstatic.com",
			"fonts.googleapis.com",
			"fonts.gstatic.com",
			"lh3.googleusercontent.com",
		},
	},
	{
		Key:  "youtube",
		Name: "YouTube",
		Domains: []string{
			"youtube.com",
			"youtu.be",
			"ytimg.com",
			"googlevideo.com",
			"youtube-nocookie.com",
			"www.youtube.com",
			"m.youtube.com",
			"i.ytimg.com",
			"yt3.ggpht.com",
		},
	},
	{
		Key:  "pornhub",
		Name: "Pornhub",
		Domains: []string{
			"pornhub.com",
			"phncdn.com",
			"www.pornhub.com",
			"ei.phncdn.com",
			"di.phncdn.com",
		},
	},
	{
		Key:  "x",
		Name: "X / Twitter",
		Domains: []string{
			"x.com",
			"twitter.com",
			"twimg.com",
			"t.co",
			"api.x.com",
			"api.twitter.com",
			"pbs.twimg.com",
			"abs.twimg.com",
			"video.twimg.com",
		},
	},
	{
		Key:  "github",
		Name: "GitHub",
		Domains: []string{
			"github.com",
			"githubusercontent.com",
			"githubassets.com",
			"github.io",
			"ghcr.io",
			"githubcopilot.com",
			"api.github.com",
			"codeload.github.com",
			"raw.githubusercontent.com",
			"objects.githubusercontent.com",
			"avatars.githubusercontent.com",
			"github.githubassets.com",
			"api.githubcopilot.com",
		},
	},
	{
		Key:  "gitlab",
		Name: "GitLab",
		Domains: []string{
			"gitlab.com",
			"gitlab-static.net",
			"registry.gitlab.com",
		},
	},
	{
		// Z-Library 没有公开的官方域名清单，网址经常更换；这里收的是 2026 年
		// 常见的入口和登录域名，换了新网址需要在白名单里补。
		Key:  "zlibrary",
		Name: "Z-Library",
		Domains: []string{
			"zlib.shop",
			"z-lib.id",
			"z-lib.gd",
			"z-lib.fm",
			"z-lib.gs",
			"z-lib.cx",
			"z-lib.mx",
			"z-library.sk",
			"1lib.sk",
			"singlelogin.re",
			"singlelogin.co",
		},
	},
	// 以下各组 2026-11-29 按本人同意的推荐加入。
	{
		Key:  "huggingface",
		Name: "Hugging Face",
		Domains: []string{
			"huggingface.co",
			"hf.co",
			"cdn-lfs.huggingface.co",
			"cdn-lfs.hf.co",
			"cas-bridge.xethub.hf.co",
		},
	},
	{
		Key:  "pytorch",
		Name: "PyTorch",
		Domains: []string{
			"pytorch.org",
			"download.pytorch.org",
		},
	},
	{
		Key:  "docker",
		Name: "Docker Hub",
		Domains: []string{
			"docker.com",
			"docker.io",
			"registry-1.docker.io",
			"auth.docker.io",
			"index.docker.io",
			"hub.docker.com",
			"download.docker.com",
			"desktop.docker.com",
			"production.cloudflare.docker.com",
		},
	},
	{
		Key:  "cursor",
		Name: "Cursor",
		Domains: []string{
			"cursor.com",
			"cursor.sh",
			"cursorapi.com",
			"cursor-cdn.com",
			"www.cursor.com",
			"api2.cursor.sh",
			"api3.cursor.sh",
			"repo42.cursor.sh",
			"marketplace.cursorapi.com",
		},
	},
	{
		Key:  "perplexity",
		Name: "Perplexity",
		Domains: []string{
			"perplexity.ai",
			"pplx.ai",
			"www.perplexity.ai",
		},
	},
	{
		Key:  "grok",
		Name: "Grok / xAI",
		Domains: []string{
			"x.ai",
			"grok.com",
			"api.x.ai",
			"accounts.x.ai",
		},
	},
	{
		Key:  "discord",
		Name: "Discord",
		Domains: []string{
			"discord.com",
			"discord.gg",
			"discordapp.com",
			"discordapp.net",
			"discord.media",
			"gateway.discord.gg",
			"cdn.discordapp.com",
			"media.discordapp.net",
		},
	},
	{
		// Telegram 客户端主要直接连官方 IP 段，IP 段见 builtInForeignCIDRGroups。
		Key:  "telegram",
		Name: "Telegram",
		Domains: []string{
			"telegram.org",
			"t.me",
			"telegram.me",
			"telesco.pe",
			"telegra.ph",
			"tdesktop.com",
			"web.telegram.org",
		},
	},
	{
		Key:  "reddit",
		Name: "Reddit",
		Domains: []string{
			"reddit.com",
			"redd.it",
			"redditmedia.com",
			"redditstatic.com",
			"www.reddit.com",
			"i.redd.it",
			"v.redd.it",
			"preview.redd.it",
		},
	},
	{
		Key:  "wikipedia",
		Name: "维基百科",
		Domains: []string{
			"wikipedia.org",
			"wikimedia.org",
			"wikidata.org",
			"wiktionary.org",
			"zh.wikipedia.org",
			"en.wikipedia.org",
			"upload.wikimedia.org",
		},
	},
	{
		Key:  "meta",
		Name: "Instagram / Facebook / WhatsApp",
		Domains: []string{
			"facebook.com",
			"fb.com",
			"fbcdn.net",
			"facebook.net",
			"fbsbx.com",
			"messenger.com",
			"instagram.com",
			"cdninstagram.com",
			"ig.me",
			"whatsapp.com",
			"whatsapp.net",
			"wa.me",
			"meta.com",
			"www.facebook.com",
			"www.instagram.com",
			"web.whatsapp.com",
		},
	},
	{
		Key:  "tripo3d",
		Name: "Tripo 3D",
		Domains: []string{
			"tripo3d.ai",
			"www.tripo3d.ai",
			"studio.tripo3d.ai",
			"api.tripo3d.ai",
			"auth.tripo3d.ai",
			"oauth.tripo3d.ai",
			"openapi.tripo3d.ai",
			"msapi.tripo3d.ai",
			"platform.tripo3d.ai",
			"docs.tripo3d.ai",
			"tripo-webapp-assets.tripo3d.ai",
			"tripo-public.tripo3d.ai",
			// 生成的 3D 模型与贴图托管在海外 Cloudflare 子域；tripo3d.com 主站走国内云节点，不整域放行。
			"data.tripo3d.com",
			"tripo-data.rg1.data.tripo3d.com",
		},
	},
	{
		Key:  "colab",
		Name: "Google Colab",
		Domains: []string{
			"colab.google",
			"colab.new",
			// colab.google.com 会跳到 colab.research.google.com，用户粘错域名时也要能走 VPN。
			"colab.google.com",
			"research.google",
			"colab.research.google.com",
			"colab.googleapis.com",
			"colab.googleusercontent.com",
			"drive.google.com",
			// Drive / Colab 下载文件走这个主机（TUN 的后缀规则已覆盖，静态后端要单独列）。
			"drive.usercontent.google.com",
			"storage.googleapis.com",
			// Colab 中运行 AI 生成 / WebUI 常用的在线预览通道。
			"gradio.live",
			"gradio.app",
			"trycloudflare.com",
		},
	},
	{
		Key:  "minimax",
		Name: "MiniMax / Hailuo AI",
		Domains: []string{
			// 国际站与海外视频生成接口 / CDN（国内站 minimaxi.com、hailuoai.com 保留直连）。
			"minimax.io",
			"www.minimax.io",
			"api.minimax.io",
			"platform.minimax.io",
			"agent.minimax.io",
			"hailuoai.video",
			"www.hailuoai.video",
			"cdn.hailuoai.video",
			"hailuo.ai",
			"minimax.chat",
			"api.minimax.chat",
			"filecdn.minimax.chat",
		},
	},
	{
		// NotebookLM 在 2026 年改名为 Gemini Notebook：品牌短链是 notebook.google，
		// 应用同时挂在 notebook.google.com 上，旧域名 notebooklm.google.com /
		// notebooklm.google 仍在服务并 301 到新域名。企业版（Workspace / Cloud）
		// 走 *.cloud.google.com；移动端接口和文件上传在 notebooklm-pa.googleapis.com，
		// Live 音频通道在 labstailwind.pa.googleapis.com。笔记里引用的图片、音频和
		// 导出文件走 googleusercontent.com / googleapis.com，已由 Google 组覆盖。
		Key:  "notebooklm",
		Name: "NotebookLM / Gemini Notebook",
		Domains: []string{
			"notebook.google",
			"notebooklm.google",
			"notebook.google.com",
			"notebooklm.google.com",
			"notebook.cloud.google.com",
			"notebooklm.cloud.google.com",
			"notebooklm-pa.googleapis.com",
			"labstailwind.pa.googleapis.com",
		},
	},
	{
		// Jules 是 Google 的异步编码代理：jules.google 是品牌短链（.google 顶级域
		// 和 notebook.google 一样，国内直连会被连接重置），网页版在 jules.google.com，
		// 官方 API 在 jules.googleapis.com（developers.google.com/jules/api）。
		// 代码仓库和 PR 侧走 GitHub，已由 GitHub 组覆盖。
		Key:  "jules",
		Name: "Jules",
		Domains: []string{
			"jules.google",
			"jules.google.com",
			"jules.googleapis.com",
		},
	},
	{
		// Google 相册：网页版在 photos.google.com，照片和缩略图由
		// googleusercontent.com 域名族提供（已在 Google 组），分享短链走 goo.gl；
		// 调用相册 API 或照片选择器的程序还要 photoslibrary.googleapis.com。
		Key:  "photos",
		Name: "Google 相册",
		Domains: []string{
			"photos.google.com",
			"photoslibrary.googleapis.com",
		},
	},
	{
		// Google One（存储空间与会员）：主站 one.google.com；购买和续费会跳到
		// Google Pay / 钱包（pay.google.com 现在重定向到 wallet.google.com）；
		// 通过 Play 订阅的会员在 play.google.com/store/account/subscriptions 管理。
		Key:  "googleone",
		Name: "Google One",
		Domains: []string{
			"one.google.com",
			"pay.google.com",
			"wallet.google.com",
			"play.google.com",
		},
	},
}

func defaultForeignDomains() []string {
	return flattenDomainGroups(builtInForeignDomainGroups)
}

// CIDRGroup 是一组按用途归类的 IP/CIDR。
type CIDRGroup struct {
	Key   string
	Name  string
	CIDRs []string
}

// builtInForeignCIDRGroups 是国内直连模式下默认走 VPN 的国外 IP 段。和域名名单一样
// 只在这里维护：configs/config.dist.yaml 的 foreign_ip_exceptions 段由
// RenderDistListsTemplate 生成。
var builtInForeignCIDRGroups = []CIDRGroup{
	{
		// Telegram 客户端直接连这些地址、不经过域名解析，只加域名规则不够。
		// 来源：https://core.telegram.org/resources/cidr.txt（2026-11-29 取）。
		Key:  "telegram",
		Name: "Telegram",
		CIDRs: []string{
			"91.105.192.0/23",
			"91.108.4.0/22",
			"91.108.8.0/22",
			"91.108.12.0/22",
			"91.108.16.0/22",
			"91.108.20.0/22",
			"91.108.56.0/22",
			"149.154.160.0/20",
			"185.76.151.0/24",
			"2001:67c:4e8::/48",
			"2001:b28:f23c::/48",
			"2001:b28:f23d::/48",
			"2001:b28:f23f::/48",
			"2a0a:f280::/32",
		},
	},
}

func defaultForeignCIDRs() []string {
	seen := map[string]struct{}{}
	cidrs := []string{}
	for _, group := range builtInForeignCIDRGroups {
		for _, raw := range group.CIDRs {
			cidr, ok := canonicalCIDR(raw)
			if !ok {
				continue
			}
			if _, dup := seen[cidr]; dup {
				continue
			}
			seen[cidr] = struct{}{}
			cidrs = append(cidrs, cidr)
		}
	}
	return cidrs
}

// flattenDomainGroups 把分组名单摊平成去重后的域名列表。
func flattenDomainGroups(groups []DomainGroup) []string {
	seen := map[string]struct{}{}
	domains := []string{}
	for _, group := range groups {
		for _, raw := range group.Domains {
			domain := NormalizeDomain(raw)
			if domain == "" {
				continue
			}
			if _, ok := seen[domain]; ok {
				continue
			}
			seen[domain] = struct{}{}
			domains = append(domains, domain)
		}
	}
	return domains
}

// defaultVPNSites 是内置站点名单，每个服务器入口只保留一个名字。旧版本里
// 02 杭州 / 06 徐州 与 01 上海、05 贵州与 03 深圳、26 加拿大与 24 美国是同一个
// 服务器地址（同一条线路），已删掉；老配置里的这些重复项由 dedupeVPNSites 在
// 加载时清理。站点编号保持不变，因为 preferred_site 等配置按名字引用站点。
func defaultVPNSites() []VPNSite {
	return []VPNSite{
		{Name: "01.国内专线-上海节点", Server: "https://api008621.ciscovnp.com:10000"},
		{Name: "03.国内专线-深圳节点", Server: "https://api008620.ciscovnp.com:10000"},
		{Name: "04.国内专线-北京节点", Server: "https://api008610.ciscovnp.com:10000"},
		{Name: "10.香港地区", Server: "https://api0852.ciscovnp.com:10000"},
		{Name: "11.台湾地区", Server: "https://api0886.ciscovnp.com:10000"},
		{Name: "19.印度尼西亚", Server: "https://api0062.ciscovnp.com:10000"},
		{Name: "20.泰国", Server: "https://api0066.ciscovnp.com:10000"},
		{Name: "21.韩国", Server: "https://api0082.ciscovnp.com:10000"},
		{Name: "22.日本", Server: "https://api0081.ciscovnp.com:10000"},
		{Name: "23.澳大利亚", Server: "https://api0061.ciscovnp.com:10000"},
		{Name: "24.美国", Server: "https://api0001.ciscovnp.com:10000"},
		{Name: "25.英国", Server: "https://api0044.ciscovnp.com:10000"},
		{Name: "27.土耳其", Server: "https://api0090.ciscovnp.com:10000"},
		{Name: "28.南非", Server: "https://api0027.ciscovnp.com:10000"},
	}
}

// SameVPNEndpoint 判断两个站点是不是同一个服务器入口。连接时只把 server 交给
// OpenConnect / vpncli，站点名只在本机显示，所以地址相同的站点就是同一条线路。
// 比较方式和管理台“同一服务器入口”提示一致：忽略首尾空白和大小写；带不同路径
// （认证组）的地址算不同入口。ISP 代理站点即使地址相同也经由代理连接，不算重复。
// 地址为空的站点无从判断，不算重复。
func SameVPNEndpoint(a, b VPNSite) bool {
	serverA, serverB := strings.TrimSpace(a.Server), strings.TrimSpace(b.Server)
	return serverA != "" && a.ISPProxy == b.ISPProxy && strings.EqualFold(serverA, serverB)
}

// dedupeVPNSites 去掉指向同一服务器入口的重复站点，只保留最先出现的那条，免得
// 同一条线路换个名字出现好几次迷惑用户。首选站点原来指向被删的站点时，改成指向
// 保留下来的那条（地址相同，实际连接的线路不变）。返回是否改动过，供加载时回写。
func (c *Config) dedupeVPNSites() bool {
	kept := make([]VPNSite, 0, len(c.VPNSites))
	replacement := map[string]string{}
	for _, site := range c.VPNSites {
		duplicateOf := -1
		for i, existing := range kept {
			if SameVPNEndpoint(existing, site) {
				duplicateOf = i
				break
			}
		}
		if duplicateOf < 0 {
			kept = append(kept, site)
			continue
		}
		if _, seen := replacement[site.Name]; !seen {
			replacement[site.Name] = kept[duplicateOf].Name
		}
	}
	if len(kept) == len(c.VPNSites) {
		return false
	}
	// 按 cmd/main.go preferredSite 的同一规则（先全名、再包含）找出首选站点实际
	// 指向哪一条，再看那一条是否被删。
	preferred := strings.TrimSpace(c.PreferredSite)
	resolved := ""
	for _, site := range c.VPNSites {
		if site.Name == preferred {
			resolved = site.Name
			break
		}
	}
	if resolved == "" && preferred != "" {
		for _, site := range c.VPNSites {
			if strings.Contains(site.Name, preferred) {
				resolved = site.Name
				break
			}
		}
	}
	if target, removed := replacement[resolved]; removed && resolved != target {
		c.PreferredSite = target
	}
	c.VPNSites = kept
	return true
}

func configPath() string {
	exe, _ := os.Executable()
	return filepath.Join(filepath.Dir(exe), "configs", "config.yaml")
}

// DetectVPNCLIPath 自动检测 vpncli.exe 路径
func DetectVPNCLIPath() string {
	path, _ := resolveVPNCLIPath("", vpnCLIPathCandidates())
	return path
}

// ResolveVPNCLIPath preserves a usable configured executable and redetects an
// installed Cisco client when an upgrade has removed its previous location.
func ResolveVPNCLIPath(configured string) (string, error) {
	return resolveVPNCLIPath(configured, vpnCLIPathCandidates())
}

func vpnCLIPathCandidates() []string {
	return []string{
		`C:\Program Files (x86)\Cisco\Cisco Secure Client\vpncli.exe`,
		`C:\Program Files\Cisco\Cisco Secure Client\vpncli.exe`,
		`C:\Program Files (x86)\Cisco\Cisco AnyConnect Secure Mobility Client\vpncli.exe`,
		`C:\Program Files\Cisco\Cisco AnyConnect Secure Mobility Client\vpncli.exe`,
	}
}

func resolveVPNCLIPath(configured string, candidates []string) (string, error) {
	configured = strings.TrimSpace(configured)
	var rejected error
	if isVPNCLIFile(configured) {
		// vpncli 会被以管理员身份启动，配置里的路径必须在受信任目录内。
		if _, err := TrustedExecutablePath(configured); err == nil {
			return configured, nil
		} else {
			rejected = err
		}
	}
	for _, candidate := range candidates {
		if isVPNCLIFile(candidate) {
			if _, err := TrustedExecutablePath(candidate); err == nil {
				return candidate, nil
			}
		}
	}
	if rejected != nil {
		return "", fmt.Errorf("配置的 Cisco VPN 客户端路径不受信任：%s（%v）；未找到已安装的 vpncli.exe", configured, rejected)
	}
	if configured != "" {
		return "", fmt.Errorf("配置的 Cisco VPN 客户端路径不可用：%s；未找到已安装的 vpncli.exe", configured)
	}
	return "", fmt.Errorf("未找到已安装的 Cisco VPN 客户端 vpncli.exe，请安装客户端或设置 vpncli_path")
}

func isVPNCLIFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// ErrConfigCorrupt 表示配置文件存在但无法解析。调用方在用默认配置继续运行
// 之前必须先 BackupCorruptConfig，否则随后的任何 Save 都会把用户的节点和
// 白名单覆盖掉。
var ErrConfigCorrupt = errors.New("config file is corrupt")

// Path 返回当前使用的配置文件路径。
func Path() string { return configPath() }

func Load() (*Config, error) {
	path := configPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg := DefaultConfig()
			_ = cfg.Save()
			return cfg, nil
		}
		return nil, err
	}
	cfg, needsSave, err := parseConfig(path, data)
	if err != nil {
		return nil, err
	}
	if resolved, err := ResolveVPNCLIPath(cfg.VPNCLIPath); err == nil {
		cfg.VPNCLIPath = resolved
	}
	if needsSave {
		_ = cfg.Save()
	}
	return cfg, nil
}

// parseConfig 解析并规范化配置内容。无法解析时返回包装了 ErrConfigCorrupt
// 的错误；needsSave 表示加载时做了需要回写的修正（文件里关闭了分流、
// 迁移了旧版 Codex 线路，或者合并了同一服务器入口的重复站点）。
func parseConfig(path string, data []byte) (*Config, bool, error) {
	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, false, fmt.Errorf("%w: %s: %v", ErrConfigCorrupt, path, err)
	}
	splitWasDisabled := !cfg.SplitTunnelEnabled
	// Detect whether split_mode was explicitly set in the config file.
	// Old configs without the key preserve the legacy foreign_direct behavior.
	var raw map[string]any
	_ = yaml.Unmarshal(data, &raw)
	_, hasSplitMode := raw["split_mode"]
	// 文件里写了 foreign_domain_exceptions（哪怕是空列表）就说明名单已经初始化
	// 过：用户清空后重启不能再被默认值填回去（U10）。
	_, hasForeignDomains := raw["foreign_domain_exceptions"]
	cfg.normalizeWith(hasSplitMode, hasForeignDomains)
	migratedCodexSite := migrateLegacyCodexSite(cfg, raw)
	// 放在 Codex 线路迁移之后：旧的 codex_preferred_site 可能正好是被合并掉的
	// 重复站点，先迁到 preferred_site，再随去重一起改到保留的那条。
	dedupedSites := cfg.dedupeVPNSites()
	return cfg, splitWasDisabled || migratedCodexSite || dedupedSites, nil
}

// migrateLegacyCodexSite 处理已删除的 Codex 智能选线。旧版本在“Codex 模式”下
// 实际连接的是 codex_preferred_site，而不是 preferred_site；升级后自动连接只看
// preferred_site，所以把仍在使用的那条线路迁过来，避免升级后悄悄换了线路。
// 保存后旧字段会被丢弃，迁移只发生一次；保存失败时下次加载会再迁移一次，结果相同。
func migrateLegacyCodexSite(cfg *Config, raw map[string]any) bool {
	active, _ := raw["codex_mode_active"].(bool)
	site, _ := raw["codex_preferred_site"].(string)
	site = strings.TrimSpace(site)
	if !active || site == "" || site == cfg.PreferredSite {
		return false
	}
	for _, candidate := range cfg.VPNSites {
		if candidate.Name == site {
			cfg.PreferredSite = site
			return true
		}
	}
	return false
}

func (c *Config) normalize() {
	c.normalizeWith(true, false)
}

func (c *Config) normalizeWith(hasSplitMode, foreignDomainsInitialized bool) {
	c.ISPProxy.normalize()
	// Split tunneling is a product invariant. Users choose the default route
	// mode, but cannot turn split routing into a system-wide VPN tunnel.
	c.SplitTunnelEnabled = true
	if len(c.VPNSites) == 0 {
		c.VPNSites = defaultVPNSites()
	}
	if c.RouteEntryLimit <= 0 {
		c.RouteEntryLimit = DefaultRouteEntryLimit
	}
	if c.LogLevel == "" {
		c.LogLevel = "warn"
	}
	// 留空表示“默认使用阿里加密公共 DNS（223.5.5.5 DoH）”。非空时必须是合法的 IPv4 地址：
	// 写错一个字符就等于把国内域名的解析指向不存在的服务器。
	if c.LocalDNSServer != "" {
		if addr, err := netip.ParseAddr(strings.TrimSpace(c.LocalDNSServer)); err != nil || !addr.Is4() {
			c.LocalDNSServer = ""
		} else {
			c.LocalDNSServer = addr.String()
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.TrafficBackend)) {
	case "", TrafficBackendAuto:
		c.TrafficBackend = TrafficBackendAuto
	case TrafficBackendOpenTun:
		c.TrafficBackend = TrafficBackendOpenTun
	case TrafficBackendCiscoStatic:
		c.TrafficBackend = TrafficBackendCiscoStatic
	default:
		c.TrafficBackend = TrafficBackendAuto
	}
	rawSplitMode := strings.TrimSpace(c.SplitMode)
	if rawSplitMode == "" {
		// Key missing on an existing config file => legacy install, keep
		// foreign_direct behavior. New installs (DefaultConfig) already set
		// domestic_direct and will persist it, so the key will be present on
		// subsequent loads.
		if !hasSplitMode {
			c.SplitMode = SplitModeForeignDirect
		} else {
			c.SplitMode = SplitModeDomesticDirect
		}
	} else if normalized, ok := NormalizeSplitMode(rawSplitMode); ok {
		c.SplitMode = normalized
	} else {
		c.SplitMode = SplitModeForeignDirect
	}
	if c.SplitMode == SplitModeDomesticDirect && len(c.ForeignDomains) == 0 && !foreignDomainsInitialized {
		c.ForeignDomains = defaultForeignDomains()
	}
	// 旧版本会把 IP 当成域名后缀存进域名名单（TUN 下永远匹配不到）；
	// 加载时移到对应的 IP/CIDR 名单，而不是悄悄丢掉。
	c.DomesticDomains, c.DomesticCIDRs = moveIPDomainEntries(c.DomesticDomains, c.DomesticCIDRs)
	c.ForeignDomains, c.ForeignCIDRs = moveIPDomainEntries(c.ForeignDomains, c.ForeignCIDRs)
	if isLegacyDefaultDomesticDomains(c.DomesticDomains) {
		c.DomesticDomains = defaultDomesticDomains()
	}
	c.RemovedDefaultDomesticDomains = normalizeRemovedDefaults(c.RemovedDefaultDomesticDomains)
	c.DomesticDomains = mergeDefaultDomesticDomains(c.DomesticDomains, c.RemovedDefaultDomesticDomains)
	if c.PreferredSite == "" || !utf8.ValidString(c.PreferredSite) {
		c.PreferredSite = defaultPreferredSite(c.VPNSites)
		return
	}
	for _, site := range c.VPNSites {
		if site.Name == c.PreferredSite || strings.Contains(site.Name, c.PreferredSite) {
			return
		}
	}
}

func defaultPreferredSite(sites []VPNSite) string {
	for _, site := range sites {
		if site.Name == DefaultPreferredSite {
			return site.Name
		}
	}
	for _, hint := range []string{"香港", "台湾", "日本", "韩国", "泰国", "澳大利亚", "英国", "美国", "加拿大"} {
		for _, site := range sites {
			if strings.Contains(site.Name, hint) {
				return site.Name
			}
		}
	}
	if len(sites) > 0 {
		return sites[0].Name
	}
	return DefaultPreferredSite
}

func isLegacyDefaultDomesticDomains(domains []string) bool {
	legacy := []string{
		"baidu.com",
		"bilibili.com",
		"qq.com",
		"taobao.com",
		"tmall.com",
		"jd.com",
		"alipay.com",
		"163.com",
		"douyin.com",
		"5211game.com",
		"www.5211game.com",
	}
	if len(domains) == 0 || len(domains) > len(legacy) {
		return false
	}
	legacySet := make(map[string]struct{}, len(legacy))
	for _, domain := range legacy {
		legacySet[domain] = struct{}{}
	}
	seen := make(map[string]struct{}, len(domains))
	for _, domain := range domains {
		domain = strings.TrimSpace(domain)
		if domain == "" {
			return false
		}
		if _, ok := legacySet[domain]; !ok {
			return false
		}
		if _, duplicate := seen[domain]; duplicate {
			return false
		}
		seen[domain] = struct{}{}
	}
	return true
}

// moveIPDomainEntries 把域名名单里的 IP 字面量移到 CIDR 名单（去重），其余条目原样保留。
func moveIPDomainEntries(domains, cidrs []string) ([]string, []string) {
	var keep []string
	moved := false
	for _, entry := range domains {
		if kind, canon, err := ParseRuleTarget(entry); err == nil && kind == RuleCIDR {
			moved = true
			if !slices.Contains(cidrs, canon) {
				cidrs = append(cidrs, canon)
			}
			continue
		}
		keep = append(keep, entry)
	}
	if !moved {
		return domains, cidrs
	}
	return keep, cidrs
}

// normalizeRemovedDefaults 只保留确实属于内置名单的域名，去重并保持顺序。
func normalizeRemovedDefaults(removed []string) []string {
	if len(removed) == 0 {
		return nil
	}
	defaults := make(map[string]struct{})
	for _, d := range defaultDomesticDomains() {
		defaults[d] = struct{}{}
	}
	out := make([]string, 0, len(removed))
	seen := make(map[string]struct{}, len(removed))
	for _, domain := range removed {
		domain = NormalizeDomain(domain)
		if _, ok := defaults[domain]; !ok {
			continue
		}
		if _, dup := seen[domain]; dup {
			continue
		}
		seen[domain] = struct{}{}
		out = append(out, domain)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isDefaultDomesticDomain(domain string) bool {
	for _, d := range defaultDomesticDomains() {
		if d == domain {
			return true
		}
	}
	return false
}

func mergeDefaultDomesticDomains(domains, removedDefaults []string) []string {
	skip := make(map[string]struct{}, len(removedDefaults))
	for _, domain := range removedDefaults {
		skip[domain] = struct{}{}
	}
	merged := make([]string, 0, len(domains)+len(defaultDomesticDomains()))
	seen := make(map[string]struct{}, len(merged)+len(domains))
	for _, domain := range defaultDomesticDomains() {
		if _, removed := skip[domain]; removed {
			continue
		}
		seen[domain] = struct{}{}
		merged = append(merged, domain)
	}
	for _, domain := range domains {
		domain = NormalizeDomain(domain)
		if domain == "" {
			continue
		}
		if _, ok := seen[domain]; ok {
			continue
		}
		// 持久化的名单里通常也带着内置项；被用户删掉的同样跳过。
		if _, removed := skip[domain]; removed {
			continue
		}
		seen[domain] = struct{}{}
		merged = append(merged, domain)
	}
	return merged
}

func (c *Config) Save() error {
	c.SplitTunnelEnabled = true
	path := configPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return writeConfigAtomic(path, data)
}

// Publish complete configuration only after the replacement has been written.
// A failed write/rename leaves the previous file available to the next launch.
func writeConfigAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// IsDomesticDirect reports whether the split mode defaults traffic to direct
// (only foreign whitelist goes through VPN).
func (c *Config) IsDomesticDirect() bool {
	return strings.EqualFold(strings.TrimSpace(c.SplitMode), SplitModeDomesticDirect)
}

// NormalizeSplitMode canonicalizes a supported split mode. Unknown values are
// rejected so interactive controls cannot silently select a different mode.
func NormalizeSplitMode(mode string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case SplitModeDomesticDirect:
		return SplitModeDomesticDirect, true
	case SplitModeForeignDirect:
		return SplitModeForeignDirect, true
	default:
		return "", false
	}
}

// NormalizeDomain strips protocol/path/port and returns a bare domain suffix,
// or empty if the input is not a valid domain. IP literals are rejected: they
// belong in the CIDR lists, where they are matched as addresses.
func NormalizeDomain(raw string) string {
	kind, value, err := ParseRuleTarget(raw)
	if err != nil || kind != RuleDomain {
		return ""
	}
	return value
}

// removeListEntry removes target from list. An entry written by an older
// version may not normalize any more (for example an IP saved as a domain);
// fall back to the exact text so the user can still delete it.
func removeListEntry(list []string, normalized, raw string) ([]string, bool) {
	target := normalized
	if target == "" {
		target = strings.TrimSpace(raw)
	}
	if target == "" {
		return list, false
	}
	for i, existing := range list {
		if existing == target {
			return append(list[:i], list[i+1:]...), true
		}
	}
	return list, false
}

// AddForeignDomain appends a foreign domain to the whitelist (deduplicated).
// Returns true if the list changed.
func (c *Config) AddForeignDomain(domain string) bool {
	domain = NormalizeDomain(domain)
	if domain == "" {
		return false
	}
	for _, existing := range c.ForeignDomains {
		if existing == domain {
			return false
		}
	}
	c.ForeignDomains = append(c.ForeignDomains, domain)
	return true
}

// AddDomesticDomain appends a domestic domain to the whitelist (deduplicated).
// Returns true if the list changed.
func (c *Config) AddDomesticDomain(domain string) bool {
	domain = NormalizeDomain(domain)
	if domain == "" {
		return false
	}
	// 用户重新添加一个之前删掉的内置域名：撤销删除记录。
	restored := c.forgetRemovedDefault(domain)
	for _, existing := range c.DomesticDomains {
		if existing == domain {
			return restored
		}
	}
	c.DomesticDomains = append(c.DomesticDomains, domain)
	return true
}

func (c *Config) forgetRemovedDefault(domain string) bool {
	for i, removed := range c.RemovedDefaultDomesticDomains {
		if removed == domain {
			c.RemovedDefaultDomesticDomains = append(c.RemovedDefaultDomesticDomains[:i:i], c.RemovedDefaultDomesticDomains[i+1:]...)
			if len(c.RemovedDefaultDomesticDomains) == 0 {
				c.RemovedDefaultDomesticDomains = nil
			}
			return true
		}
	}
	return false
}

// RemoveDomesticDomain removes a domestic domain from the whitelist. Removing a
// built-in domain is remembered, otherwise the next load would merge it back.
func (c *Config) RemoveDomesticDomain(domain string) bool {
	normalized := NormalizeDomain(domain)
	var removed bool
	c.DomesticDomains, removed = removeListEntry(c.DomesticDomains, normalized, domain)
	if removed && normalized != "" && isDefaultDomesticDomain(normalized) && !slices.Contains(c.RemovedDefaultDomesticDomains, normalized) {
		c.RemovedDefaultDomesticDomains = append(c.RemovedDefaultDomesticDomains, normalized)
	}
	return removed
}

// RemoveForeignDomain removes a foreign domain from the whitelist.
func (c *Config) RemoveForeignDomain(domain string) bool {
	var removed bool
	c.ForeignDomains, removed = removeListEntry(c.ForeignDomains, NormalizeDomain(domain), domain)
	return removed
}

// AddForeignCIDR appends a foreign IP/CIDR to the whitelist (deduplicated,
// canonicalized). Returns true if the list changed.
func (c *Config) AddForeignCIDR(cidr string) bool {
	canon, ok := canonicalCIDR(cidr)
	if !ok {
		return false
	}
	for _, existing := range c.ForeignCIDRs {
		if existing == canon {
			return false
		}
	}
	c.ForeignCIDRs = append(c.ForeignCIDRs, canon)
	return true
}

// AddDomesticCIDR appends a domestic IP/CIDR to the whitelist (deduplicated,
// canonicalized). Returns true if the list changed.
func (c *Config) AddDomesticCIDR(cidr string) bool {
	canon, ok := canonicalCIDR(cidr)
	if !ok {
		return false
	}
	for _, existing := range c.DomesticCIDRs {
		if existing == canon {
			return false
		}
	}
	c.DomesticCIDRs = append(c.DomesticCIDRs, canon)
	return true
}

// RemoveDomesticCIDR removes a domestic IP/CIDR from the whitelist.
func (c *Config) RemoveDomesticCIDR(cidr string) bool {
	canon, _ := canonicalCIDR(cidr)
	var removed bool
	c.DomesticCIDRs, removed = removeListEntry(c.DomesticCIDRs, canon, cidr)
	return removed
}

// RemoveForeignCIDR removes a foreign IP/CIDR from the whitelist.
func (c *Config) RemoveForeignCIDR(cidr string) bool {
	canon, _ := canonicalCIDR(cidr)
	var removed bool
	c.ForeignCIDRs, removed = removeListEntry(c.ForeignCIDRs, canon, cidr)
	return removed
}

func canonicalCIDR(cidr string) (string, bool) {
	cidr = strings.TrimSpace(cidr)
	if !strings.Contains(cidr, "/") {
		ip := net.ParseIP(cidr)
		if ip == nil {
			return "", false
		}
		if v4 := ip.To4(); v4 != nil {
			return v4.String() + "/32", true
		}
		return ip.To16().String() + "/128", true
	}
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", false
	}
	return ipNet.String(), true
}
