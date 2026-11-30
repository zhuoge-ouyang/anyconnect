package com.msitools.anyconnectmobile.service

import com.msitools.anyconnectmobile.core.IpCidr
import java.net.InetAddress
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DnsRouteTableTest {
    private val short = DnsQuery("short.example", DnsRecordType.A)
    private val long = DnsQuery("long.example", DnsRecordType.A)

    @Test
    fun refreshesEachHostOnItsOwnTtlInsteadOfTheShortestOne() {
        val table = table()
        assertEquals(listOf(short, long), table.due(0L))

        table.record(0L, mapOf(short to answer(5L, "1.1.1.1"), long to answer(600L, "2.2.2.2")))

        assertTrue(table.due(29_999L).isEmpty())
        assertEquals(listOf(short), table.due(30_000L))
        assertEquals(30_000L, table.delayUntilNextRefresh(0L))
        table.record(30_000L, mapOf(short to answer(5L, "1.1.1.1")))
        assertEquals(listOf(short, long), table.due(601_000L))
    }

    @Test
    fun unansweredHostsStayDueAndNeverStallTheSchedule() {
        val table = table()
        table.record(1_000L, mapOf(long to answer(600L, "2.2.2.2")))
        assertEquals(listOf(short), table.due(1_000L))
        assertEquals(30_000L, table.delayUntilNextRefresh(1_000L))
    }

    /** CDN 地址轮换时，已经装进路由表的地址要留着；否则每次刷新都像是“路由变了”。 */
    @Test
    fun rotatingAnswersAccumulateInsteadOfReplacingEachOther() {
        val table = table()
        table.record(0L, mapOf(short to answer(5L, "1.1.1.1", "1.1.1.2"), long to answer(600L, "2.2.2.2")))
        table.record(30_000L, mapOf(short to answer(5L, "1.1.1.3")))
        assertEquals(routes("1.1.1.1", "1.1.1.2", "1.1.1.3", "2.2.2.2"), table.routes())

        // 一小时没再出现的旧地址才退场；正在用的不受影响。
        table.record(3_700_000L, mapOf(short to answer(5L, "1.1.1.3")))
        assertEquals(routes("1.1.1.3", "2.2.2.2"), table.routes())
    }

    @Test
    fun capDropsTheOldestRetainedAddressesButNeverCurrentOnes() {
        val table = DnsRouteTable(listOf(short, long), DnsRefreshPace.RARE)
        fun block(third: Int, size: Int) = Array(size) { "1.1.$third.${it + 1}" }
        table.record(0L, mapOf(short to answer(5L, *block(1, 60)), long to answer(600L, "2.2.2.2")))
        table.record(30_000L, mapOf(short to answer(5L, *block(2, 100))))
        assertEquals(routes(*block(1, 60), *block(2, 100), "2.2.2.2"), table.routes())

        // 上限 200：新的 120 个和 2.2.2.2 都在用，只能再留 79 个，最早那批先走。
        table.record(60_000L, mapOf(short to answer(5L, *block(3, 120))))
        assertEquals(200, table.routes().size)
        assertTrue(table.routes().containsAll(routes(*block(3, 120), "2.2.2.2")))
        assertTrue(table.routes().intersect(routes(*block(1, 60))).isEmpty())

        table.record(90_000L, mapOf(short to answer(5L, *block(4, 250))))
        assertEquals(routes(*block(4, 250), "2.2.2.2"), table.routes())
    }

    @Test
    fun hostsWithoutAddressesAreRecheckedWithoutBlockingOthers() {
        val table = table()
        table.record(0L, mapOf(short to DnsWireResponse(emptyList(), 3, false), long to answer(600L, "2.2.2.2")))
        assertEquals(routes("2.2.2.2"), table.routes())
        assertTrue(table.due(300_000L).isEmpty())
        assertEquals(listOf(short), table.due(301_000L))
    }

    private fun table() = DnsRouteTable(listOf(short, long), DnsRefreshPace.PROMPT)

    private fun answer(ttl: Long, vararg addresses: String) = DnsWireResponse(
        records = addresses.map { DnsAddressRecord(InetAddress.getByName(it), ttl) },
        responseCode = 0,
        truncated = false,
    )

    private fun routes(vararg addresses: String): Set<IpCidr> =
        addresses.mapTo(mutableSetOf()) { IpCidr.from(InetAddress.getByName(it)) }
}
