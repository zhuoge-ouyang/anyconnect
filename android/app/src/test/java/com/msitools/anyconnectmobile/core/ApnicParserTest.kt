package com.msitools.anyconnectmobile.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

class ApnicParserTest {
    @Test
    fun parsesCnIpv4CountsAndIpv6PrefixesWithoutIncludingOtherCountries() {
        val data = """
            # APNIC allocations
            2|apnic|20261001|10|19830101|20261001|+1000
            apnic|CN|asn|4134|1|19931217|allocated
            apnic|CN|ipv4|1.0.1.0|256|20110414|allocated
            apnic|CN|ipv4|1.0.8.0|2048|20110414|allocated
            apnic|JP|ipv4|1.0.16.0|4096|20110412|allocated
            apnic|CN|ipv6|2001:250::|32|20000101|allocated
        """.trimIndent()

        val result = ApnicParser.parse(data)

        assertEquals(3, result.size)
        assertEquals("1.0.1.0/24", result[0].toString())
        assertEquals("1.0.8.0/21", result[1].toString())
        assertEquals(IpFamily.IPV6, result[2].family)
        assertEquals(32, result[2].prefixLength)
        assertEquals(ApnicParser.parseCachedCidr("2001:250::/32"), result[2])
    }

    @Test
    fun deduplicatesAllocationsAndAcceptsFullIpv6Notation() {
        val result = ApnicParser.parse("""
            apnic|CN|ipv6|2001:0250:0000:0000:0000:0000:0000:0000|32|20000101|allocated
            apnic|CN|ipv6|2001:250::|32|20000101|allocated
        """.trimIndent())

        assertEquals(1, result.size)
    }

    @Test
    fun rejectsHostnamesInsteadOfResolvingThem() {
        assertRejected("apnic|CN|ipv4|example.com|256|20110414|allocated")
        assertRejected("apnic|CN|ipv6|example.com|32|20110414|allocated")
        assertRejected("apnic|CN|ipv6|2001:250::%eth0|32|20110414|allocated")
    }

    @Test
    fun rejectsInvalidCountsAddressesAndMisalignedAllocations() {
        listOf("0", "300", "4294967297", "+256", "256bad").forEach { count ->
            assertRejected("apnic|CN|ipv4|1.0.1.0|$count|20110414|allocated")
        }
        assertRejected("apnic|CN|ipv4|1.0.1.1|256|20110414|allocated")
        assertRejected("apnic|CN|ipv4|256.0.1.0|256|20110414|allocated")
        assertRejected("apnic|CN|ipv4|01.0.1.0|256|20110414|allocated")
        assertRejected("apnic|CN|ipv4|2001:250::|256|20110414|allocated")
    }

    @Test
    fun rejectsInvalidIpv6PrefixesAndCompression() {
        listOf("0", "129", "-1", "+32").forEach { prefix ->
            assertRejected("apnic|CN|ipv6|2001:250::|$prefix|20110414|allocated")
        }
        listOf("2001:::250", "2001::250::", "2001:250:1", "2001:gggg::").forEach { address ->
            assertRejected("apnic|CN|ipv6|$address|32|20110414|allocated")
        }
        assertRejected("apnic|CN|ipv6|2001:250::1|32|20110414|allocated")
    }

    @Test
    fun rejectsWholeDatasetWhenCnRecordIsDamaged() {
        val failure = assertRejected("""
            apnic|CN|ipv4|1.0.1.0|256|20110414|allocated
            apnic|CN|ipv4|broken|256|20110414|allocated
        """.trimIndent())

        assertTrue(failure.message.orEmpty().contains("第 2 行"))
    }

    @Test
    fun rejectsEmptyAndIncompleteDatasets() {
        assertRejected("# placeholder only")
        assertRejected("apnic|JP|ipv4|1.0.1.0|256|20110414|allocated")
        assertRejected("apnic|CN|ipv4|1.0.1.0|256")
        assertRejected("apnic|CN")
    }

    private fun assertRejected(data: String): IllegalArgumentException {
        try {
            ApnicParser.parse(data)
            fail("Invalid APNIC data was accepted")
        } catch (failure: IllegalArgumentException) {
            return failure
        }
        error("Expected parser failure")
    }
}
