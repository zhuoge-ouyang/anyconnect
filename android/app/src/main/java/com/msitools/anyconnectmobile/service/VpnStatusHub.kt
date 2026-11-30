package com.msitools.anyconnectmobile.service

import android.os.Handler
import android.os.Looper
import com.msitools.anyconnectmobile.core.ConnectionMode
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

enum class VpnState { CONNECTING, CONNECTED, STATS, DISCONNECTED, FAILED }

data class VpnStatusUpdate(
    val state: VpnState,
    val message: String,
    val nodeName: String,
    val mode: ConnectionMode,
    val rxBps: Long = 0L,
    val txBps: Long = 0L,
)

/**
 * 服务和界面在同一个进程，状态只走这一条通道。
 * 界面回到前台时读 [latest] 就能恢复显示，不需要广播，也不需要轮询磁盘。
 */
object VpnStatusHub {
    private val mainHandler = Handler(Looper.getMainLooper())
    private val lock = ReentrantLock()
    private val listenerAdded = lock.newCondition()
    private val listeners = LinkedHashSet<(VpnStatusUpdate) -> Unit>()

    /** 最近一次连接状态（不含每秒的流量统计）；本进程里还没连接过时为 null。 */
    @Volatile
    var latest: VpnStatusUpdate? = null
        private set

    fun addListener(listener: (VpnStatusUpdate) -> Unit) = lock.withLock {
        listeners += listener
        listenerAdded.signalAll()
    }

    fun removeListener(listener: (VpnStatusUpdate) -> Unit) {
        lock.withLock { listeners -= listener }
    }

    fun publish(update: VpnStatusUpdate) {
        if (update.state != VpnState.STATS) latest = update
        mainHandler.post { lock.withLock { listeners.toList() }.forEach { it(update) } }
    }

    /** 没有界面在看时一直等，后台就不必每秒唤醒一次去统计流量。 */
    @Throws(InterruptedException::class)
    fun awaitListener() = lock.withLock {
        while (listeners.isEmpty()) listenerAdded.await()
    }
}
