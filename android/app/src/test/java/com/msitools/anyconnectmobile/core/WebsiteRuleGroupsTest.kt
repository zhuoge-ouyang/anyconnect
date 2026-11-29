package com.msitools.anyconnectmobile.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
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

        assertEquals(expected, WebsiteRuleGroups.all().map { group ->
            group.name to group.domains.map { it.domain to it.purpose }
        })
    }

    @Test
    fun matchesExactHostsCaseAndDotBoundedSubdomains() {
        WebsiteRuleGroups.all().forEach { group ->
            group.domains.forEach { item ->
                assertEquals(group.name, WebsiteRuleGroups.find(item.domain)?.name)
                assertEquals(group.name, WebsiteRuleGroups.find("resource.nested.${item.domain}")?.name)
            }
        }
        assertEquals("Pinterest", WebsiteRuleGroups.find("I.PINIMG.COM")?.name)
        assertEquals("ChatGPT / OpenAI", WebsiteRuleGroups.find("AUTH.OPENAI.COM")?.name)
    }

    @Test
    fun rejectsLookalikeDomainsAndUnownedSuffixes() {
        listOf(
            "notpinterest.com", "evilpinimg.com", "pinterest.com.evil.example", "pinimg.com.evil.example",
            "github.com.evil.example", "notgithubusercontent.com", "chatgpt.com.evil.example",
            "evilopenai.com", "claude.ai.evil.example", "notanthropic.com", "evilgitlab-static.net",
            "pinterest.co", "pіnterest.com", "xn--pinterest-spoof.com", "unknown.example",
        ).forEach { host -> assertNull(host, WebsiteRuleGroups.find(host)) }
    }

    @Test
    fun rejectsMalformedHostsUrlsPortsAndUnnormalizedText() {
        listOf(
            "", ".pinterest.com", "a..pinterest.com", "pinterest.com.", "https://pinterest.com/path",
            "pinterest.com:443", "pinterest.com/path", "pinterest.com ", "bad_.pinterest.com",
            "-bad.pinterest.com", "bad-.pinterest.com", "a".repeat(64) + ".pinterest.com",
        ).forEach { host -> assertNull(host, WebsiteRuleGroups.find(host)) }
    }

    @Test
    fun callerCannotAlterSubsequentlyReturnedCatalog() {
        val first = WebsiteRuleGroups.all().first()
        (first.domains as MutableList<WebsiteDomain>)[0] = WebsiteDomain("evil.example", "changed")

        assertEquals("pinterest.com", WebsiteRuleGroups.all().first().domains.first().domain)
        assertEquals("Pinterest", WebsiteRuleGroups.find("www.pinterest.com")?.name)
    }
}
