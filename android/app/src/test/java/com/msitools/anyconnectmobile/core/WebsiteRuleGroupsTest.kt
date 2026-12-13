package com.msitools.anyconnectmobile.core

import org.junit.Assert.assertEquals
import org.junit.Test

class WebsiteRuleGroupsTest {
    @Test
    fun matchesReviewedDesktopCatalogNamesDomainsAndPurposes() {
        val expected = listOf(
            "Pinterest" to listOf("pinterest.com" to "网站与接口", "pinimg.com" to "图片、脚本与静态资源"),
            "YouTube" to listOf("youtube.com" to "网站与接口", "ytimg.com" to "封面与静态资源",
                "googlevideo.com" to "视频资源", "ggpht.com" to "头像与图片"),
            "GitHub" to listOf("github.com" to "网站与接口", "githubassets.com" to "页面静态资源",
                "githubusercontent.com" to "原始文件与下载资源"),
            "ChatGPT / OpenAI" to listOf("chatgpt.com" to "ChatGPT 网站", "openai.com" to "OpenAI 网站、登录与接口",
                "oaistatic.com" to "页面静态资源", "oaiusercontent.com" to "文件与图片资源", "chat.com" to "网站入口"),
            "Canva" to listOf(
                "canva.com" to "国际站与设计工作台",
                "canva.ai" to "AI 工具",
                "canvacode.com" to "交互作品",
                "canva-apps.com" to "应用",
                "canva.link" to "分享链接",
            ),
            "Midjourney" to listOf(
                "midjourney.com" to "网站、登录与图片资源",
            ),
            "TapNow 国际站" to listOf(
                "tapnow.ai" to "国际站、工作台与接口",
            ),
            "Hyper3D / Rodin" to listOf(
                "hyper3d.ai" to "工作台与文档",
                "api.hyper3d.com" to "Rodin 接口",
            ),
            "Tripo 3D" to listOf(
                "tripo3d.ai" to "网站、工作台、登录与接口",
                "data.tripo3d.com" to "3D 模型与贴图资源",
            ),
            "GitLab" to listOf("gitlab.com" to "网站与接口", "gitlab-static.net" to "页面静态资源"),
        )

        assertEquals(expected, WebsiteRuleGroups.all.map { group ->
            group.name to group.domains.map { it.domain to it.purpose }
        })
    }
}
