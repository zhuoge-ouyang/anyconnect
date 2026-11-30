package com.msitools.anyconnectmobile.service

import com.msitools.anyconnectmobile.core.IpCidr

/**
 * 域名规则与路由之间的台账：哪些域名到点该重查，哪些地址现在应该在路由表里。
 * 每个域名按自己的 TTL 排队，不会因为某一个域名有效期很短就把全部域名一起重查。
 * 只算账，不碰网络；只在刷新线程里使用。
 */
internal class DnsRouteTable(
    queries: Collection<DnsQuery>,
    private val pace: DnsRefreshPace,
) {
    private val dueAt = queries.associateWithTo(LinkedHashMap()) { 0L }
    private val current = HashMap<DnsQuery, Set<IpCidr>>()
    private val expiresAt = HashMap<IpCidr, Long>()

    fun due(nowMs: Long): List<DnsQuery> = dueAt.filterValues { it <= nowMs }.keys.toList()

    fun record(nowMs: Long, answers: Map<DnsQuery, DnsWireResponse>) {
        for ((query, response) in answers) {
            val routes = LinkedHashSet<IpCidr>()
            for (record in response.records) {
                val route = IpCidr.from(record.address)
                routes += route
                val keepUntil = DnsRefreshPolicy.expirationMillis(nowMs, record.ttlSeconds)
                expiresAt[route] = maxOf(expiresAt[route] ?: 0L, keepUntil)
            }
            current[query] = routes
            dueAt[query] = nowMs + DnsRefreshPolicy.delayMillis(response.minimumTtlSeconds, pace)
        }
        val inUse = current.values.flatMapTo(HashSet()) { it }
        expiresAt.entries.removeAll { (route, expiry) -> expiry <= nowMs && route !in inUse }
        dropOldestRetained(inUse)
    }

    /** 当前解析到的地址，加上还在保留期内、最近出现过的地址。 */
    fun routes(): Set<IpCidr> = expiresAt.keys.toSet()

    fun delayUntilNextRefresh(nowMs: Long): Long {
        val next = dueAt.values.minOrNull() ?: return Long.MAX_VALUE
        // 两轮之间至少隔一个最小间隔：到期时间参差不齐，凑成一批能少唤醒很多次。
        return (next - nowMs).coerceAtLeast(pace.minimumIntervalMs)
    }

    /** 正在用的地址一个都不丢；超出上限时只淘汰最久没出现的旧地址。 */
    private fun dropOldestRetained(inUse: Set<IpCidr>) {
        val retained = expiresAt.keys.filterNot { it in inUse }.sortedBy { expiresAt.getValue(it) }
        val excess = inUse.size + retained.size - pace.routeLimit
        retained.take(excess.coerceIn(0, retained.size)).forEach(expiresAt::remove)
    }
}
