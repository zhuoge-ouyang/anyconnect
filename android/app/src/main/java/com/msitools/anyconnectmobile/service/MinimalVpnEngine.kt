package com.msitools.anyconnectmobile.service

import android.net.ConnectivityManager
import android.net.IpPrefix
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.RouteInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import android.os.SystemClock
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.IpCidr
import com.msitools.anyconnectmobile.core.IpFamily
import com.msitools.anyconnectmobile.core.RouteRuleParser
import com.msitools.anyconnectmobile.core.VpnRoutePlan
import com.msitools.anyconnectmobile.core.VpnRoutePlanner
import java.io.Closeable
import java.net.Inet4Address
import java.net.InetAddress
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CountDownLatch
import java.util.concurrent.ExecutionException
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException
import java.util.concurrent.atomic.AtomicReference
import kotlin.concurrent.thread
import org.infradead.libopenconnect.LibOpenConnect

data class RoutingConfig(
    val mode: ConnectionMode,
    val rawRules: String,
)

data class VpnTrafficStats(
    val rxBytes: Long,
    val txBytes: Long,
)

/** 引擎对外的通知；在引擎的主循环线程或刷新线程上回调。 */
interface VpnEngineListener {
    /** 隧道接口已建立，参数是它的地址。 */
    fun onTunInstalled(addresses: Set<InetAddress>)
    fun onConnected()
    fun onStats(stats: VpnTrafficStats)
}

/** 一次连接用一个实例；[connect] 占住调用线程直到隧道结束。 */
class MinimalVpnEngine(
    private val service: VpnService,
) {
    @Volatile
    private var cancelled = false

    @Volatile
    private var activeClient: AndroidOpenConnectClient? = null

    fun connect(
        server: String,
        username: String,
        password: String,
        routingConfig: RoutingConfig,
        listener: VpnEngineListener,
    ) {
        require(server.startsWith("https://")) { "server must be https" }
        require(username.isNotBlank()) { "username is blank" }
        require(password.isNotEmpty()) { "password is empty" }
        OpenConnectInfo.load()
        val client = AndroidOpenConnectClient(service, username, password, routingConfig, listener)
        activeClient = client
        var statsTicker: Thread? = null
        try {
            // 取消可能发生在 client 登记之前，那时没有对象可以通知。
            if (cancelled) return
            client.setProtocol("anyconnect")
            client.setReportedOS("win")
            client.setVersionString("2.2.0133")
            client.setSystemTrust(true)
            client.setLogLevel(LibOpenConnect.PRG_INFO)
            check(client.parseURL(server) == 0) { "OpenConnect rejected server URL" }
            val cookieResult = client.obtainCookie()
            if (cookieResult != 0) throw client.explain("OpenConnect authentication failed: $cookieResult")
            if (client.makeCSTPConnection() != 0) throw client.explain("OpenConnect CSTP connection failed")
            check(client.setupDTLS(60) == 0) { "OpenConnect DTLS setup failed" }
            statsTicker = thread(name = "anyconnect-mobile-stats") { client.reportStatsWhileObserved() }
            val mainloopResult = client.mainloop(
                NATIVE_RECONNECT_TIMEOUT_SECONDS,
                LibOpenConnect.RECONNECT_INTERVAL_MIN,
            )
            client.failure?.let { throw it }
            if (!client.isCanceled) throw client.explain("VPN tunnel ended unexpectedly: $mainloopResult")
        } finally {
            activeClient = null
            statsTicker?.interrupt()
            // 断开时本线程已经被打断，收尾里不能有任何会被打断的等待，否则隧道接口关不掉。
            client.close()
        }
    }

    /** 可从任意线程调用，立即返回；收尾在 [connect] 所在线程完成。 */
    fun cancel() {
        cancelled = true
        activeClient?.stop()
    }

    private companion object {
        const val NATIVE_RECONNECT_TIMEOUT_SECONDS = 30
    }
}

private data class TunAddress(
    val address: InetAddress,
    val prefixLength: Int,
)

private data class TunConfiguration(
    val addresses: List<TunAddress>,
    val dnsServers: List<InetAddress>,
    val mtu: Int,
) {
    val families: Set<IpFamily> = addresses.mapTo(linkedSetOf()) { IpFamily.from(it.address) }
    val localAddresses: Set<InetAddress> = addresses.mapTo(linkedSetOf()) { it.address }
    val reachableDns = dnsServers.filter { IpFamily.from(it) in families }.also {
        check(it.isNotEmpty()) { "VPN did not provide a DNS server reachable through its address families" }
    }
    val tunnelRoutes: List<IpCidr> =
        dnsServers.map(IpCidr::from) + addresses.map { IpCidr.from(it.address, it.prefixLength) }
}

private data class RouteRuleSet(
    val staticRoutes: List<IpCidr>,
    val hostNames: List<String>,
)

private class TunSwitch(val routes: Set<IpCidr>) {
    val done = CompletableFuture<VpnRoutePlan>()
}

private class AndroidOpenConnectClient(
    private val service: VpnService,
    private val username: String,
    private val password: String,
    private val routingConfig: RoutingConfig,
    private val listener: VpnEngineListener,
) : LibOpenConnect("AnyConnect Mobile/0.1"), Closeable {
    private var tun: ParcelFileDescriptor? = null
    private val retiredTun = AtomicReference<ParcelFileDescriptor?>()
    private var tunConfiguration: TunConfiguration? = null
    private var selectedAuthgroup: String? = null
    private var routeRefreshThread: Thread? = null
    private val pendingSwitch = AtomicReference<TunSwitch?>()
    private val finalRoutesSettled = CountDownLatch(1)

    @Volatile
    private var installedRoutes: Set<IpCidr>? = null

    @Volatile
    private var stopping = false

    /** 让隧道结束的原因；正常取消时为 null。 */
    @Volatile
    var failure: Throwable? = null
        private set

    private val serverIdentity = ServerIdentity()

    /** 最近一次握手没核对上时的原因；只在 connect() 所在线程读写。 */
    private var rejectedServer: ServerIdentityException? = null

    /** 保护原生对象的生死：统计、刷新和主线程都会叫它，释放之后就不能再碰。 */
    private val nativeLock = Any()
    private var nativeReleased = false

    /**
     * 引擎先用手机的系统证书核对，核对不过才来问。也可能只是它在这台手机上找不到系统证书，
     * 所以用系统自己的办法复核一遍；还是不过就返回非 0 断开，此时账号还没发出去。
     */
    override fun onValidatePeerCert(reason: String?): Int = try {
        // getHostname() 可能是实际连上的 IP，证书要对的是域名。
        serverIdentity.verify(dnsName, peerCertChain.orEmpty().toList())
        rejectedServer = null
        0
    } catch (failure: ServerIdentityException) {
        android.util.Log.e(TAG, "Server certificate rejected; engine said: $reason", failure)
        rejectedServer = failure
        1
    }

    /** 引擎自己核对通过时不会来问，重连成功后在这里清掉之前的拒绝记录。 */
    override fun onReconnected() {
        rejectedServer = null
    }

    /** 引擎只报一个数字；如果是服务器身份没核对上，换成能看懂的原因。 */
    fun explain(message: String): Exception = rejectedServer ?: IllegalStateException(message)

    override fun onProcessAuthForm(authForm: AuthForm): Int {
        logAuthForm(authForm)
        authForm.authgroupOpt?.let { authgroup ->
            if (selectedAuthgroup == null) {
                val selection = chooseAuthgroup(authForm)
                if (selection == null) {
                    android.util.Log.e(TAG, "Auth group is required but no selectable auth group was provided")
                    return OC_FORM_RESULT_ERR
                }
                authgroup.value = selection
                selectedAuthgroup = selection
                android.util.Log.i(TAG, "Selected auth group from server form")
                return OC_FORM_RESULT_NEWGROUP
            }
        }

        var usernameSet = false
        var passwordSet = false
        for (option in authForm.opts) {
            if ((option.flags and OC_FORM_OPT_IGNORE.toLong()) != 0L ||
                option.type == OC_FORM_OPT_HIDDEN
            ) {
                continue
            }
            when (option.type) {
                OC_FORM_OPT_TEXT -> {
                    option.value = username
                    usernameSet = true
                }
                OC_FORM_OPT_PASSWORD -> {
                    option.value = password
                    passwordSet = true
                }
                OC_FORM_OPT_SELECT -> {
                    if (option == authForm.authgroupOpt && selectedAuthgroup != null) {
                        option.value = selectedAuthgroup
                    } else {
                        android.util.Log.e(TAG, "Unsupported auth option: ${option.name}/${option.type}")
                        return OC_FORM_RESULT_ERR
                    }
                }
                else -> {
                    android.util.Log.e(TAG, "Unsupported auth option: ${option.name}/${option.type}")
                    return OC_FORM_RESULT_ERR
                }
            }
        }
        android.util.Log.i(
            TAG,
            "Auth form populated: username=$usernameSet, password=$passwordSet",
        )
        return OC_FORM_RESULT_OK
    }

    override fun onProgress(level: Int, msg: String?) {
        val message = msg.orEmpty().trimEnd()
        if (message.isEmpty()) return
        when (level) {
            PRG_ERR -> android.util.Log.e(TAG, message)
            PRG_DEBUG,
            PRG_TRACE -> android.util.Log.d(TAG, message)
            else -> android.util.Log.i(TAG, message)
        }
    }

    override fun onProtectSocket(fd: Int) {
        if (!service.protect(fd)) {
            android.util.Log.e(TAG, "VpnService.protect($fd) returned false")
        }
    }

    /** 在主循环线程上回调，是运行中唯一能安全更换 TUN 的时机，不需要暂停隧道再重连。 */
    override fun onStatsUpdate(stats: VPNStats) {
        pendingSwitch.getAndSet(null)?.let(::applyTunSwitch)
        listener.onStats(VpnTrafficStats(rxBytes = stats.rxBytes, txBytes = stats.txBytes))
    }

    override fun onSetupTun() {
        try {
            val configuration = readTunConfiguration()
            tunConfiguration = configuration
            val rules = parseRouteRules()
            if (rules.hostNames.isEmpty()) {
                val plan = installTun(configuration, rules.staticRoutes, "final static")
                awaitFinalRoutes(configuration, plan, null)
                markFinalRoutesInstalled(rules.staticRoutes.toSet())
            } else {
                installTun(configuration, emptyList(), "VPN DNS bootstrap")
                startRouteRefresh(configuration, rules)
            }
        } catch (cause: Throwable) {
            android.util.Log.e(TAG, "Android VPN interface setup failed", cause)
            fail(IllegalStateException("Android VPN interface setup failed: ${cause.message}", cause))
        }
    }

    /** 连上之后每秒向主循环要一次统计；没有界面在看时停在原地等。 */
    fun reportStatsWhileObserved() {
        try {
            finalRoutesSettled.await()
            while (installedRoutes != null && !stopping) {
                VpnStatusHub.awaitListener()
                wakeMainloop()
                Thread.sleep(STATS_INTERVAL_MS)
            }
        } catch (_: InterruptedException) {
            // 隧道结束时由 connect() 打断。
        }
    }

    /** 只发信号不等待，可以在主线程调用。 */
    fun stop() {
        stopping = true
        cancelNative()
        routeRefreshThread?.interrupt()
    }

    override fun close() {
        stopping = true
        routeRefreshThread?.interrupt()
        finalRoutesSettled.countDown()
        tun?.close()
        tun = null
        retiredTun.getAndSet(null)?.close()
        synchronized(nativeLock) {
            nativeReleased = true
            destroy()
        }
    }

    private fun wakeMainloop() = synchronized(nativeLock) {
        if (!nativeReleased) requestStats()
    }

    private fun cancelNative() = synchronized(nativeLock) {
        if (!nativeReleased) cancel()
    }

    private fun fail(cause: Throwable) {
        if (failure == null) failure = cause
        finalRoutesSettled.countDown()
        cancelNative()
    }

    private fun readTunConfiguration(): TunConfiguration {
        val info = getIPInfo()
        val addresses = buildList {
            if (!info.addr.isNullOrBlank() && !info.netmask.isNullOrBlank()) {
                add(
                    TunAddress(
                        InetAddress.getByName(info.addr),
                        ipv4PrefixLength(info.netmask),
                    ),
                )
            }
            if (!info.addr6.isNullOrBlank()) {
                add(
                    TunAddress(
                        InetAddress.getByName(info.addr6),
                        ipv6PrefixLength(info.netmask6),
                    ),
                )
            }
        }
        require(addresses.isNotEmpty()) { "VPN did not provide an IP address" }
        val dnsServers = info.DNS.mapNotNull { value ->
            value?.takeIf(String::isNotBlank)?.let(InetAddress::getByName)
        }.distinct()
        require(dnsServers.isNotEmpty()) { "VPN did not provide a DNS server" }
        return TunConfiguration(addresses, dnsServers, info.MTU)
    }

    private fun parseRouteRules(): RouteRuleSet {
        val (hosts, addresses) = RouteRuleParser.parse(routingConfig.rawRules).partition { it.isHost }
        return RouteRuleSet(
            staticRoutes = addresses.map { rule ->
                val address = InetAddress.getByName(rule.value)
                IpCidr.from(address, rule.prefixLength ?: IpFamily.from(address).bitCount)
            }.distinct(),
            hostNames = hosts.map { it.value }.distinct(),
        )
    }

    private fun installTun(
        configuration: TunConfiguration,
        resolvedRoutes: Collection<IpCidr>,
        stage: String,
    ): VpnRoutePlan {
        val builder = service.Builder().setSession("AnyConnect")
        // 接口地址一律按单个地址配置，服务器给的网段放进路由，去向不变。带着网段掩码配置时，系统会
        // 把地址先删再加，顺手掐断这个地址上的全部连接：每换一次路由表，下载和聊天都断一次。
        configuration.addresses.forEach { builder.addAddress(it.address, IpFamily.from(it.address).bitCount) }
        configuration.dnsServers.forEach(builder::addDnsServer)
        if (configuration.mtu > 0) builder.setMtu(configuration.mtu)

        val plan = VpnRoutePlanner.create(
            mode = routingConfig.mode,
            families = configuration.families,
            resolvedRules = resolvedRoutes,
            tunnelRoutes = configuration.tunnelRoutes,
            sdkInt = Build.VERSION.SDK_INT,
        )
        check(plan.includes.isNotEmpty()) {
            "No usable ${routingConfig.mode.label} VPN routes were produced during $stage"
        }
        plan.includes.forEach { builder.addRoute(it.address(), it.prefixLength) }
        if (Build.VERSION.SDK_INT >= 33) {
            plan.excludes.forEach { builder.excludeRoute(IpPrefix(it.address(), it.prefixLength)) }
        }

        val established = builder.establish() ?: error("VpnService.Builder.establish returned null")
        try {
            check(setupTunFD(established.fd) == 0) { "openconnect_setup_tun_fd failed during $stage" }
        } catch (cause: Throwable) {
            established.close()
            throw cause
        }
        retiredTun.getAndSet(tun)?.close()
        tun = established
        listener.onTunInstalled(configuration.localAddresses)
        android.util.Log.i(
            TAG,
            "Installed $stage TUN with ${plan.includes.size} VPN routes and " +
                "${plan.excludes.size} direct exclusions for ${routingConfig.mode.label}; " +
                "resolved ${resolvedRoutes.size} rule routes",
        )
        return plan
    }

    private fun startRouteRefresh(
        configuration: TunConfiguration,
        rules: RouteRuleSet,
    ) {
        check(routeRefreshThread == null) { "VPN route refresh thread already exists" }
        routeRefreshThread = thread(name = "anyconnect-mobile-route-refresh") {
            try {
                refreshRoutes(configuration, rules)
            } catch (_: InterruptedException) {
                // 断开或换线路时由 stop()/close() 打断。
            } catch (cause: Throwable) {
                if (!stopping) {
                    android.util.Log.e(TAG, "VPN DNS route refresh failed; stopping tunnel", cause)
                    fail(
                        cause as? DnsRuleRefreshException
                            ?: DnsRuleRefreshException("VPN DNS route refresh failed: ${cause.message}", cause),
                    )
                }
            }
        }
    }

    private fun refreshRoutes(configuration: TunConfiguration, rules: RouteRuleSet) {
        val table = DnsRouteTable(
            queries = rules.hostNames.flatMap { host -> configuration.families.map { DnsQuery(host, it.recordType()) } },
            pace = DnsRefreshPace.of(routingConfig.mode, Build.VERSION.SDK_INT),
        )
        var failingSinceMs: Long? = null
        while (!stopping) {
            val result = resolve(configuration, table.due(SystemClock.elapsedRealtime()))
            val nowMs = SystemClock.elapsedRealtime()
            table.record(nowMs, result.answers)
            if (result.failure == null) {
                failingSinceMs = null
            } else {
                val since = failingSinceMs ?: nowMs.also { failingSinceMs = it }
                // 首次解析必须全部成功；连上之后先给隧道自己的断线重连留足时间，
                // 免得几十秒的断网被当成 DNS 故障，把本来能自动恢复的连接判死。
                if (installedRoutes == null || nowMs - since >= REFRESH_GRACE_MS) throw result.failure
                android.util.Log.w(TAG, "VPN DNS refresh incomplete, retrying: ${result.failure.message}")
            }
            val resolved = table.routes()
            check(resolved.isNotEmpty()) {
                "VPN DNS returned no usable addresses for ${rules.hostNames.size} route hosts"
            }
            val routes = resolved + rules.staticRoutes
            // 只有出现新地址才值得重装路由表；多留着的旧地址不碍事。
            if (installedRoutes?.containsAll(routes) != true) switchTun(configuration, routes)
            Thread.sleep(
                if (failingSinceMs == null) table.delayUntilNextRefresh(nowMs) else REFRESH_RETRY_MS,
            )
        }
    }

    private fun resolve(configuration: TunConfiguration, queries: List<DnsQuery>): DnsBatchResult =
        try {
            VpnDnsRuleResolver(AndroidDnsTransport(awaitVpnNetwork(configuration)))
                .resolve(queries, failFast = installedRoutes == null)
        } catch (failure: DnsRuleRefreshException) {
            DnsBatchResult(emptyMap(), failure)
        }

    private fun awaitVpnNetwork(configuration: TunConfiguration): Network {
        val connectivity = service.getSystemService(ConnectivityManager::class.java)
        val deadlineMs = SystemClock.elapsedRealtime() + VPN_NETWORK_READY_TIMEOUT_MS
        while (true) {
            connectivity.vpnNetworkOf(configuration.localAddresses)?.let { return it }
            if (SystemClock.elapsedRealtime() >= deadlineMs) {
                throw DnsRuleRefreshException(
                    "Android did not expose the VPN network within ${VPN_NETWORK_READY_TIMEOUT_MS / 1000} seconds",
                )
            }
            Thread.sleep(VPN_NETWORK_POLL_MS)
        }
    }

    /** 把新路由交给主循环线程安装，等系统真正换到新接口，再关掉旧接口。 */
    private fun switchTun(configuration: TunConfiguration, routes: Set<IpCidr>) {
        val oldInterface = activeVpnLink(configuration)?.interfaceName
        val request = TunSwitch(routes)
        pendingSwitch.set(request)
        wakeMainloop()
        val plan = try {
            request.done.get(TUN_SWITCH_TIMEOUT_SECONDS, TimeUnit.SECONDS)
        } catch (failure: ExecutionException) {
            throw failure.cause ?: failure
        } catch (_: TimeoutException) {
            throw DnsRuleRefreshException("Timed out while switching the Android VPN route table")
        }
        awaitFinalRoutes(configuration, plan, oldInterface)
        markFinalRoutesInstalled(routes)
        // 旧接口关早了，系统会把这个地址上正在进行的连接全部掐断；等新接口在系统里登记好。
        Thread.sleep(HANDOVER_SETTLE_MS)
        retiredTun.getAndSet(null)?.close()
    }

    private fun activeVpnLink(configuration: TunConfiguration): LinkProperties? {
        val manager = service.getSystemService(ConnectivityManager::class.java)
        val active = manager.activeNetwork ?: return null
        if (manager.getNetworkCapabilities(active)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) != true) return null
        val link = manager.getLinkProperties(active) ?: return null
        return link.takeIf { it.linkAddresses.map { addr -> addr.address }.containsAll(configuration.localAddresses) }
    }

    // establish() 返回时系统可能仍在使用引导接口。只接受当前应用可见的最终 VPN。
    private fun awaitFinalRoutes(configuration: TunConfiguration, plan: VpnRoutePlan, previous: String?) {
        val deadline = SystemClock.elapsedRealtime() + VPN_NETWORK_READY_TIMEOUT_MS
        val expected = plan.includes.toSet()
        while (!stopping) {
            val link = activeVpnLink(configuration)
            if (link != null) {
                val hasDns = link.dnsServers.any { it in configuration.reachableDns }
                val ready = finalRoutesReady(link.interfaceName, previous, hasDns, expected) {
                    // 旧版没有 excludeRoute，RouteInfo.getType 也从 API 33 才公开。
                    link.routes.asSequence()
                        .filter { Build.VERSION.SDK_INT < 33 || it.type == RouteInfo.RTN_UNICAST }
                        .mapTo(hashSetOf()) { IpCidr.from(it.destination.address, it.destination.prefixLength) }
                }
                if (ready) return
            }
            if (SystemClock.elapsedRealtime() >= deadline) {
                throw DnsRuleRefreshException("Android 未确认新 VPN 接口、DNS 和路由，请检查系统 VPN 状态")
            }
            Thread.sleep(VPN_NETWORK_POLL_MS)
        }
        throw InterruptedException()
    }

    private fun applyTunSwitch(request: TunSwitch) {
        try {
            val plan = installTun(requireNotNull(tunConfiguration), request.routes, "refreshed final")
            request.done.complete(plan)
        } catch (cause: Throwable) {
            request.done.completeExceptionally(cause)
        }
    }

    private fun markFinalRoutesInstalled(routes: Set<IpCidr>) {
        val first = installedRoutes == null
        installedRoutes = routes
        if (first) {
            finalRoutesSettled.countDown()
            listener.onConnected()
        }
    }

    private fun chooseAuthgroup(authForm: AuthForm): String? {
        val authgroup = authForm.authgroupOpt ?: return null
        authgroup.value?.takeIf { it.isNotBlank() }?.let { return it }

        val selectedIndex = authForm.authgroupSelection
        if (selectedIndex in authgroup.choices.indices) {
            return authgroup.choices[selectedIndex].name
        }

        return authgroup.choices.singleOrNull()?.name
    }

    private fun logAuthForm(authForm: AuthForm) {
        val fields = authForm.opts.joinToString { option ->
            buildString {
                append("name=")
                append(option.name)
                append(",type=")
                append(authOptionTypeName(option.type))
                append(",flags=")
                append(option.flags)
                if (option == authForm.authgroupOpt) {
                    append(",authgroup=true")
                    append(",choices=")
                    append(option.choices.size)
                    append(",selected=")
                    append(authForm.authgroupSelection)
                }
            }
        }
        android.util.Log.i(
            TAG,
            "Auth form: method=${authForm.method}, action=${authForm.action}, " +
                "authId=${authForm.authID}, error=${authForm.error}, fields=[$fields]",
        )
    }

    private fun authOptionTypeName(type: Int): String = when (type) {
        OC_FORM_OPT_TEXT -> "TEXT"
        OC_FORM_OPT_PASSWORD -> "PASSWORD"
        OC_FORM_OPT_SELECT -> "SELECT"
        OC_FORM_OPT_HIDDEN -> "HIDDEN"
        OC_FORM_OPT_TOKEN -> "TOKEN"
        else -> "UNKNOWN($type)"
    }

    private fun ipv4PrefixLength(mask: String): Int {
        val address = InetAddress.getByName(mask)
        require(address is Inet4Address) { "invalid IPv4 netmask: $mask" }
        return address.prefixBits()
    }

    private fun ipv6PrefixLength(mask: String?): Int {
        if (mask.isNullOrBlank()) return 64
        mask.toIntOrNull()?.let { return it.coerceIn(0, 128) }
        return InetAddress.getByName(mask).prefixBits()
    }

    private fun InetAddress.prefixBits(): Int = address.sumOf { Integer.bitCount(it.toInt() and 0xff) }

    private fun IpFamily.recordType(): DnsRecordType = when (this) {
        IpFamily.IPV4 -> DnsRecordType.A
        IpFamily.IPV6 -> DnsRecordType.AAAA
    }

    companion object {
        private const val TAG = "AnyConnectOpenConnect"
        private const val STATS_INTERVAL_MS = 1_000L
        private const val VPN_NETWORK_READY_TIMEOUT_MS = 15_000L
        private const val VPN_NETWORK_POLL_MS = 25L
        private const val TUN_SWITCH_TIMEOUT_SECONDS = 30L
        private const val HANDOVER_SETTLE_MS = 1_000L

        // 覆盖引擎自己的死链检测（约 60 秒）加 30 秒重连；之后仍解析不了才算 DNS 故障。
        private const val REFRESH_GRACE_MS = 120_000L
        private const val REFRESH_RETRY_MS = 2_000L
    }
}

/** 地址属于 [addresses] 的 VPN 网络；按地址认，不会把别的 VPN 当成自己的。 */
@Suppress("DEPRECATION")
internal fun ConnectivityManager.vpnNetworkOf(addresses: Set<InetAddress>): Network? =
    allNetworks.firstOrNull { network ->
        getNetworkCapabilities(network)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true &&
            getLinkProperties(network)?.linkAddresses?.any { it.address in addresses } == true
    }

internal inline fun finalRoutesReady(
    current: String?,
    previous: String?,
    hasTunnelDns: Boolean,
    expected: Set<IpCidr>,
    observed: () -> Set<IpCidr>,
): Boolean = !current.isNullOrBlank() && current != previous && hasTunnelDns && observed().containsAll(expected)
