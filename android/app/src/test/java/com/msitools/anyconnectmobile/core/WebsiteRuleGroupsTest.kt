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
            "Claude / Anthropic" to listOf("claude.ai" to "Claude 网站", "anthropic.com" to "网站与接口"),
            "GitLab" to listOf("gitlab.com" to "网站与接口", "gitlab-static.net" to "页面静态资源"),
        )

        assertEquals(expected, WebsiteRuleGroups.all.map { group ->
            group.name to group.domains.map { it.domain to it.purpose }
        })
    }
}
