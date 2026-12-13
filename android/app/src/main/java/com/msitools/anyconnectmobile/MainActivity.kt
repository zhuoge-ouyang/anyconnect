package com.msitools.anyconnectmobile

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.widget.Toast
import com.msitools.anyconnectmobile.core.ClientPreferences
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.SmartEndpointProbe
import com.msitools.anyconnectmobile.core.SmartSelectionController
import com.msitools.anyconnectmobile.core.SmartSelectionPolicy
import com.msitools.anyconnectmobile.core.VpnSite
import com.msitools.anyconnectmobile.core.VpnSiteCatalog
import com.msitools.anyconnectmobile.core.rankByReachability
import com.msitools.anyconnectmobile.service.AnyConnectVpnService
import com.msitools.anyconnectmobile.service.VpnState
import com.msitools.anyconnectmobile.service.VpnStatusHub
import com.msitools.anyconnectmobile.service.VpnStatusUpdate
import com.msitools.anyconnectmobile.ui.GuardianUi
import kotlin.concurrent.thread

class MainActivity : Activity() {
    private val sites = VpnSiteCatalog.defaultSites()
    private val uiHandler = Handler(Looper.getMainLooper())
    private lateinit var prefs: ClientPreferences
    private lateinit var ui: GuardianUi
    private lateinit var smart: SmartSelectionController

    // 下一次连接要用的选择。和当前连接分开存，旧连接的状态不会改掉它们。
    private var selectedSite = VpnSiteCatalog.defaultSite()
    private var requestedMode = ConnectionMode.DOMESTIC_DIRECT
    private var customRules = emptyMap<ConnectionMode, String>()

    // 当前连接。
    private var askedForNotifications = false
    private var connected = false
    private var connecting = false
    private var currentNodeName = ""
    private var currentMode = ConnectionMode.DOMESTIC_DIRECT

    private val statusListener: (VpnStatusUpdate) -> Unit = ::handleStatus

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        askedForNotifications = savedInstanceState?.getBoolean("askedForNotifications") == true
        prefs = ClientPreferences(this)
        smart = SmartSelectionController(
            store = prefs,
            host = SmartHost(),
            scheduler = MainScheduler(),
            probeRound = SmartEndpointProbe { VpnStatusHub.latest?.state == VpnState.CONNECTED }::runRound,
            rankUnknown = ::rankByReachability,
        )
        ui = GuardianUi(this, sites, UiActions())
        setContentView(ui.createView())
        restoreSettings()
        smart.recover(
            VpnStatusHub.latest?.takeIf { it.state == VpnState.CONNECTED || it.state == VpnState.CONNECTING }?.nodeName,
        )
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putBoolean("askedForNotifications", askedForNotifications)
        super.onSaveInstanceState(outState)
    }

    override fun onStart() {
        super.onStart()
        VpnStatusHub.addListener(statusListener)
        // 界面不在前台时的变化只取最后一次。
        VpnStatusHub.latest?.let(::handleStatus)
    }

    override fun onStop() {
        VpnStatusHub.removeListener(statusListener)
        super.onStop()
    }

    override fun onDestroy() {
        smart.dispose()
        uiHandler.removeCallbacksAndMessages(null)
        super.onDestroy()
    }

    @Deprecated("VpnService.prepare uses request-code activity result on this minSdk")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != REQUEST_VPN) return
        if (resultCode == RESULT_OK) {
            ui.showProgress(62, "VPN 已授权，正在打开森林隧道…")
            connectSelected()
        } else {
            ui.hideProgress()
            ui.showStatus(getString(R.string.vpn_permission_denied))
        }
    }

    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<out String>, grantResults: IntArray) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode != REQUEST_NOTIFICATIONS) return
        // 通知展示与系统 VPN 授权独立。取消权限请求时不继续启动服务。
        if (grantResults.isEmpty()) {
            ui.hideProgress()
            ui.showStatus("已取消连接。")
            return
        }
        prepareVpn()
    }

    @Deprecated("Uses Activity navigation on the current platform UI")
    override fun onBackPressed() {
        @Suppress("DEPRECATION")
        if (!ui.backToConnection()) super.onBackPressed()
    }

    private fun restoreSettings() {
        val settings = prefs.load()
        ui.username = settings.username
        ui.password = settings.password
        customRules = settings.customRules
        // 用目录查找而不是只比对名字：旧版本里已合并掉的重复站点名要对应到保留的同地址站点。
        VpnSiteCatalog.findPreferred(settings.siteName)?.let { selectedSite = it }
        requestedMode = settings.mode
        currentMode = settings.mode
        ui.renderSmart(running = false, canRestore = settings.smartModeActive)
        render()
    }

    private fun render() {
        val site = if (connected) sites.firstOrNull { it.name == currentNodeName } ?: selectedSite else selectedSite
        ui.render(site, if (connected && !connecting) currentMode else requestedMode, connected, connecting)
    }

    private fun handleStatus(update: VpnStatusUpdate) {
        if (update.state == VpnState.STATS) {
            ui.updateSpeed(update.rxBps, update.txBps)
            return
        }
        ui.recordEvent(update)
        connecting = update.state == VpnState.CONNECTING
        when (update.state) {
            VpnState.CONNECTING -> ui.showProgress(82, update.message)
            VpnState.CONNECTED -> {
                connected = true
                currentNodeName = update.nodeName
                currentMode = update.mode
                ui.hideProgress()
            }
            VpnState.FAILED -> {
                connected = false
                ui.showProgress(100, update.message)
            }
            else -> {
                connected = false
                ui.hideProgress()
            }
        }
        render()
        ui.showStatus(update.message)
        val lineState = when (update.state) {
            VpnState.CONNECTED -> SmartSelectionController.LineState.CONNECTED
            VpnState.FAILED -> SmartSelectionController.LineState.FAILED
            VpnState.DISCONNECTED -> SmartSelectionController.LineState.DISCONNECTED
            else -> return
        }
        smart.onLineState(lineState, update.nodeName)
    }

    private fun requestConnection() {
        ui.showProgress(18, "正在检查通知与 VPN 权限…")
        if (Build.VERSION.SDK_INT >= 33 && !askedForNotifications &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            ui.showProgress(28, "等待通知权限确认…")
            askedForNotifications = true
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), REQUEST_NOTIFICATIONS)
        } else {
            prepareVpn()
        }
    }

    private fun prepareVpn() {
        try {
            val intent = VpnService.prepare(this)
            if (intent != null) {
                ui.showProgress(42, "等待 Android VPN 授权…")
                startActivityForResult(intent, REQUEST_VPN)
                return
            }
        } catch (_: ActivityNotFoundException) {
            ui.hideProgress()
            ui.showStatus("当前 Android 环境没有可用的 VPN 授权界面。")
            return
        } catch (_: SecurityException) {
            ui.hideProgress()
            ui.showStatus("当前系统不允许此应用申请 VPN 授权。")
            return
        }
        ui.showProgress(55, "VPN 已授权，正在准备节点…")
        connectSelected()
    }

    private fun connectSelected() =
        connectSite(selectedSite, requestedMode, "已发送连接请求，正在认证：${selectedSite.name}")

    private fun connectSite(site: VpnSite, mode: ConnectionMode, progress: String) {
        startForegroundService(AnyConnectVpnService.connectIntent(this, site, mode, prefs.load()))
        connecting = true
        render()
        ui.showProgress(78, progress)
        ui.showStatus("正在连接：${site.name}")
    }

    private fun reconnectIfActive() {
        render()
        if (connected || connecting) connectSelected()
    }

    private fun disconnect() {
        smart.abort()
        startService(AnyConnectVpnService.disconnectIntent(this))
        ui.hideProgress()
        ui.showStatus("已请求断开")
    }

    private fun onSmartSelectionPressed() {
        if (smart.running) {
            smart.cancel()
            return
        }
        val original = VpnSiteCatalog.findPreferred(currentNodeName)
        if (!connected || connecting || original == null) {
            toast("请先连接 VPN，再开始智能选线")
            return
        }
        AlertDialog.Builder(this)
            .setTitle("开始智能选线")
            .setMessage("诊断最多 60 秒。检测期间 ChatGPT 和国外连接可能短暂中断，国内直连应用通常不受影响。")
            .setNegativeButton("取消", null)
            .setPositiveButton("开始") { _, _ ->
                if (connected && !connecting) smart.start(original, currentMode) else toast("VPN 已断开，请重新连接后再试")
            }
            .show()
    }

    private fun restoreNormalLine() {
        val normal = prefs.load().normalSite ?: return
        AlertDialog.Builder(this)
            .setTitle("恢复常用线路")
            .setMessage("将从智能线路切回：${normal.name}")
            .setNegativeButton("取消", null)
            .setPositiveButton("恢复") { _, _ ->
                selectSite(normal)
                requestConnection()
            }
            .show()
    }

    private fun selectSite(site: VpnSite) {
        selectedSite = site
        prefs.saveSite(site)
        ui.renderSmart(smart.running, canRestore = false)
    }

    private fun toast(message: String) = Toast.makeText(this, message, Toast.LENGTH_SHORT).show()

    private inner class UiActions : GuardianUi.Actions {
        override fun connect() {
            prefs.saveAccount(ui.username, ui.password)
            requestConnection()
        }

        override fun disconnect() = this@MainActivity.disconnect()

        override fun changeSite(site: VpnSite) {
            selectSite(site)
            reconnectIfActive()
        }

        override fun changeMode(mode: ConnectionMode) {
            requestedMode = mode
            prefs.saveMode(mode)
            reconnectIfActive()
        }

        override fun smartSelection() = onSmartSelectionPressed()
        override fun restoreNormal() = restoreNormalLine()
        override fun isSmartRunning() = smart.running
        override fun rules(mode: ConnectionMode) = customRules[mode].orEmpty()

        override fun saveRules(mode: ConnectionMode, text: String) {
            customRules = customRules + (mode to text)
            prefs.saveRules(mode, text)
        }

        override fun exit() {
            this@MainActivity.disconnect()
            finishAndRemoveTask()
        }
    }

    private inner class SmartHost : SmartSelectionController.Host {
        override fun connect(site: VpnSite, mode: ConnectionMode, progress: String) = connectSite(site, mode, progress)
        override fun showStatus(message: String) = ui.showStatus(message)
        override fun onRunningChanged(running: Boolean) = ui.renderSmart(running, prefs.load().smartModeActive)

        override fun onFinished(message: String) {
            ui.showStatus(message)
            Toast.makeText(this@MainActivity, message, Toast.LENGTH_LONG).show()
        }

        override fun onAdopted(site: VpnSite) {
            selectedSite = site
            render()
        }

        override fun askDeepScan(metrics: SmartSelectionPolicy.Metrics, keep: () -> Unit, scan: () -> Unit) =
            ui.askDeepScan(metrics, keep, scan)

        override fun recommend(
            site: VpnSite,
            metrics: SmartSelectionPolicy.Metrics,
            accept: () -> Unit,
            restore: () -> Unit,
        ) = ui.recommend(site, metrics, accept, restore)
    }

    private inner class MainScheduler : SmartSelectionController.Scheduler {
        override fun now() = System.currentTimeMillis()
        override fun main(delayMs: Long, action: () -> Unit) { uiHandler.postDelayed(action, delayMs) }
        override fun background(name: String, action: () -> Unit) { thread(name = name, block = action) }
    }

    companion object {
        private const val REQUEST_VPN = 100
        private const val REQUEST_NOTIFICATIONS = 101
    }
}
