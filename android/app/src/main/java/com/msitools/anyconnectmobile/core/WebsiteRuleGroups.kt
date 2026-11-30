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
        WebsiteRuleGroup("Claude / Anthropic", listOf(
            WebsiteDomain("claude.ai", "Claude 网站"),
            WebsiteDomain("anthropic.com", "网站与接口"),
        )),
        WebsiteRuleGroup("GitLab", listOf(
            WebsiteDomain("gitlab.com", "网站与接口"),
            WebsiteDomain("gitlab-static.net", "页面静态资源"),
        )),
    )
}
