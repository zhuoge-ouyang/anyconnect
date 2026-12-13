package com.msitools.anyconnectmobile.service

import java.util.concurrent.Executor
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import com.msitools.anyconnectmobile.core.IpCidr

class VpnDnsRuleResolverTest {
    @Test
    fun transientOrStaleInterfacesAndIncompleteFinalRoutesDoNotReportConnected() {
        val dns = IpCidr.parse("10.0.0.53/32")
        val routes = setOf(dns, IpCidr.parse("192.0.2.0/24"))
        for (name in listOf(null, "", "tun0")) {
            check(!finalRoutesReady(name, "tun0", true, routes) { routes })
        }
        check(!finalRoutesReady("tun1", "tun0", false, routes) { routes })
        check(!finalRoutesReady("tun1", "tun0", true, routes) { setOf(dns) })
        check(finalRoutesReady("tun1", "tun0", true, routes) { routes })
        check(finalRoutesReady("tun0", null, true, routes) { routes })
    }

    private var clockMs = 0L

    @Test
    fun resolvesEveryQueryWithBoundedConcurrency() {
        val transport = FakeTransport { reply(it) }
        val queries = List(200) { DnsQuery("host$it.example", DnsRecordType.A) }

        val result = resolver(transport).resolve(queries)

        assertNull(result.failure)
        assertEquals(queries.toSet(), result.answers.keys)
        assertTrue("in flight: ${transport.maxInFlight}", transport.maxInFlight in 2..48)
        assertEquals(0, transport.retries)
    }

    /** 丢一个包不应该让整批等上系统自己的 5 秒重发。 */
    @Test
    fun lostPacketIsResentBypassingTheSystemCache() {
        val transport = FakeTransport { if (it.attempt == 1) null else reply(it) }

        val result = resolver(transport).resolve(listOf(DnsQuery("lossy.example", DnsRecordType.A)))

        assertNull(result.failure)
        assertEquals(1, result.answers.size)
        assertEquals(1, transport.retries)
    }

    @Test
    fun temporaryServerFailureIsRetriedBeforeGivingUp() {
        val transport = FakeTransport { reply(it, rcode = if (it.attempt < 3) 2 else 0) }

        val result = resolver(transport).resolve(listOf(DnsQuery("flaky.example", DnsRecordType.A)))

        assertNull(result.failure)
        assertEquals(2, transport.retries)
    }

    /** 一个域名彻底失败时，其他域名已经拿到的答案要保留，失败原因要能看出是谁。 */
    @Test
    fun permanentFailureKeepsOtherAnswersAndNamesTheHost() {
        val transport = FakeTransport { if (it.host == "dead.example") null else reply(it) }
        val alive = DnsQuery("alive.example", DnsRecordType.A)

        val result = resolver(transport).resolve(listOf(DnsQuery("dead.example", DnsRecordType.A), alive))

        assertEquals(setOf(alive), result.answers.keys)
        assertNotNull(result.failure)
        assertTrue(result.failure!!.message!!.contains("dead.example"))
    }

    @Test
    fun firstConnectionStopsQueuedQueriesAfterAnExhaustedFailure() {
        val transport = FakeTransport { null }
        val queries = List(154) { DnsQuery("host$it.example", DnsRecordType.A) }

        val result = resolver(transport).resolve(queries, failFast = true)

        assertNotNull(result.failure)
        assertTrue(result.answers.isEmpty())
        assertTrue(transport.sent <= 48 * 3)
        assertEquals(transport.sent, transport.cancelled)
    }

    @Test
    fun refreshStillResolvesQueuedHostsAfterAnExhaustedFailure() {
        val transport = FakeTransport { if (it.host == "last.example") reply(it) else null }
        val last = DnsQuery("last.example", DnsRecordType.A)
        val queries = List(48) { DnsQuery("host$it.example", DnsRecordType.A) } + last

        val result = resolver(transport).resolve(queries)

        assertNotNull(result.failure)
        assertEquals(setOf(last), result.answers.keys)
        assertEquals(transport.sent, transport.cancelled)
    }

    @Test
    fun nameErrorIsAnAnswerNotAFailure() {
        val transport = FakeTransport { reply(it, rcode = 3) }

        val result = resolver(transport).resolve(listOf(DnsQuery("missing.example", DnsRecordType.A)))

        assertNull(result.failure)
        assertTrue(result.answers.values.single().records.isEmpty())
    }

    @Test
    fun outstandingAttemptsAreCancelledOnceAnswered() {
        val transport = FakeTransport { if (it.attempt == 1) null else reply(it) }
        resolver(transport).resolve(listOf(DnsQuery("lossy.example", DnsRecordType.A)))
        assertEquals(transport.sent, transport.cancelled)
    }

    // 队列空了就说明本轮都没回音：把时钟拨到下一个补发时刻，测试不用真的等。
    private fun resolver(transport: FakeTransport) = VpnDnsRuleResolver(transport) {
        clockMs.also { clockMs += 2_000L }
    }

    private class Request(val host: String, val attempt: Int, val packet: ByteArray)

    private fun reply(request: Request, rcode: Int = 0): RawDnsAnswer {
        val header = request.packet.copyOf().apply {
            this[2] = 0x81.toByte()
            this[3] = (0x80 or rcode).toByte()
            this[7] = if (rcode == 0) 1 else 0
        }
        val record = byteArrayOf(0xc0.toByte(), 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 8, 8, 8, 8)
        return RawDnsAnswer(if (rcode == 0) header + record else header, rcode)
    }

    private class FakeTransport(private val answer: (Request) -> RawDnsAnswer?) : DnsTransport {
        private val attempts = HashMap<String, Int>()
        private val open = HashSet<Int>()
        var sent = 0
        var cancelled = 0
        var retries = 0
        var maxInFlight = 0

        override fun send(
            packet: ByteArray,
            retry: Boolean,
            executor: Executor,
            onResult: (Result<RawDnsAnswer>) -> Unit,
        ): () -> Unit {
            val host = hostOf(packet)
            val attempt = attempts.merge(host, 1, Int::plus)!!
            if (retry) retries++
            val token = sent++
            open += token
            maxInFlight = maxOf(maxInFlight, open.size)
            answer(Request(host, attempt, packet))?.let { reply -> executor.execute { onResult(Result.success(reply)) } }
            return {
                if (open.remove(token)) cancelled++
            }
        }

        private fun hostOf(packet: ByteArray): String {
            var offset = 12
            val labels = mutableListOf<String>()
            while (packet[offset].toInt() != 0) {
                val length = packet[offset].toInt()
                labels += String(packet, offset + 1, length, Charsets.US_ASCII)
                offset += length + 1
            }
            return labels.joinToString(".")
        }
    }
}
