package com.msitools.anyconnectmobile.service

import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.VpnService
import android.os.SystemClock
import com.msitools.anyconnectmobile.R
import com.msitools.anyconnectmobile.core.BuiltInWhitelist
import com.msitools.anyconnectmobile.core.ClientPreferences
import com.msitools.anyconnectmobile.core.ClientSettings
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.VpnExitAction
import com.msitools.anyconnectmobile.core.VpnRecoveryPolicy
import com.msitools.anyconnectmobile.core.VpnSite
import com.msitools.anyconnectmobile.core.VpnSiteCatalog
import java.net.InetAddress
import java.util.concurrent.CountDownLatch
import kotlin.concurrent.thread

class AnyConnectVpnService : VpnService() {
    /** 一次连接的参数和运行状态。换线路就换一个对象，旧对象晚到的消息一律作废。 */
    private class Session(
        val startId: Int,
        val server: String,
        val nodeName: String,
        val username: String,
        val password: String,
        val mode: ConnectionMode,
        val rules: String,
    ) {
        val displayName = nodeName.ifBlank { server }
        val traffic = TrafficMeter()
        lateinit var worker: Thread

        @Volatile
        var engine: MinimalVpnEngine? = null

        @Volatile
        var hasConnected = false

        @Volatile
        var reauthenticationAttempted = false
    }

    /** 保护 [session]，也保证“判断是不是当前连接”和“发状态”是一个动作。 */
    private val lock = Any()
    private var session: Session? = null

    @Volatile
    private var lastStartId = 0

    override fun onCreate() {
        super.onCreate()
        ConnectionNotifier.ensureChannel(this)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        lastStartId = startId
        when (intent?.action) {
            ACTION_CONNECT -> startSession(sessionFrom(intent, startId))
            ACTION_DISCONNECT -> endSession(getString(R.string.status_disconnected))
            // null：进程被系统回收后按 START_STICKY 拉起；SERVICE_INTERFACE：系统“始终开启 VPN”拉起。
            null, SERVICE_INTERFACE -> restoreLastConnection(startId)
        }
        return START_STICKY
    }

    /** 用户在系统里关掉 VPN，或别的 VPN 应用接管；可能不在主线程。 */
    override fun onRevoke() {
        endSession("VPN 已被系统断开。")
    }

    override fun onDestroy() {
        endSession("VPN 服务已停止。", onlyIfActive = true)
        super.onDestroy()
    }

    private fun startSession(next: Session) {
        synchronized(lock) {
            // 系统只给几秒时间亮出前台通知，必须先做。
            startForeground(
                ConnectionNotifier.NOTIFICATION_ID,
                ConnectionNotifier.build(this, getString(R.string.notification_connecting)),
            )
            retireSession()
            val previous = retiredWorker
            // 旧连接的收尾放到新线程里等，主线程不停顿。
            next.worker = thread(start = false, name = "anyconnect-mobile-engine") {
                try {
                    previous?.join(PREVIOUS_WORKER_TIMEOUT_MS)
                    keepConnected(next)
                } catch (_: InterruptedException) {
                    // 断开或换线路会打断等待，属于正常结束。
                }
            }
            session = next
        }
        publish(next, VpnState.CONNECTING, "正在认证：${next.displayName}")
        next.worker.start()
    }

    private fun keepConnected(session: Session) {
        while (isCurrent(session)) {
            val engine = MinimalVpnEngine(this)
            session.engine = engine
            // 取消如果发生在上一行之前，就没有引擎可以通知，这里补查一次。
            if (!isCurrent(session)) return
            val failure = runCatching {
                awaitPreviousVpnRelease()
                engine.connect(
                    server = session.server,
                    username = session.username,
                    password = session.password,
                    routingConfig = RoutingConfig(session.mode, session.rules),
                    listener = object : VpnEngineListener {
                        override fun onTunInstalled(addresses: Set<InetAddress>) {
                            tunAddresses = addresses
                        }

                        override fun onConnected() {
                            session.hasConnected = true
                            session.reauthenticationAttempted = false
                            publish(session, VpnState.CONNECTED, "已连接：${session.displayName}")
                        }

                        override fun onStats(stats: VpnTrafficStats) = publishStats(session, stats)
                    },
                )
            }.exceptionOrNull() ?: return

            when (
                VpnRecoveryPolicy.decide(
                    generationActive = isCurrent(session),
                    hasConnected = session.hasConnected,
                    reauthenticationAttempted = session.reauthenticationAttempted,
                    recoverable = failure !is DnsRuleRefreshException,
                )
            ) {
                VpnExitAction.STOP -> return
                VpnExitAction.FAIL -> {
                    failSession(session, failure)
                    return
                }
                VpnExitAction.REAUTHENTICATE -> {
                    session.reauthenticationAttempted = true
                    android.util.Log.w(TAG, "Established VPN tunnel ended; reauthenticating the same node", failure)
                    publish(session, VpnState.CONNECTING, "网络中断，正在重新认证：${session.displayName}")
                    Thread.sleep(REAUTHENTICATE_DELAY_MS)
                    awaitUnderlyingNetwork()
                }
            }
        }
    }

    /** 等系统通知有可用网络；长时间没网时一直挂起，不轮询。 */
    private fun awaitUnderlyingNetwork() {
        val available = CountDownLatch(1)
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) = available.countDown()
        }
        val connectivity = getSystemService(ConnectivityManager::class.java)
        connectivity.registerNetworkCallback(
            NetworkRequest.Builder()
                .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
                .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                .build(),
            callback,
        )
        try {
            available.await()
        } finally {
            connectivity.unregisterNetworkCallback(callback)
        }
    }

    /** 服务器常给同一个账号分配同一个地址，旧接口没撤干净就建新的，会把新旧网络认混。 */
    private fun awaitPreviousVpnRelease() {
        val addresses = tunAddresses
        if (addresses.isEmpty()) return
        val connectivity = getSystemService(ConnectivityManager::class.java)
        val deadlineMs = SystemClock.elapsedRealtime() + VPN_RELEASE_TIMEOUT_MS
        while (connectivity.vpnNetworkOf(addresses) != null) {
            check(SystemClock.elapsedRealtime() < deadlineMs) { "旧 VPN 接口未能及时释放" }
            Thread.sleep(VPN_RELEASE_POLL_MS)
        }
        tunAddresses = emptySet()
    }

    private fun restoreLastConnection(startId: Int) {
        if (synchronized(lock) { session != null }) return
        val settings = ClientPreferences(this).load()
        val site = VpnSiteCatalog.findPreferred(settings.siteName)
            ?: settings.siteServer.takeIf { it.isNotBlank() }?.let { VpnSite(settings.siteName, it) }
        if (site == null || settings.username.isBlank() || settings.password.isEmpty()) {
            // 没有可用账号就不要空挂着服务。
            stopSelf(startId)
            return
        }
        startSession(sessionFrom(connectIntent(this, site, settings.mode, settings), startId))
    }

    private fun sessionFrom(intent: Intent, startId: Int) = Session(
        startId = startId,
        server = intent.getStringExtra(EXTRA_SERVER).orEmpty(),
        nodeName = intent.getStringExtra(EXTRA_SITE_NAME).orEmpty(),
        username = intent.getStringExtra(EXTRA_USERNAME).orEmpty(),
        password = intent.getStringExtra(EXTRA_PASSWORD).orEmpty(),
        mode = ConnectionMode.fromStored(intent.getStringExtra(EXTRA_MODE)),
        rules = intent.getStringExtra(EXTRA_RULES).orEmpty(),
    )

    private fun isCurrent(candidate: Session): Boolean = synchronized(lock) { session === candidate }

    /** 让当前连接退场，只发信号不等待；调用者持有 [lock]。 */
    private fun retireSession() {
        val ended = session ?: return
        session = null
        retiredWorker = ended.worker
        ended.engine?.cancel()
        ended.worker.interrupt()
    }

    private fun endSession(message: String, onlyIfActive: Boolean = false) {
        synchronized(lock) {
            val ended = session
            if (ended == null && onlyIfActive) return
            retireSession()
            announce(
                VpnStatusUpdate(
                    state = VpnState.DISCONNECTED,
                    message = message,
                    nodeName = ended?.nodeName.orEmpty(),
                    mode = ended?.mode ?: VpnStatusHub.latest?.mode ?: ConnectionMode.DOMESTIC_DIRECT,
                ),
            )
            stopForeground(STOP_FOREGROUND_REMOVE)
            stopSelf(lastStartId)
        }
    }

    private fun failSession(failed: Session, failure: Throwable) {
        synchronized(lock) {
            if (session !== failed) return
            android.util.Log.e(TAG, "VPN connection failed", failure)
            publish(failed, VpnState.FAILED, "连接失败：${failure.message.orEmpty()}")
            session = null
            stopForeground(STOP_FOREGROUND_REMOVE)
            // 带编号停止：如果用户已经又点了连接，这次停止自动作废，不会误伤新连接。
            stopSelf(failed.startId)
        }
    }

    /** 只有当前连接能发状态；被取消或换掉的连接晚到的消息不会盖住新状态。 */
    private fun publish(from: Session, state: VpnState, message: String) {
        synchronized(lock) {
            if (session !== from) return
            announce(VpnStatusUpdate(state, message, from.nodeName, from.mode))
            ConnectionNotifier.update(this, message)
        }
    }

    private fun announce(update: VpnStatusUpdate) {
        android.util.Log.i(
            TAG,
            "Publishing VPN status: state=${update.state.name.lowercase()}, " +
                "node=${update.nodeName}, mode=${update.mode.label}",
        )
        ClientPreferences(this).saveLastMessage(update.message)
        VpnStatusHub.publish(update)
    }

    private fun publishStats(from: Session, stats: VpnTrafficStats) {
        val (rxBps, txBps) = from.traffic.sample(SystemClock.elapsedRealtime(), stats.rxBytes, stats.txBytes) ?: return
        if (!isCurrent(from)) return
        VpnStatusHub.publish(
            VpnStatusUpdate(VpnState.STATS, "已连接：${from.displayName}", from.nodeName, from.mode, rxBps, txBps),
        )
    }

    companion object {
        // 服务对象会被重建，上一次连接的收尾要跨对象跟踪。
        @Volatile
        private var retiredWorker: Thread? = null

        @Volatile
        private var tunAddresses: Set<InetAddress> = emptySet()

        private const val ACTION_CONNECT = "com.msitools.anyconnectmobile.CONNECT"
        private const val ACTION_DISCONNECT = "com.msitools.anyconnectmobile.DISCONNECT"
        private const val EXTRA_SERVER = "server"
        private const val EXTRA_SITE_NAME = "siteName"
        private const val EXTRA_USERNAME = "username"
        private const val EXTRA_PASSWORD = "password"
        private const val EXTRA_MODE = "mode"
        private const val EXTRA_RULES = "rules"
        private const val PREVIOUS_WORKER_TIMEOUT_MS = 10_000L
        private const val VPN_RELEASE_TIMEOUT_MS = 10_000L
        private const val VPN_RELEASE_POLL_MS = 50L
        private const val REAUTHENTICATE_DELAY_MS = 1_000L
        private const val TAG = "AnyConnectVpnService"

        fun connectIntent(context: Context, site: VpnSite, mode: ConnectionMode, settings: ClientSettings): Intent =
            Intent(context, AnyConnectVpnService::class.java)
                .setAction(ACTION_CONNECT)
                .putExtra(EXTRA_SERVER, site.server)
                .putExtra(EXTRA_SITE_NAME, site.name)
                .putExtra(EXTRA_USERNAME, settings.username)
                .putExtra(EXTRA_PASSWORD, settings.password)
                .putExtra(EXTRA_MODE, mode.name)
                .putExtra(
                    EXTRA_RULES,
                    BuiltInWhitelist.effectiveRules(mode, settings.customRules[mode].orEmpty()).joinToString("\n"),
                )

        fun disconnectIntent(context: Context): Intent =
            Intent(context, AnyConnectVpnService::class.java).setAction(ACTION_DISCONNECT)
    }
}
