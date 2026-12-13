package config

import "strings"

// WebsiteGroup is a reviewed set of domain suffixes, not a live crawl result.
type WebsiteGroup struct {
	Name    string          `json:"name"`
	Domains []WebsiteDomain `json:"domains"`
}

type WebsiteDomain struct {
	Domain  string `json:"domain"`
	Purpose string `json:"purpose"`
}

// Existing built-in service domains are grouped for explicit user selection.
// Pinterest's resource host is also documented at:
// https://developers.pinterest.com/docs/track-conversions/pinterest-tag/
func WebsiteGroups() []WebsiteGroup {
	return []WebsiteGroup{
		{"Pinterest", []WebsiteDomain{{"pinterest.com", "网站与接口"}, {"pinimg.com", "图片、脚本与静态资源"}}},
		{"YouTube", []WebsiteDomain{{"youtube.com", "网站与接口"}, {"ytimg.com", "封面与静态资源"}, {"googlevideo.com", "视频资源"}, {"ggpht.com", "头像与图片"}}},
		{"GitHub", []WebsiteDomain{{"github.com", "网站与接口"}, {"githubassets.com", "页面静态资源"}, {"githubusercontent.com", "原始文件与下载资源"}}},
		{"ChatGPT / OpenAI", []WebsiteDomain{{"chatgpt.com", "ChatGPT 网站"}, {"openai.com", "OpenAI 网站、登录与接口"}, {"oaistatic.com", "页面静态资源"}, {"oaiusercontent.com", "文件与图片资源"}, {"chat.com", "网站入口"}}},
		{"Canva", []WebsiteDomain{{"canva.com", "国际站与设计工作台"}, {"canva.ai", "AI 工具"}, {"canvacode.com", "交互作品"}, {"canva-apps.com", "应用"}, {"canva.link", "分享链接"}}},
		{"Midjourney", []WebsiteDomain{{"midjourney.com", "网站、登录与图片资源"}}},
		{"TapNow 国际站", []WebsiteDomain{{"tapnow.ai", "国际站、工作台与接口"}}},
		{"Hyper3D / Rodin", []WebsiteDomain{{"hyper3d.ai", "工作台与文档"}, {"api.hyper3d.com", "Rodin 接口"}}},
		{"GitLab", []WebsiteDomain{{"gitlab.com", "网站与接口"}, {"gitlab-static.net", "页面静态资源"}}},
		{"Tripo 3D", []WebsiteDomain{{"tripo3d.ai", "网站、工作台、登录与接口"}, {"data.tripo3d.com", "3D 模型与贴图资源"}}},
		{"Google Colab", []WebsiteDomain{{"colab.google", "Colab 入口"}, {"colab.research.google.com", "Notebook 工作台"}, {"colab.googleusercontent.com", "运行时输出与代理"}, {"drive.google.com", "Google Drive 挂载与存储"}, {"gradio.live", "WebUI 在线预览"}}},
		{"MiniMax / Hailuo AI", []WebsiteDomain{{"minimax.io", "国际站与视频生成 API"}, {"hailuoai.video", "海螺国际站与视频 CDN"}, {"minimax.chat", "海外接口与文件下载 CDN"}}},
		{"NotebookLM / Gemini Notebook", []WebsiteDomain{{"notebook.google", "品牌短链入口"}, {"notebook.google.com", "应用工作台与接口"}, {"notebooklm.google", "旧品牌短链，跳转到新入口"}, {"notebooklm.google.com", "旧域名，跳转到新域名"}, {"notebooklm-pa.googleapis.com", "移动端接口与文件上传"}}},
		{"Jules", []WebsiteDomain{{"jules.google", "品牌短链入口"}, {"jules.google.com", "网页版与任务列表"}, {"jules.googleapis.com", "官方 API"}}},
		{"Google 相册", []WebsiteDomain{{"photos.google.com", "相册网页版"}, {"photoslibrary.googleapis.com", "相册 API 与照片选择器"}}},
		{"Google One", []WebsiteDomain{{"one.google.com", "存储空间与会员"}, {"pay.google.com", "购买与续费（跳到 Google 钱包）"}, {"wallet.google.com", "Google 钱包"}, {"play.google.com", "Play 订阅管理"}}},
	}
}

func FindWebsiteGroup(raw string) (WebsiteGroup, bool) {
	host := NormalizeDomain(raw)
	for _, group := range WebsiteGroups() {
		for _, item := range group.Domains {
			if host == item.Domain || strings.HasSuffix(host, "."+item.Domain) {
				return group, true
			}
		}
	}
	return WebsiteGroup{}, false
}
