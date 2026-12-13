package com.msitools.anyconnectmobile.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class BuiltInWhitelistTest {
    @Test
    fun carriesDesktopForeignWhitelistForDomesticDirectMode() {
        assertEquals(120, BuiltInWhitelist.foreignVpnDomains.size)
        assertTrue("chatgpt.com" in BuiltInWhitelist.foreignVpnDomains)
        assertTrue("youtube.com" in BuiltInWhitelist.foreignVpnDomains)
        assertTrue("githubcopilot.com" in BuiltInWhitelist.foreignVpnDomains)
        val domains = BuiltInWhitelist.foreignVpnDomains
        assertEquals(domains.distinct(), domains)
        val expected = listOf(
            "gemini.google.com", "aistudio.google.com", "google.com", "canva.com", "grok.com", "x.ai",
            "twitter.com", "x.com", "pbs.twimg.com", "studio.tripo3d.ai", "data.tripo3d.com", "midjourney.com",
            "api.openai.com", "files.oaiusercontent.com", "app.tapnow.ai", "pinterest.com", "i.pinimg.com",
            "hyper3d.ai", "api.hyper3d.com", "z-library.sk",
        )
        val effective = BuiltInWhitelist.effectiveRules(ConnectionMode.DOMESTIC_DIRECT, "")
        assertTrue(effective.containsAll(expected))
        assertTrue(effective.none {
            "claude" in it || "anthropic" in it || it.endsWith(".cn") || it == "tripo3d.com" || it == "tapnow.media"
        })
    }

    @Test
    fun carriesDesktopDomesticWhitelistForForeignDirectMode() {
        assertEquals(134, BuiltInWhitelist.domesticDirectDomains.size)
        assertTrue("baidu.com" in BuiltInWhitelist.domesticDirectDomains)
        assertTrue("weixin.qq.com" in BuiltInWhitelist.domesticDirectDomains)
        assertTrue("xiaohongshu.com" in BuiltInWhitelist.domesticDirectDomains)
        assertTrue("steamcontent.com" in BuiltInWhitelist.domesticDirectDomains)
    }

    @Test
    fun mergesBuiltInAndCustomRulesWithoutDuplicates() {
        val rules = BuiltInWhitelist.effectiveRules(
            ConnectionMode.DOMESTIC_DIRECT,
            "chatgpt.com\nexample.com",
        )

        assertEquals(1, rules.count { it == "chatgpt.com" })
        assertEquals(rules.distinct(), rules)
        assertTrue("example.com" in rules)
    }
}
