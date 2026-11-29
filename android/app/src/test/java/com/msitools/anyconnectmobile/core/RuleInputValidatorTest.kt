package com.msitools.anyconnectmobile.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class RuleInputValidatorTest {
    @Test
    fun supportsAliasesAndTheExpandersSeparatorsAndComments() {
        val raw = " Google，谷歌;goole；YouTube\nwww.google.com # Google 网站\n"
        assertNull(RuleInputValidator.validate(raw))
        val normalized = RuleInputValidator.normalize(raw)
        assertEquals("google\n谷歌\ngoole\nyoutube\nwww.google.com", normalized)
        val expanded = WhitelistRuleExpander.expand(normalized)
        assertTrue("accounts.google.com" in expanded)
        assertTrue("youtu.be" in expanded)
    }

    @Test(timeout = 1_000)
    fun validatesUnresolvableHostsWithoutLookingThemUp() {
        assertNull(RuleInputValidator.validate("never-resolves.invalid\nhttps://unknown-name.invalid/path?q=one"))
        assertEquals(
            "never-resolves.invalid\nunknown-name.invalid",
            RuleInputValidator.normalize("never-resolves.invalid\nhttps://unknown-name.invalid/path?q=one"),
        )
    }

    @Test
    fun normalizesInternationalDomainsBeforeTheExistingParser() {
        val raw = "https://例子.测试/路径\n例子.测试\nHTTPS://Example.COM.:443/a?q=1#section"
        assertNull(RuleInputValidator.validate(raw))
        val normalized = RuleInputValidator.normalize(raw)
        assertEquals("xn--fsqu00a.xn--0zwm56d\nxn--fsqu00a.xn--0zwm56d\nexample.com", normalized)
        assertEquals(listOf("xn--fsqu00a.xn--0zwm56d", "example.com"), WhitelistRuleExpander.expand(normalized))
    }

    @Test
    fun supportsIpv4Ipv6AndBothCidrBoundaryPrefixes() {
        val raw = "0.0.0.0/0\n255.255.255.255/32\n::/0\n2001:DB8::1/128\n::ffff:192.0.2.128\nhttps://[2001:db8::2]:443/path"
        assertNull(RuleInputValidator.validate(raw))
        assertEquals(
            "0.0.0.0/0\n255.255.255.255/32\n::/0\n2001:db8::1/128\n::ffff:192.0.2.128\n2001:db8::2",
            RuleInputValidator.normalize(raw),
        )
        assertNull(RuleInputValidator.validate("2001:db8:0:1:2:3:4:5\n0:0:0:0:0:ffff:192.0.2.1"))
    }

    @Test
    fun rejectsMappedIpv6CidrsInDottedHexExpandedAndCompressedForms() {
        val addresses = listOf(
            "::ffff:192.0.2.128", "::FFFF:C000:0280", "0::ffff:c000:280",
            "0:0:0:0:0:ffff:192.0.2.128", "0:0:0:0:0:ffff:c000:280",
            "0000:0000:0000:0000:0000:FFFF:C000:0280", "::ffff:0:0",
        )
        for (address in addresses) {
            for (prefix in listOf(32, 128)) {
                val raw = "$address/$prefix"
                val error = RuleInputValidator.validate(raw)
                assertTrue(raw, requireNotNull(error).contains("请使用普通 IPv4/CIDR"))
                try {
                    RuleInputValidator.normalize(raw)
                    throw AssertionError("Mapped IPv6 CIDR must not be saved: $raw")
                } catch (failure: IllegalArgumentException) {
                    assertTrue(requireNotNull(failure.message).contains("普通 IPv4/CIDR"))
                }
            }
        }
    }

    @Test
    fun preservesBareMappedAddressesAndValidIpv6CidrRules() {
        val bare = listOf("::ffff:192.0.2.128", "::FFFF:C000:0280", "0:0:0:0:0:FFFF:192.0.2.128")
        for (address in bare) {
            assertNull(address, RuleInputValidator.validate(address))
            assertEquals(address.lowercase(), RuleInputValidator.normalize(address))
        }
        val ipv6 = listOf(
            "2001:db8::1/128", "::/128", "::1/128", "::fffe:c000:280/128",
            "1::ffff:c000:280/128", "::ffff:0:c000:280/128", "64:ff9b::192.0.2.128/128",
        )
        for (raw in ipv6) {
            assertNull(raw, RuleInputValidator.validate(raw))
            assertEquals(raw, RuleInputValidator.normalize(raw))
        }
        assertNull(RuleInputValidator.validate("192.0.2.128/32"))
    }

    @Test
    fun rejectsInvalidAddressesAndOutOfRangePrefixes() {
        val invalid = listOf(
            "256.1.1.1", "1.2.3", "01.2.3.4", "1.2.3.4/33", "1.2.3.4/-1",
            "1.2.3.4/99999999999999", "2001:db8::/129", "2001:db8::/-1", "example.com/24",
            "2001::db8::1", "2001:db8:::1", "2001:db8:0:0:0:0:0:1::", "2001:db8:1",
            "::ffff:256.1.1.1", "192.0.2.1::", "fe80::1%wlan0", "[::1]", "2001:db8::g",
        )
        for (raw in invalid) assertNotNull(raw, RuleInputValidator.validate(raw))
    }

    @Test
    fun rejectsMalformedUrlsCredentialsWhitespaceAndUnsupportedSchemes() {
        val invalid = listOf(
            "", " # 只有注释\n,；", "exam ple.com", "example.\tcom", "localhost", "-bad.example",
            "bad_.example", "example..com", "example.com..", "xn--.com", "https://example.com:65536",
            "https://example.com:", "https://example.com:-1", "https://example.com:abc", "https://",
            "https://user:password@example.com", "https://user@例子.测试", "ftp://example.com/path",
            "https:/example.com", "https://example.com/%zz", "https://example.com/a b", "https://[::1]oops",
            "example.com/path", "https://localhost", "https://[1.2.3.4]/", "https://example.com:80:90",
        )
        for (raw in invalid) assertNotNull(raw, RuleInputValidator.validate(raw))
    }

    @Test
    fun reportsTheFirstInvalidRuleAndDoesNotNormalizeInvalidInput() {
        val error = RuleInputValidator.validate("example.com\n2001::db8::1\n256.1.1.1")
        assertTrue(requireNotNull(error).startsWith("第 2 条规则："))
        try {
            RuleInputValidator.normalize("1.2.3.4/33")
            throw AssertionError("Invalid CIDR must not be accepted for saving")
        } catch (error: IllegalArgumentException) {
            assertTrue(requireNotNull(error.message).contains("0 到 32"))
        }
    }
}
