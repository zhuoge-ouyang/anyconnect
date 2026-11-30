package com.msitools.anyconnectmobile.service

import com.msitools.anyconnectmobile.core.ConnectionMode

/** 多久重查一次、最多留多少个地址，取决于“漏掉一个新地址”和“重装一次路由表”哪个更伤。 */
internal enum class DnsRefreshPace(val minimumIntervalMs: Long, val routeLimit: Int) {
    /** 国内直连：漏掉一个新地址，对应的国外网站就打不开，要跟得紧。真机实测能装下 1025 条路由。 */
    PROMPT(minimumIntervalMs = 30_000L, routeLimit = 800),

    /** VPN 优先：漏掉只是让国内网站绕一段路，放宽后省下大量解析和唤醒。 */
    RELAXED(minimumIntervalMs = 300_000L, routeLimit = 800),

    /** Android 12 及以下的 VPN 优先要算补集，一个直连地址变成二十多条路由，重装一次要好几秒。 */
    RARE(minimumIntervalMs = 1_800_000L, routeLimit = 200),
    ;

    companion object {
        fun of(mode: ConnectionMode, sdkInt: Int): DnsRefreshPace = when {
            mode == ConnectionMode.DOMESTIC_DIRECT -> PROMPT
            sdkInt >= 33 -> RELAXED
            else -> RARE
        }
    }
}

internal object DnsRefreshPolicy {
    /**
     * 系统按 TTL 缓存解析结果，各应用用的就是这份缓存。缓存一过期就重查，拿到的正是应用接下来会用的地址；
     * 提前查只会拿到同一份旧缓存，真正的新地址反而要再等一轮才知道。
     */
    fun delayMillis(ttlSeconds: Long, pace: DnsRefreshPace): Long =
        (ttlSeconds.coerceAtLeast(0L) * 1000L + CACHE_EXPIRY_MARGIN_MS)
            .coerceIn(pace.minimumIntervalMs, MAXIMUM_REFRESH_MS)

    /** CDN 的地址会轮换，刚消失的过一会儿又回来；多留一阵，免得路由表反复重装。 */
    fun expirationMillis(nowMillis: Long, ttlSeconds: Long): Long =
        nowMillis + ttlSeconds.coerceAtLeast(RETENTION_SECONDS) * 1000L

    private const val CACHE_EXPIRY_MARGIN_MS = 1_000L
    private const val MAXIMUM_REFRESH_MS = 1_800_000L
    private const val RETENTION_SECONDS = 3_600L
}
