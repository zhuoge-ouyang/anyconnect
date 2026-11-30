package com.msitools.anyconnectmobile.service

import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.IpCidr
import com.msitools.anyconnectmobile.core.IpFamily
import com.msitools.anyconnectmobile.core.VpnRoutePlanner
import java.net.InetAddress
import java.util.Random
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DnsRefreshPolicyTest {
    /** 系统缓存没过期时重查，只会拿到同一份旧答案。 */
    @Test
    fun refreshesRightAfterTheSystemCacheExpires() {
        assertEquals(301_000L, DnsRefreshPolicy.delayMillis(300L, DnsRefreshPace.PROMPT))
        assertEquals(301_000L, DnsRefreshPolicy.delayMillis(300L, DnsRefreshPace.RELAXED))
    }

    @Test
    fun clampsVeryShortAndVeryLongTtls() {
        assertEquals(30_000L, DnsRefreshPolicy.delayMillis(1L, DnsRefreshPace.PROMPT))
        assertEquals(300_000L, DnsRefreshPolicy.delayMillis(1L, DnsRefreshPace.RELAXED))
        for (pace in DnsRefreshPace.entries) {
            assertEquals(1_800_000L, DnsRefreshPolicy.delayMillis(86_400L, pace))
        }
    }

    @Test
    fun paceFollowsWhatAMissedAddressOrARouteReloadCosts() {
        for (sdkInt in listOf(29, 31, 35)) {
            assertEquals(DnsRefreshPace.PROMPT, DnsRefreshPace.of(ConnectionMode.DOMESTIC_DIRECT, sdkInt))
        }
        assertEquals(DnsRefreshPace.RELAXED, DnsRefreshPace.of(ConnectionMode.FOREIGN_DIRECT, 33))
        assertEquals(DnsRefreshPace.RARE, DnsRefreshPace.of(ConnectionMode.FOREIGN_DIRECT, 32))
    }

    @Test
    fun keepsRotatingAddressesWellBeyondTheirTtl() {
        assertEquals(3_700_000L, DnsRefreshPolicy.expirationMillis(100_000L, 5L))
        assertEquals(86_500_000L, DnsRefreshPolicy.expirationMillis(100_000L, 86_400L))
    }

    /** 补集路由要一次性交给系统，太多会超出进程间通信的大小上限。 */
    @Test
    fun complementRoutesStayFarBelowTheSystemLimit() {
        val random = Random(7)
        val direct = List(DnsRefreshPace.RARE.routeLimit) {
            IpCidr.from(
                InetAddress.getByAddress(
                    byteArrayOf((1 + random.nextInt(220)).toByte(), random.nextInt(256).toByte(),
                        random.nextInt(256).toByte(), random.nextInt(256).toByte()),
                ),
            )
        }
        val plan = VpnRoutePlanner.create(
            mode = ConnectionMode.FOREIGN_DIRECT,
            families = setOf(IpFamily.IPV4),
            resolvedRules = direct,
            tunnelRoutes = emptyList(),
            sdkInt = 31,
        )
        assertTrue("${plan.includes.size}", plan.includes.size < 5_000)
    }
}
