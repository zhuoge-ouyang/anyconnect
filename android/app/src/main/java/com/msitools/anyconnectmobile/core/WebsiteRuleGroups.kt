package com.msitools.anyconnectmobile.core

data class WebsiteDomain(
    val domain: String,
    val purpose: String,
)

data class WebsiteRuleGroup(
    val name: String,
    val domains: List<WebsiteDomain>,
)

/**
 * Reviewed desktop website groups for explicit selection and resource previews.
 * These are not crawl results and do not imply suffix coverage by Android VPN routes.
 */
object WebsiteRuleGroups {
    val all: List<WebsiteRuleGroup> = listOf(
        WebsiteRuleGroup("Pinterest", listOf(
            WebsiteDomain("pinterest.com", "网站与接口"),
            WebsiteDomain("pinimg.com", "图片、脚本与静态资源"),
        )),
        WebsiteRuleGroup("YouTube", listOf(
            WebsiteDomain("youtube.com", "网站与接口"),
            WebsiteDomain("ytimg.com", "封面与静态资源"),
            WebsiteDomain("googlevideo.com", "视频资源"),
            WebsiteDomain("ggpht.com", "头像与图片"),
        )),
        WebsiteRuleGroup("GitHub", listOf(
            WebsiteDomain("github.com", "网站与接口"),
            WebsiteDomain("githubassets.com", "页面静态资源"),
            WebsiteDomain("githubusercontent.com", "原始文件与下载资源"),
        )),
        WebsiteRuleGroup("ChatGPT / OpenAI", listOf(
            WebsiteDomain("chatgpt.com", "ChatGPT 网站"),
            WebsiteDomain("openai.com", "OpenAI 网站、登录与接口"),
            WebsiteDomain("oaistatic.com", "页面静态资源"),
            WebsiteDomain("oaiusercontent.com", "文件与图片资源"),
            WebsiteDomain("chat.com", "网站入口"),
        )),
        WebsiteRuleGroup("Canva", listOf(
            WebsiteDomain("canva.com", "国际站与设计工作台"),
            WebsiteDomain("canva.ai", "AI 工具"),
            WebsiteDomain("canvacode.com", "交互作品"),
            WebsiteDomain("canva-apps.com", "应用"),
            WebsiteDomain("canva.link", "分享链接"),
        )),
        WebsiteRuleGroup("Midjourney", listOf(
            WebsiteDomain("midjourney.com", "网站、登录与图片资源"),
        )),
        WebsiteRuleGroup("TapNow 国际站", listOf(
            WebsiteDomain("tapnow.ai", "国际站、工作台与接口"),
        )),
        WebsiteRuleGroup("Hyper3D / Rodin", listOf(
            WebsiteDomain("hyper3d.ai", "工作台与文档"),
            WebsiteDomain("api.hyper3d.com", "Rodin 接口"),
        )),
        WebsiteRuleGroup("Tripo 3D", listOf(
            WebsiteDomain("tripo3d.ai", "网站、工作台、登录与接口"),
            WebsiteDomain("data.tripo3d.com", "3D 模型与贴图资源"),
        )),
        WebsiteRuleGroup("GitLab", listOf(
            WebsiteDomain("gitlab.com", "网站与接口"),
            WebsiteDomain("gitlab-static.net", "页面静态资源"),
        )),
    )
}
