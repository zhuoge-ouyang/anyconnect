package com.msitools.anyconnectmobile.service

/**
 * 把引擎的累计字节数换算成每秒速率。
 * 第一次采样、以及隔了很久才来的采样（界面刚回到前台）只当基准，否则会把一大段时间摊成一个假速率。
 */
internal class TrafficMeter {
    private var lastAtMs = 0L
    private var lastRxBytes = 0L
    private var lastTxBytes = 0L

    /** @return 下载和上传的每秒字节数；这次只能当基准时返回 null。 */
    fun sample(nowMs: Long, rxBytes: Long, txBytes: Long): Pair<Long, Long>? {
        val elapsedMs = nowMs - lastAtMs
        val rates = if (lastAtMs > 0L && elapsedMs in 1..MAX_GAP_MS) {
            // 重新认证后引擎从零计数，差值会变负。
            rate(rxBytes - lastRxBytes, elapsedMs) to rate(txBytes - lastTxBytes, elapsedMs)
        } else {
            null
        }
        lastAtMs = nowMs
        lastRxBytes = rxBytes
        lastTxBytes = txBytes
        return rates
    }

    private fun rate(bytes: Long, elapsedMs: Long): Long = bytes.coerceAtLeast(0L) * 1000L / elapsedMs

    private companion object {
        const val MAX_GAP_MS = 5_000L
    }
}
