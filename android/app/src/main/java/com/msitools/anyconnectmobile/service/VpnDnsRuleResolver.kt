package com.msitools.anyconnectmobile.service

import android.net.DnsResolver
import android.net.Network
import android.os.CancellationSignal
import java.util.concurrent.Executor
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit

internal data class DnsQuery(
    val host: String,
    val type: DnsRecordType,
)

internal class DnsRuleRefreshException(
    message: String,
    cause: Throwable? = null,
) : IllegalStateException(message, cause)

/** 一批查询的结果：已拿到的答案，以及第一个彻底失败的查询。 */
internal class DnsBatchResult(
    val answers: Map<DnsQuery, DnsWireResponse>,
    val failure: DnsRuleRefreshException?,
)

internal fun interface DnsTransport {
    /**
     * 发出一个查询，结果在 [executor] 上回调。
     * @return 放弃这次查询。
     */
    fun send(
        packet: ByteArray,
        retry: Boolean,
        executor: Executor,
        onResult: (Result<RawDnsAnswer>) -> Unit,
    ): () -> Unit
}

internal class RawDnsAnswer(val packet: ByteArray, val responseCode: Int)

internal class AndroidDnsTransport(private val network: Network) : DnsTransport {
    private val resolver = DnsResolver.getInstance()

    override fun send(
        packet: ByteArray,
        retry: Boolean,
        executor: Executor,
        onResult: (Result<RawDnsAnswer>) -> Unit,
    ): () -> Unit {
        val cancellation = CancellationSignal()
        // 重发必须绕开系统缓存，否则会排在上一次丢了包的同名查询后面一起等。
        val flags = if (retry) DnsResolver.FLAG_NO_CACHE_LOOKUP else DnsResolver.FLAG_EMPTY
        resolver.rawQuery(network, packet, flags, executor, cancellation, object : DnsResolver.Callback<ByteArray> {
            override fun onAnswer(answer: ByteArray, rcode: Int) = onResult(Result.success(RawDnsAnswer(answer, rcode)))
            override fun onError(error: DnsResolver.DnsException) = onResult(Result.failure(error))
        })
        return cancellation::cancel
    }
}

/**
 * 在调用线程里并发解析一批域名，不开线程池；回调都排进同一个队列，由调用线程依次处理。
 *
 * 系统解析器丢一个包要等 5 秒才重发，一批上百个查询几乎总会碰上。这里 1.5 秒没回音就补发一次，
 * 先到的答案为准；单条查询的总时限仍是 8 秒。
 */
internal class VpnDnsRuleResolver(
    private val transport: DnsTransport,
    private val nowMs: () -> Long = { System.nanoTime() / 1_000_000L },
) {
    private class Exchange(val query: DnsQuery, val id: Int, val packet: ByteArray) {
        var attempts = 0
        var deadlineMs = 0L
        var lastError: Throwable? = null
        val cancels = ArrayList<() -> Unit>(ATTEMPT_WAITS_MS.size)
    }

    private val events = LinkedBlockingQueue<Runnable>()
    private val active = LinkedHashSet<Exchange>()
    private val answers = LinkedHashMap<DnsQuery, DnsWireResponse>()
    private var failure: DnsRuleRefreshException? = null
    private var nextId = (System.nanoTime() and 0xffff).toInt()

    @Throws(InterruptedException::class)
    fun resolve(queries: Collection<DnsQuery>, failFast: Boolean = false): DnsBatchResult {
        val waiting = ArrayDeque(queries)
        try {
            while (waiting.isNotEmpty() || active.isNotEmpty()) {
                while (active.size < MAX_IN_FLIGHT && waiting.isNotEmpty()) begin(waiting.removeFirst())
                val deadlineMs = active.minOf { it.deadlineMs }
                val event = events.poll((deadlineMs - nowMs()).coerceAtLeast(0L), TimeUnit.MILLISECONDS)
                if (event != null) event.run() else expire(nowMs())
                // 首次连接要求全量成功。刷新则继续处理排队的域名，保留成功的部分。
                if (failFast && failure != null) break
            }
        } finally {
            active.forEach { it.cancelAll() }
            active.clear()
        }
        return DnsBatchResult(answers, failure)
    }

    private fun begin(query: DnsQuery) {
        val id = nextId++ and 0xffff
        val exchange = Exchange(query, id, DnsPacketCodec.buildQuery(id, query.host, query.type))
        active += exchange
        send(exchange)
    }

    private fun send(exchange: Exchange) {
        exchange.deadlineMs = nowMs() + ATTEMPT_WAITS_MS[exchange.attempts]
        val retry = exchange.attempts++ > 0
        exchange.cancels += transport.send(exchange.packet, retry, events::put) { result -> accept(exchange, result) }
    }

    private fun accept(exchange: Exchange, result: Result<RawDnsAnswer>) {
        if (exchange !in active) return
        result.mapCatching { parse(exchange, it) }
            .onSuccess { response ->
                answers[exchange.query] = response
                finish(exchange)
            }
            // 出错的这次先记下，等到点再补发；全部机会用完才算失败。
            .onFailure { exchange.lastError = it }
    }

    private fun parse(exchange: Exchange, answer: RawDnsAnswer): DnsWireResponse {
        val response = DnsPacketCodec.parseResponse(answer.packet, exchange.id, exchange.query.type)
        check(!response.truncated) { "truncated response" }
        check(response.responseCode == answer.responseCode) {
            "rcode ${answer.responseCode} did not match packet rcode ${response.responseCode}"
        }
        check(response.responseCode == RCODE_SUCCESS || response.responseCode == RCODE_NAME_ERROR) {
            "rcode ${response.responseCode}"
        }
        return response
    }

    private fun expire(now: Long) {
        for (exchange in active.filter { it.deadlineMs <= now }) {
            if (exchange.attempts < ATTEMPT_WAITS_MS.size) {
                send(exchange)
                continue
            }
            if (failure == null) {
                failure = DnsRuleRefreshException(
                    "VPN DNS query failed for ${exchange.query.host} ${exchange.query.type.name}: " +
                        (exchange.lastError?.message ?: "no answer"),
                    exchange.lastError,
                )
            }
            finish(exchange)
        }
    }

    private fun finish(exchange: Exchange) {
        active -= exchange
        exchange.cancelAll()
    }

    private fun Exchange.cancelAll() = cancels.forEach { it() }

    private companion object {
        const val MAX_IN_FLIGHT = 48
        const val RCODE_SUCCESS = 0
        const val RCODE_NAME_ERROR = 3
        val ATTEMPT_WAITS_MS = longArrayOf(1_500L, 2_500L, 4_000L)
    }
}
