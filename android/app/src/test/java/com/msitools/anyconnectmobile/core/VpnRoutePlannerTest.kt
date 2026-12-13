package com.msitools.anyconnectmobile.core

import java.net.InetAddress
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class VpnRoutePlannerTest {
    private val ipv4 = setOf(IpFamily.IPV4)
    private val foreignHost = IpCidr.parse("8.8.8.8/32")
    private val domesticHost = IpCidr.parse("110.242.68.66/32")
    private val vpnDns = IpCidr.parse("172.31.255.250/32")

    @Test
    fun domesticDirectBootstrapCapturesOnlyVpnDnsBeforeHostResolution() {
        val plan = VpnRoutePlanner.create(
            mode = ConnectionMode.DOMESTIC_DIRECT,
            families = ipv4,
            resolvedRules = emptyList(),
            tunnelRoutes = listOf(vpnDns),
            sdkInt = 31,
        )

        assertTrue(plan.includes == listOf(vpnDns))
        assertTrue(plan.excludes.isEmpty())
    }

    @Test
    fun domesticDirectOnlyIncludesForeignWhitelistAndVpnDns() {
        val plan = VpnRoutePlanner.create(
            mode = ConnectionMode.DOMESTIC_DIRECT,
            families = ipv4,
            resolvedRules = listOf(foreignHost),
            tunnelRoutes = listOf(vpnDns),
            sdkInt = 31,
        )

        assertTrue(plan.includes.any { it.contains(InetAddress.getByName("8.8.8.8")) })
        assertTrue(plan.includes.any { it.contains(InetAddress.getByName("172.31.255.250")) })
        assertFalse(plan.includes.any { it.prefixLength == 0 })
        assertTrue(plan.excludes.isEmpty())
    }

    @Test
    fun foreignDirectUsesDefaultVpnAndDirectExclusionsOnApi33() {
        val plan = VpnRoutePlanner.create(
            mode = ConnectionMode.FOREIGN_DIRECT,
            families = ipv4,
            resolvedRules = listOf(domesticHost),
            tunnelRoutes = listOf(vpnDns),
            sdkInt = 33,
        )

        assertTrue(plan.includes.any { it.prefixLength == 0 })
        assertTrue(plan.includes.any { it == vpnDns })
        assertTrue(plan.excludes.any { it.contains(InetAddress.getByName("110.242.68.66")) })
        assertTrue(plan.excludes.any { it.contains(InetAddress.getByName("192.168.3.1")) })
    }

    /** 换路由表时系统按顺序逐条添加；DNS 和隧道网段排最前，断档最短。 */
    @Test
    fun tunnelRoutesComeFirstAndStayInTheTunnelInBothModes() {
        val tunnelSubnet = IpCidr.parse("10.104.0.0/16")
        for (mode in ConnectionMode.entries) {
            for (sdkInt in listOf(31, 33)) {
                val plan = VpnRoutePlanner.create(
                    mode = mode,
                    families = ipv4,
                    resolvedRules = listOf(foreignHost),
                    tunnelRoutes = listOf(vpnDns, tunnelSubnet),
                    sdkInt = sdkInt,
                )
                assertTrue("$mode on API $sdkInt", plan.includes.take(2) == listOf(vpnDns, tunnelSubnet))
                assertFalse("$mode on API $sdkInt", tunnelSubnet in plan.excludes)
            }
        }
    }

    /** VpnService 对回环地址抛 "Bad address"，只要出现一条，整条连接就建不起来。 */
    @Test
    fun neverHandsLoopbackRoutesToVpnService() {
        val loopbackAnswers = listOf(IpCidr.parse("127.0.0.1/32"), IpCidr.parse("::1/128"), foreignHost)
        for (mode in ConnectionMode.entries) {
            for (sdkInt in listOf(29, 32, 33, 35)) {
                val plan = VpnRoutePlanner.create(
                    mode = mode,
                    families = setOf(IpFamily.IPV4, IpFamily.IPV6),
                    resolvedRules = loopbackAnswers,
                    tunnelRoutes = listOf(vpnDns),
                    sdkInt = sdkInt,
                )
                assertFalse(
                    "$mode on API $sdkInt",
                    (plan.includes + plan.excludes).any { it.address().isLoopbackAddress },
                )
                assertFalse(
                    "$mode on API $sdkInt must not route loopback into the tunnel",
                    plan.includes.any { it.prefixLength > 0 && it.contains(InetAddress.getByName("127.0.0.1")) },
                )
            }
        }
    }

    @Test
    fun foreignDirectUsesComplementRoutesBeforeApi33() {
        val plan = VpnRoutePlanner.create(
            mode = ConnectionMode.FOREIGN_DIRECT,
            families = ipv4,
            resolvedRules = listOf(domesticHost),
            tunnelRoutes = listOf(vpnDns),
            sdkInt = 31,
        )

        assertTrue(plan.excludes.isEmpty())
        assertFalse(plan.includes.any { it.prefixLength == 0 })
        assertTrue(plan.includes.any { it == vpnDns })
        assertTrue(plan.includes.any { it.contains(InetAddress.getByName("8.8.8.8")) })
        assertFalse(plan.includes.any { it.contains(InetAddress.getByName("110.242.68.66")) })
        assertFalse(plan.includes.any { it.contains(InetAddress.getByName("192.168.3.1")) })
    }

    @Test
    fun directExclusionsCannotOverrideTunnelDnsOrSubnet() {
        val dns = IpCidr.parse("11.0.1.53/32")
        val subnet = IpCidr.parse("192.168.0.0/16")
        val narrower = IpCidr.parse("11.1.0.0/24")
        val plan = VpnRoutePlanner.create(
            ConnectionMode.FOREIGN_DIRECT, ipv4, listOf(dns, narrower, domesticHost),
            listOf(dns, subnet, IpCidr.parse("11.1.0.0/16")), 35,
        )
        assertTrue(plan.includes.containsAll(listOf(dns, subnet)))
        assertTrue(plan.excludes.intersect(plan.includes.toSet()).isEmpty())
        assertFalse(narrower in plan.excludes)
        assertTrue(domesticHost in plan.excludes)
    }
}
