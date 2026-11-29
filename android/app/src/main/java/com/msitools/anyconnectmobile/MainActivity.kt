package com.msitools.anyconnectmobile

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.app.Dialog
import android.content.BroadcastReceiver
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.graphics.Typeface
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.GradientDrawable
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.Window
import android.widget.Button
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.TextView
import android.widget.Toast
import com.msitools.anyconnectmobile.core.ClientPreferences
import com.msitools.anyconnectmobile.core.BuiltInWhitelist
import com.msitools.anyconnectmobile.core.ConnectionPageController
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.SmartCandidatePlanner
import com.msitools.anyconnectmobile.core.SmartEndpointProbe
import com.msitools.anyconnectmobile.core.SmartSelectionPolicy
import com.msitools.anyconnectmobile.core.SmartSelectionTransaction
import com.msitools.anyconnectmobile.core.VpnSite
import com.msitools.anyconnectmobile.core.VpnSiteCatalog
import com.msitools.anyconnectmobile.service.AnyConnectVpnService
import com.msitools.anyconnectmobile.service.OpenConnectInfo
import com.msitools.anyconnectmobile.service.VpnStatusHub
import com.msitools.anyconnectmobile.service.VpnStatusUpdate
import com.msitools.anyconnectmobile.ui.GuardianUi
import com.msitools.anyconnectmobile.core.ChinaIpDatabase
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import kotlin.concurrent.thread
import java.net.InetSocketAddress
import java.net.URI
import java.net.Socket
import java.util.concurrent.Executors

class MainActivity : Activity() {
    private val sites = VpnSiteCatalog.defaultSites()
    private lateinit var prefs: ClientPreferences
    private lateinit var ui: GuardianUi
    private var selectedSite = VpnSiteCatalog.defaultSite()
    private lateinit var usernameInput: EditText
    private lateinit var passwordInput: EditText
    private lateinit var statusView: TextView
    private lateinit var loginProgress: ProgressBar
    private lateinit var progressLabel: TextView
    private lateinit var smartSelectButton: Button
    private lateinit var restoreNormalButton: Button
    private var connecting = false
    private var updatingIpDatabase = false
    private val ipDatabase by lazy { ChinaIpDatabase(this) }
    private var domesticDirectRules: String = ""
    private var foreignDirectRules: String = ""
    private var currentNodeName: String = ""
    private var currentMode: ConnectionMode = ConnectionMode.DOMESTIC_DIRECT
    private var requestedMode: ConnectionMode = ConnectionMode.DOMESTIC_DIRECT
    private var isConnectedUi: Boolean = false
    private var smartRun: SmartRun? = null
    private var smartDecisionDialog: Dialog? = null
    private val connectionPageController = ConnectionPageController()
    private val uiHandler = Handler(Looper.getMainLooper())
    private val statusPoller = object : Runnable {
        override fun run() {
            refreshStatusFromStorage()
            uiHandler.postDelayed(this, 1000)
        }
    }
    private val statusHubListener: (VpnStatusUpdate) -> Unit = ::handleStatusUpdate
    private val vpnStatusReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
            if (intent?.action != AnyConnectVpnService.ACTION_STATUS) return
            handleStatusUpdate(
                VpnStatusUpdate(
                    state = intent.getStringExtra(AnyConnectVpnService.EXTRA_STATE).orEmpty(),
                    message = intent.getStringExtra(AnyConnectVpnService.EXTRA_MESSAGE).orEmpty(),
                    nodeName = intent.getStringExtra(AnyConnectVpnService.EXTRA_SITE_NAME).orEmpty(),
                    modeName = intent.getStringExtra(AnyConnectVpnService.EXTRA_MODE).orEmpty(),
                    rxBps = intent.getLongExtra(AnyConnectVpnService.EXTRA_RX_BPS, 0L),
                    txBps = intent.getLongExtra(AnyConnectVpnService.EXTRA_TX_BPS, 0L),
                ),
            )
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        prefs = ClientPreferences(this)
        setContentView(createView())
        restoreSavedSettings()
        recoverIncompleteSmartSelection()
    }

    override fun onStart() {
        super.onStart()
        VpnStatusHub.addListener(statusHubListener)
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(
                vpnStatusReceiver,
                IntentFilter(AnyConnectVpnService.ACTION_STATUS),
                RECEIVER_NOT_EXPORTED,
            )
        } else {
            @Suppress("DEPRECATION", "UnspecifiedRegisterReceiverFlag")
            registerReceiver(vpnStatusReceiver, IntentFilter(AnyConnectVpnService.ACTION_STATUS))
        }
        uiHandler.post(statusPoller)
    }

    override fun onStop() {
        uiHandler.removeCallbacks(statusPoller)
        VpnStatusHub.removeListener(statusHubListener)
        unregisterReceiver(vpnStatusReceiver)
        super.onStop()
    }

    @Deprecated("VpnService.prepare uses request-code activity result on this minSdk")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == REQUEST_VPN && resultCode == RESULT_OK) {
            setProgressStep(62, "VPN 已授权，正在打开森林隧道…")
            startVpnService()
        } else if (requestCode == REQUEST_VPN) {
            showIdleProgress()
            statusView.text = getString(R.string.vpn_permission_denied)
        }
    }

    override fun onRequestPermissionsResult(
        requestCode: Int,
        permissions: Array<out String>,
        grantResults: IntArray,
    ) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode == REQUEST_NOTIFICATIONS) {
            requestPermissionsThenVpn()
        }
    }

    private fun createView(): View {
        ui = GuardianUi(this, sites, object : GuardianUi.Actions {
            override fun connect() = beginConnect()
            override fun disconnect() = stopVpnService()
            override fun changeSite(site: VpnSite) {
                val reconnect = isConnectedUi || connecting
                selectedSite = site
                persistSettings()
                renderConnection()
                if (reconnect) startVpnService()
            }
            override fun changeMode(mode: ConnectionMode) {
                val reconnect = isConnectedUi || connecting
                requestedMode = mode
                persistSettings()
                renderConnection()
                if (reconnect) startVpnService()
            }
            override fun smartSelection() = onSmartSelectionPressed()
            override fun restoreNormal() = restoreNormalLine()
            override fun isSmartRunning() = smartRun != null
            override fun rules(mode: ConnectionMode) = rulesFor(mode)
            override fun saveRules(mode: ConnectionMode, text: String) {
                setRulesFor(mode, text)
                persistSettings()
            }
            override fun contact() = showContactDialog()
            override fun updateIpDatabase() = showIpDatabase()
            override fun exit() { stopVpnService(); finishAndRemoveTask() }
        })
        val root = ui.createView()
        usernameInput = ui.usernameInput
        passwordInput = ui.passwordInput
        statusView = ui.statusView
        loginProgress = ui.loginProgress
        progressLabel = ui.progressLabel
        smartSelectButton = ui.smartSelectButton
        restoreNormalButton = ui.restoreNormalButton
        return root
    }

    @Deprecated("Uses Activity navigation on the current platform UI")
    override fun onBackPressed() {
        if (!ui.backToConnection()) super.onBackPressed()
    }

    private fun renderConnection() {
        val displayedSite = if (isConnectedUi) sites.firstOrNull { it.name == currentNodeName } ?: selectedSite else selectedSite
        ui.render(displayedSite, if (isConnectedUi && !connecting) currentMode else requestedMode, isConnectedUi, connecting)
    }

    private fun showIpDatabase() {
        if (updatingIpDatabase) {
            Toast.makeText(this, "IP 数据库正在更新", Toast.LENGTH_SHORT).show(); return
        }
        updatingIpDatabase = true
        thread(name = "android-ipdb-read") {
            val current = try {
                ipDatabase.readStatus()?.let { status ->
                    val time = SimpleDateFormat("yyyy-MM-dd HH:mm", Locale.getDefault()).format(Date(status.updatedAtMs))
                    "已缓存 ${status.count} 条，最后下载时间：$time"
                } ?: "尚未下载"
            } catch (error: java.io.IOException) {
                "缓存读取失败：${error.message}"
            }
            uiHandler.post {
                updatingIpDatabase = false
                if (isFinishing || isDestroyed) return@post
                AlertDialog.Builder(this).setTitle("IP 数据库")
                    .setMessage("$current\n\n来源：APNIC\n${ChinaIpDatabase.SOURCE}\n\n与当前电脑端一致：下载并缓存国家 IP 段，现有白名单路由不使用此库。")
                    .setNegativeButton("关闭", null).setPositiveButton("更新数据库") { _, _ -> updateIpDatabase() }.show()
            }
        }
    }

    private fun updateIpDatabase() {
        if (updatingIpDatabase) return
        updatingIpDatabase = true
        val progress = AlertDialog.Builder(this).setTitle("正在更新 IP 数据库")
            .setMessage("正在下载并校验 APNIC 数据，请稍候…")
            .setPositiveButton("后台继续", null).create()
        progress.show()
        thread(name = "android-ipdb-update") {
            val result = runCatching { ipDatabase.update() }
            uiHandler.post {
                updatingIpDatabase = false
                if (isFinishing || isDestroyed) return@post
                progress.dismiss()
                result.fold(
                    onSuccess = { status -> ui.showTextDialog("更新成功", "已校验并保存 ${status.count} 条。\n来源：APNIC\n\n此操作没有改变当前路由。") },
                    onFailure = { error -> ui.showTextDialog("更新失败", "${error.message}\n\n请检查缓存状态后重试，没有切换其他来源。") },
                )
            }
        }
    }

    private fun beginConnect() {
        if (smartRun != null) {
            Toast.makeText(this, "智能选线进行中，请先取消", Toast.LENGTH_SHORT).show()
            return
        }
        if (usernameInput.text.isNullOrBlank()) {
            usernameInput.error = "请先输入用户名"
            return
        }
        if (passwordInput.text.isNullOrEmpty()) {
            passwordInput.error = "请先输入密码"
            return
        }
        connectionPageController.finishSiteSelection()
        setProgressStep(18, "正在检查通知与 VPN 权限…")
        requestPermissionsThenVpn()
    }

    private fun requestPermissionsThenVpn() {
        if (Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            setProgressStep(28, "等待通知权限确认…")
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), REQUEST_NOTIFICATIONS)
            return
        }
        val intent = VpnService.prepare(this)
        if (intent != null) {
            setProgressStep(42, "等待 Android VPN 授权…")
            startActivityForResult(intent, REQUEST_VPN)
        } else {
            setProgressStep(55, "VPN 已授权，正在准备节点…")
            startVpnService()
        }
    }

    private fun startVpnService() {
        val site = selectedSite
        currentNodeName = site.name
        currentMode = selectedMode()
        persistSettings()
        connectSite(site, currentMode, "已发送连接请求，正在认证：${site.name}")
    }

    private fun connectSite(site: VpnSite, mode: ConnectionMode, progress: String) {
        val intent = Intent(this, AnyConnectVpnService::class.java).apply {
            action = AnyConnectVpnService.ACTION_CONNECT
            putExtra(AnyConnectVpnService.EXTRA_SERVER, site.server)
            putExtra(AnyConnectVpnService.EXTRA_SITE_NAME, site.name)
            putExtra(AnyConnectVpnService.EXTRA_USERNAME, usernameInput.text.toString())
            putExtra(AnyConnectVpnService.EXTRA_PASSWORD, passwordInput.text.toString())
            putExtra(AnyConnectVpnService.EXTRA_MODE, mode.name)
            putExtra(
                AnyConnectVpnService.EXTRA_RULES,
                BuiltInWhitelist.effectiveRules(mode, rulesFor(mode)),
            )
        }
        if (Build.VERSION.SDK_INT >= 26) {
            startForegroundService(intent)
        } else {
            startService(intent)
        }
        connecting = true
        renderConnection()
        setProgressStep(78, progress)
        statusView.text = "正在连接：${site.name}\n${OpenConnectInfo.versionSummary()}"
    }

    private fun onSmartSelectionPressed() {
        if (smartRun != null) {
            restoreSmartOriginal("用户取消智能选线")
            return
        }
        if (!isConnectedUi || connecting || !isVpnActive()) {
            Toast.makeText(this, "请先连接 VPN，再开始智能选线", Toast.LENGTH_SHORT).show()
            return
        }
        AlertDialog.Builder(this)
            .setTitle("开始智能选线")
            .setMessage("诊断最多 60 秒。检测期间 ChatGPT 和国外连接可能短暂中断，国内直连应用通常不受影响。")
            .setNegativeButton("取消", null)
            .setPositiveButton("开始") { _, _ -> beginSmartSelection() }
            .show()
    }

    private fun beginSmartSelection() {
        val settings = prefs.load()
        val original = VpnSiteCatalog.findPreferred(currentNodeName)
            ?: VpnSiteCatalog.findPreferred(settings.siteName)
            ?: return
        val run = SmartRun(
            originalSite = original,
            originalMode = currentMode,
            deadlineAtMs = System.currentTimeMillis() + SmartSelectionPolicy.DEADLINE_MS,
        )
        prefs.saveSmartTransaction(
            SmartSelectionTransaction(original, currentMode, System.currentTimeMillis()),
        )
        smartRun = run
        updateSmartControls(true)
        statusView.text = "智能选线：复测当前线路 0/${SmartSelectionPolicy.CURRENT_ROUNDS}"
        uiHandler.postDelayed({
            if (smartRun === run && run.phase !in setOf(SmartPhase.RECOMMENDATION, SmartPhase.RESTORING)) {
                if (run.phase == SmartPhase.CURRENT_DECISION) {
                    finishSmartKeepOriginal("已到 60 秒，当前线路健康并保持不变")
                } else {
                    restoreSmartOriginal("检测达到 60 秒，正在恢复原线路")
                }
            }
        }, SmartSelectionPolicy.DEADLINE_MS)
        probeSite(run, original, SmartSelectionPolicy.CURRENT_ROUNDS) { metrics ->
            run.currentMetrics = metrics
            if (SmartSelectionPolicy.currentHealthy(metrics)) {
                run.phase = SmartPhase.CURRENT_DECISION
                showCurrentHealthyDecision(run, metrics)
            } else {
                startDeepSmartScan(run)
            }
        }
    }

    private fun probeSite(
        run: SmartRun,
        site: VpnSite,
        rounds: Int,
        done: (SmartSelectionPolicy.Metrics) -> Unit,
    ) {
        run.phase = SmartPhase.PROBING
        thread(name = "smart-probe-${site.name}") {
            val probe = SmartEndpointProbe(::isVpnActive)
            val results = mutableListOf<SmartSelectionPolicy.Round>()
            repeat(rounds) { index ->
                if (smartRun !== run || System.currentTimeMillis() >= run.deadlineAtMs) return@thread
                results += probe.runRound(run.deadlineAtMs)
                uiHandler.post {
                    if (smartRun === run) {
                        statusView.text = "智能选线：${site.name} ${index + 1}/$rounds"
                    }
                }
            }
            val metrics = SmartSelectionPolicy.evaluate(results)
            uiHandler.post { if (smartRun === run) done(metrics) }
        }
    }

    private fun showCurrentHealthyDecision(run: SmartRun, metrics: SmartSelectionPolicy.Metrics) {
        smartDecisionDialog = AlertDialog.Builder(this)
            .setTitle("当前线路健康")
            .setMessage(
                "ChatGPT/OpenAI：${metrics.successes}/${metrics.attempts}\n" +
                    "中位耗时：${metrics.medianMs} ms，最慢：${metrics.slowestMs} ms\n\n" +
                    "是否继续深度检测其他线路？",
            )
            .setCancelable(false)
            .setNegativeButton("保持当前线路") { _, _ ->
                if (smartRun === run) finishSmartKeepOriginal("当前线路健康，已保持")
            }
            .setPositiveButton("继续深度检测") { _, _ ->
                if (smartRun === run) startDeepSmartScan(run)
            }
            .show()
    }

    private fun startDeepSmartScan(run: SmartRun) {
        if (System.currentTimeMillis() >= run.deadlineAtMs) {
            restoreSmartOriginal("检测达到 60 秒，正在恢复原线路")
            return
        }
        val history = prefs.loadSmartHistory()
        val configured = VpnSiteCatalog.smartCandidates()
        if (history.isEmpty()) {
            statusView.text = "智能选线：正在预筛选候选节点"
            thread(name = "smart-candidate-prefilter") {
                val ordered = prefilterSmartCandidates(configured, run.deadlineAtMs)
                uiHandler.post {
                    if (smartRun === run) prepareSmartCandidates(run, ordered, history)
                }
            }
        } else {
            prepareSmartCandidates(run, configured, history)
        }
    }

    private fun prepareSmartCandidates(
        run: SmartRun,
        configured: List<VpnSite>,
        history: Map<String, com.msitools.anyconnectmobile.core.SmartHealthRecord>,
    ) {
        run.candidates = SmartCandidatePlanner.rank(
            sites = configured,
            current = run.originalSite,
            history = history,
            nowMs = System.currentTimeMillis(),
        )
        run.candidateIndex = -1
        tryNextSmartCandidate(run)
    }

    private fun prefilterSmartCandidates(candidates: List<VpnSite>, deadlineAtMs: Long): List<VpnSite> {
        data class Reachability(val site: VpnSite, val reachable: Boolean, val latencyMs: Long, val index: Int)
        val pool = Executors.newFixedThreadPool(candidates.size.coerceAtLeast(1))
        return try {
            candidates.mapIndexed { index, site ->
                pool.submit<Reachability> {
                    val started = System.currentTimeMillis()
                    val reachable = runCatching {
                        val uri = URI(site.server)
                        val timeout = (deadlineAtMs - System.currentTimeMillis()).coerceIn(1L, 2_000L).toInt()
                        Socket().use { it.connect(InetSocketAddress(uri.host, if (uri.port > 0) uri.port else 443), timeout) }
                    }.isSuccess
                    Reachability(site, reachable, System.currentTimeMillis() - started, index)
                }
            }.map { it.get() }
                .sortedWith(
                    compareByDescending<Reachability> { it.reachable }
                        .thenBy { if (it.reachable) it.latencyMs else Long.MAX_VALUE }
                        .thenBy { it.index },
                )
                .map { it.site }
        } finally {
            pool.shutdownNow()
        }
    }

    private fun tryNextSmartCandidate(run: SmartRun) {
        if (smartRun !== run) return
        run.candidateIndex++
        val candidate = run.candidates.getOrNull(run.candidateIndex)
        if (candidate == null || System.currentTimeMillis() >= run.deadlineAtMs) {
            restoreSmartOriginal("没有可信推荐，正在恢复原线路")
            return
        }
        run.activeCandidate = candidate
        run.probeStarted = false
        run.phase = SmartPhase.CONNECTING_CANDIDATE
        statusView.text = "智能选线：连接候选 ${run.candidateIndex + 1}/${run.candidates.size}：${candidate.name}"
        connectSite(candidate, run.originalMode, "智能选线：正在连接 ${candidate.name}")
    }

    private fun handleSmartStatus(update: VpnStatusUpdate) {
        val run = smartRun ?: return
        when (run.phase) {
            SmartPhase.CONNECTING_CANDIDATE -> {
                val candidate = run.activeCandidate ?: return
                if (update.state in setOf(AnyConnectVpnService.STATE_CONNECTED, AnyConnectVpnService.STATE_STATS) &&
                    update.nodeName == candidate.name && !run.probeStarted
                ) {
                    run.probeStarted = true
                    probeSite(run, candidate, SmartSelectionPolicy.CANDIDATE_ROUNDS) { metrics ->
                        val changedExit = run.currentMetrics?.exitIp.isNullOrBlank() ||
                            metrics.exitIp != run.currentMetrics?.exitIp
                        val qualified = SmartSelectionPolicy.candidateQualified(metrics) && changedExit
                        prefs.recordSmartResult(candidate.name, metrics, qualified)
                        if (!qualified) {
                            tryNextSmartCandidate(run)
                        } else if (run.currentMetrics?.let { SmartSelectionPolicy.currentHealthy(it) } == true &&
                            !SmartSelectionPolicy.materiallyBetter(run.currentMetrics!!, metrics)
                        ) {
                            restoreSmartOriginal("候选线路提升不足，正在恢复原线路")
                        } else {
                            run.recommendedMetrics = metrics
                            showSmartRecommendation(run, candidate, metrics)
                        }
                    }
                } else if (update.state == AnyConnectVpnService.STATE_FAILED && update.nodeName == candidate.name) {
                    prefs.recordSmartResult(candidate.name, SmartSelectionPolicy.evaluate(emptyList()), false)
                    tryNextSmartCandidate(run)
                }
            }
            SmartPhase.RESTORING -> {
                if (update.state in setOf(AnyConnectVpnService.STATE_CONNECTED, AnyConnectVpnService.STATE_STATS) &&
                    update.nodeName == run.originalSite.name
                ) {
                    prefs.clearSmartTransaction()
                    finishSmartRun(run.restoreMessage.ifBlank { "已恢复原线路" })
                } else if (update.state == AnyConnectVpnService.STATE_FAILED && update.nodeName == run.originalSite.name) {
                    finishSmartRun("恢复原线路失败；恢复点已保留，下次打开会继续恢复", clearTransaction = false)
                }
            }
            else -> Unit
        }
    }

    private fun showSmartRecommendation(
        run: SmartRun,
        candidate: VpnSite,
        metrics: SmartSelectionPolicy.Metrics,
    ) {
        run.phase = SmartPhase.RECOMMENDATION
        val dialog = Dialog(this)
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE)
        dialog.setCancelable(false)
        val card = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(22), dp(22), dp(22), dp(18))
            background = rounded(0xFFFFFEF8.toInt(), dp(28).toFloat(), 0xFFFFFFFF.toInt())
        }
        card.addView(TextView(this).apply {
            text = "推荐：${candidate.name}"
            textSize = 22f
            typeface = Typeface.DEFAULT_BOLD
            setTextColor(0xFF0D4238.toInt())
        }, matchWidth())
        card.addView(TextView(this).apply {
            text = "ChatGPT/OpenAI：${metrics.successes}/${metrics.attempts}\n" +
                "中位：${metrics.medianMs} ms　最慢：${metrics.slowestMs} ms\n" +
                "出口：${metrics.exitIp} / ${metrics.exitRegion}"
            textSize = 15f
            setTextColor(0xFF6D7D85.toInt())
            setPadding(0, dp(12), 0, dp(12))
        }, matchWidth())
        val countdown = TextView(this).apply {
            textSize = 14f
            typeface = Typeface.DEFAULT_BOLD
            setTextColor(0xFFB88430.toInt())
        }
        card.addView(countdown, matchWidth())
        val row = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        row.addView(Button(this).apply {
            text = "立即采用"
            setTextColor(0xFFFFFFFF.toInt())
            background = rounded(0xFF0D87A1.toInt(), dp(18).toFloat(), 0x00000000)
            setOnClickListener { acceptSmartRecommendation(run, candidate) }
        }, LinearLayout.LayoutParams(0, dp(50), 1f))
        row.addView(Button(this).apply {
            text = "恢复原线路"
            setTextColor(0xFF0D4238.toInt())
            background = rounded(0xFFF0F9F5.toInt(), dp(18).toFloat(), 0xFFDCE5DF.toInt())
            setOnClickListener { restoreSmartOriginal("用户选择恢复原线路") }
        }, LinearLayout.LayoutParams(0, dp(50), 1f).apply { leftMargin = dp(10) })
        card.addView(row, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
            topMargin = dp(14)
        })
        dialog.setContentView(card)
        dialog.window?.setBackgroundDrawable(ColorDrawable(0x00000000))
        dialog.show()
        dialog.window?.setLayout((resources.displayMetrics.widthPixels * 0.9f).toInt(), ViewGroup.LayoutParams.WRAP_CONTENT)
        smartDecisionDialog = dialog
        val started = System.currentTimeMillis()
        val tick = object : Runnable {
            override fun run() {
                if (smartRun !== run || run.phase != SmartPhase.RECOMMENDATION) return
                val remaining = (SmartSelectionPolicy.DECISION_COUNTDOWN_MS -
                    (System.currentTimeMillis() - started)).coerceAtLeast(0L)
                countdown.text = "${(remaining + 999L) / 1000L} 秒后自动采用推荐线路"
                if (remaining == 0L) acceptSmartRecommendation(run, candidate) else uiHandler.postDelayed(this, 1_000L)
            }
        }
        tick.run()
    }

    private fun acceptSmartRecommendation(run: SmartRun, candidate: VpnSite) {
        if (smartRun !== run) return
        prefs.acceptSmartSelection(run.originalSite, candidate)
        prefs.markSmartSelected(candidate.name)
        prefs.clearSmartTransaction()
        selectedSite = candidate
        currentNodeName = candidate.name
        finishSmartRun("已采用推荐线路：${candidate.name}")
    }

    private fun restoreSmartOriginal(message: String) {
        val run = smartRun ?: return
        smartDecisionDialog?.dismiss()
        run.phase = SmartPhase.RESTORING
        run.restoreMessage = message
        statusView.text = "$message：${run.originalSite.name}"
        connectSite(run.originalSite, run.originalMode, "正在恢复原线路：${run.originalSite.name}")
    }

    private fun finishSmartKeepOriginal(message: String) {
        prefs.clearSmartTransaction()
        finishSmartRun(message)
    }

    private fun finishSmartRun(message: String, clearTransaction: Boolean = true) {
        if (clearTransaction) prefs.clearSmartTransaction()
        smartDecisionDialog?.dismiss()
        smartDecisionDialog = null
        smartRun = null
        updateSmartControls(false)
        statusView.text = "$message\n${OpenConnectInfo.versionSummary()}"
        Toast.makeText(this, message, Toast.LENGTH_LONG).show()
    }

    private fun updateSmartControls(running: Boolean) {
        if (::smartSelectButton.isInitialized) {
            smartSelectButton.text = if (running) "取消智能选线" else "ChatGPT/Codex 智能选线"
        }
        if (::restoreNormalButton.isInitialized) {
            restoreNormalButton.isEnabled = !running
            restoreNormalButton.visibility = if (!running && prefs.load().smartModeActive) View.VISIBLE else View.GONE
        }
    }

    private fun restoreNormalLine() {
        if (smartRun != null) return
        val settings = prefs.load()
        val normal = VpnSite(settings.normalSiteName, settings.normalSiteServer)
        if (!settings.smartModeActive || normal.name.isBlank() || normal.server.isBlank()) return
        AlertDialog.Builder(this)
            .setTitle("恢复常用线路")
            .setMessage("将从智能线路切回：${normal.name}")
            .setNegativeButton("取消", null)
            .setPositiveButton("恢复") { _, _ ->
                prefs.clearSmartMode(normal)
                selectedSite = normal
                currentNodeName = normal.name
                connectSite(normal, currentMode, "正在恢复常用线路：${normal.name}")
                updateSmartControls(false)
            }
            .show()
    }

    private fun recoverIncompleteSmartSelection() {
        val transaction = prefs.loadSmartTransaction() ?: return
        if (usernameInput.text.isNullOrBlank() || passwordInput.text.isNullOrEmpty()) {
            statusView.text = "检测到未完成的智能选线，但缺少凭据，连接时将使用原线路：${transaction.originalSite.name}"
            return
        }
        if (VpnService.prepare(this) != null) {
            statusView.text = "检测到未完成的智能选线；请重新授权 VPN 后恢复：${transaction.originalSite.name}"
            return
        }
        val run = SmartRun(
            originalSite = transaction.originalSite,
            originalMode = transaction.originalMode,
            deadlineAtMs = Long.MAX_VALUE,
            phase = SmartPhase.RESTORING,
            restoreMessage = "启动时已恢复检测前线路",
        )
        smartRun = run
        updateSmartControls(true)
        connectSite(transaction.originalSite, transaction.originalMode, "正在恢复检测前线路")
    }

    private fun stopVpnService() {
        if (smartRun != null) {
            Toast.makeText(this, "智能选线进行中，请先取消", Toast.LENGTH_SHORT).show()
            return
        }
        connectionPageController.finishSiteSelection()
        startService(Intent(this, AnyConnectVpnService::class.java).apply {
            action = AnyConnectVpnService.ACTION_DISCONNECT
        })
        showIdleProgress()
        statusView.text = "已请求断开\n${OpenConnectInfo.versionSummary()}"
    }

    private fun restoreSavedSettings() {
        val settings = prefs.load()
        domesticDirectRules = settings.domesticDirectRules
        foreignDirectRules = settings.foreignDirectRules
        usernameInput.setText(settings.username)
        passwordInput.setText(settings.password)
        // 用目录查找而不是只比对名字：旧版本里已合并掉的重复站点名要对应到保留的同地址站点。
        VpnSiteCatalog.findPreferred(settings.siteName)?.let { selectedSite = it }
        currentMode = settings.mode
        requestedMode = settings.mode
        refreshRulesPage()
        if (settings.isConnectionFresh()) {
            showConnectedPage(
                nodeName = settings.lastNodeName.ifBlank { settings.siteName },
                mode = settings.lastMode,
                message = settings.lastMessage.ifBlank { "VPN 已连接。" },
            )
            updateSpeed(settings.rxBps, settings.txBps)
        } else {
            showFormPage()
        }
    }

    private fun handleStatusUpdate(update: VpnStatusUpdate) {
        ui.recordEvent(update)
        handleSmartStatus(update)
        if (smartRun != null && update.state in setOf(
                AnyConnectVpnService.STATE_FAILED,
                AnyConnectVpnService.STATE_DISCONNECTED,
            )
        ) {
            statusView.text = "${update.message.ifBlank { "候选线路连接失败，正在继续检测…" }}\n${OpenConnectInfo.versionSummary()}"
            return
        }
        val mode = ConnectionMode.fromStored(update.modeName)
        when (update.state) {
            AnyConnectVpnService.STATE_CONNECTING -> {
                connecting = true
                renderConnection()
                setProgressStep(82, update.message.ifBlank { "正在认证…" })
            }
            AnyConnectVpnService.STATE_CONNECTED -> {
                if (connectionPageController.shouldShowConnected(connectionActive = true)) {
                    showConnectedPage(
                        nodeName = update.nodeName.ifBlank { currentNodeName },
                        mode = mode,
                        message = update.message.ifBlank { "VPN 已连接。" },
                    )
                }
            }
            AnyConnectVpnService.STATE_STATS -> {
                if (connectionPageController.shouldShowConnected(connectionActive = true)) {
                    showConnectedPage(
                        nodeName = update.nodeName.ifBlank { currentNodeName },
                        mode = mode,
                        message = update.message.ifBlank { "VPN 已连接。" },
                    )
                }
                updateSpeed(update.rxBps, update.txBps)
            }
            AnyConnectVpnService.STATE_FAILED -> {
                connectionPageController.finishSiteSelection()
                setProgressStep(100, update.message.ifBlank { "连接失败。" })
                showFormPage()
            }
            AnyConnectVpnService.STATE_DISCONNECTED -> {
                connectionPageController.finishSiteSelection()
                showIdleProgress()
                showFormPage()
            }
        }
        statusView.text = "${update.message.ifBlank { getString(R.string.initial_status) }}\n${OpenConnectInfo.versionSummary()}"
    }

    private fun refreshStatusFromStorage() {
        val settings = prefs.load()
        if (connectionPageController.shouldShowConnected(settings.isConnectionFresh())) {
            showConnectedPage(
                nodeName = settings.lastNodeName.ifBlank { settings.siteName },
                mode = settings.lastMode,
                message = settings.lastMessage.ifBlank { "VPN 已连接。" },
            )
            updateSpeed(settings.rxBps, settings.txBps)
            return
        }
        if (isConnectedUi && !isVpnActive()) {
            showFormPage()
            showIdleProgress()
            statusView.text = "${getString(R.string.status_disconnected)}\n${OpenConnectInfo.versionSummary()}"
        }
    }

    private fun persistSettings() {
        val site = selectedSite
        prefs.saveSettings(
            username = usernameInput.text.toString(),
            password = passwordInput.text.toString(),
            site = site,
            mode = requestedMode,
            domesticDirectRules = domesticDirectRules,
            foreignDirectRules = foreignDirectRules,
        )
    }

    private fun isVpnActive(): Boolean {
        val connectivityManager = getSystemService(ConnectivityManager::class.java)
        return connectivityManager.allNetworks.any { network ->
            connectivityManager.getNetworkCapabilities(network)
                ?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true
        }
    }

    private fun com.msitools.anyconnectmobile.core.ClientSettings.isConnectionFresh(): Boolean {
        val connectedState = lastState == AnyConnectVpnService.STATE_CONNECTED ||
            lastState == AnyConnectVpnService.STATE_STATS
        val fresh = System.currentTimeMillis() - lastUpdatedAtMs <= STATUS_FRESH_MS
        return connectedState && (fresh || isVpnActive())
    }

    private fun selectedMode(): ConnectionMode = requestedMode

    private fun refreshRulesPage() {
        renderConnection()
        ui.refreshRules()
    }

    private fun rulesFor(mode: ConnectionMode): String = when (mode) {
        ConnectionMode.DOMESTIC_DIRECT -> domesticDirectRules
        ConnectionMode.FOREIGN_DIRECT -> foreignDirectRules
    }

    private fun setRulesFor(mode: ConnectionMode, rules: String) {
        when (mode) {
            ConnectionMode.DOMESTIC_DIRECT -> domesticDirectRules = rules
            ConnectionMode.FOREIGN_DIRECT -> foreignDirectRules = rules
        }
    }

    private fun showConnectedPage(nodeName: String, mode: ConnectionMode, message: String) {
        isConnectedUi = true
        connecting = false
        currentNodeName = nodeName
        currentMode = mode
        updateSmartControls(smartRun != null)
        renderConnection()
        showIdleProgress()
        statusView.text = message
    }

    private fun showFormPage() {
        isConnectedUi = false
        connecting = false
        renderConnection()
    }

    private fun updateSpeed(rxBps: Long, txBps: Long) {
        ui.updateSpeed(rxBps, txBps, prefs.load().lastUpdatedAtMs)
    }

    private fun showContactDialog() {
        val dialog = Dialog(this)
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE)
        val qrSize = minOf(resources.displayMetrics.widthPixels - dp(96), dp(320))
        val card = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER_HORIZONTAL
            setPadding(dp(24), dp(22), dp(24), dp(20))
            background = rounded(0xFFFFFEF8.toInt(), dp(28).toFloat(), 0xFFFFFFFF.toInt())
        }
        card.addView(TextView(this).apply {
            text = getString(R.string.contact_title)
            textSize = 24f
            typeface = Typeface.create(Typeface.SERIF, Typeface.BOLD)
            gravity = Gravity.CENTER
            setTextColor(0xFF0D4238.toInt())
        }, matchWidth())
        card.addView(TextView(this).apply {
            text = getString(R.string.contact_scan_hint)
            textSize = 14f
            gravity = Gravity.CENTER
            setTextColor(0xFF6B7F55.toInt())
            setPadding(0, dp(6), 0, dp(14))
        }, matchWidth())
        card.addView(ImageView(this).apply {
            setImageResource(R.drawable.wechat_contact_qr)
            scaleType = ImageView.ScaleType.CENTER_INSIDE
            adjustViewBounds = true
            background = rounded(0xFFFFFFFF.toInt(), dp(18).toFloat(), 0xFFDDE8C3.toInt())
            setPadding(dp(8), dp(8), dp(8), dp(8))
        }, LinearLayout.LayoutParams(qrSize, qrSize))
        card.addView(TextView(this).apply {
            text = getString(R.string.contact_value)
            textSize = 18f
            gravity = Gravity.CENTER
            typeface = Typeface.MONOSPACE
            setTextColor(0xFF5C7A3D.toInt())
            setPadding(0, dp(12), 0, dp(14))
        }, matchWidth())
        val buttons = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
        }
        buttons.addView(Button(this).apply {
            text = getString(R.string.copy_contact)
            setTextColor(0xFFFFFFFF.toInt())
            background = rounded(0xFF0D87A1.toInt(), dp(18).toFloat(), 0x00000000)
            setOnClickListener {
                val clipboard = getSystemService(ClipboardManager::class.java)
                clipboard.setPrimaryClip(ClipData.newPlainText("wechat", getString(R.string.contact_value)))
                Toast.makeText(this@MainActivity, R.string.contact_copied, Toast.LENGTH_SHORT).show()
            }
        }, LinearLayout.LayoutParams(0, dp(50), 1f))
        buttons.addView(Button(this).apply {
            text = getString(R.string.close)
            setTextColor(0xFF0D4238.toInt())
            background = rounded(0xFFF0F9F5.toInt(), dp(18).toFloat(), 0xFFDCE5DF.toInt())
            setOnClickListener { dialog.dismiss() }
        }, LinearLayout.LayoutParams(0, dp(50), 1f).apply {
            marginStart = dp(10)
        })
        card.addView(buttons, matchWidth())

        dialog.setContentView(card)
        dialog.window?.setBackgroundDrawable(ColorDrawable(0x00000000))
        dialog.window?.setDimAmount(0.28f)
        dialog.show()
        dialog.window?.setLayout(
            (resources.displayMetrics.widthPixels * 0.88f).toInt(),
            ViewGroup.LayoutParams.WRAP_CONTENT,
        )
    }

    private fun setProgressStep(value: Int, label: String) {
        loginProgress.visibility = if (value >= 100) View.GONE else View.VISIBLE
        progressLabel.visibility = View.VISIBLE
        loginProgress.progress = value
        progressLabel.text = label
    }

    private fun showIdleProgress() {
        loginProgress.progress = 0
        loginProgress.visibility = View.GONE
        progressLabel.visibility = View.GONE
    }

    private fun matchWidth(): LinearLayout.LayoutParams = LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT,
        ViewGroup.LayoutParams.WRAP_CONTENT,
    )

    private fun dp(value: Int): Int = (resources.displayMetrics.density * value).toInt()

    private fun rounded(color: Int, radius: Float, stroke: Int): GradientDrawable =
        GradientDrawable().apply {
            setColor(color)
            cornerRadius = radius
            if (stroke != 0) setStroke(2, stroke)
        }

    private enum class SmartPhase {
        PROBING,
        CURRENT_DECISION,
        CONNECTING_CANDIDATE,
        RECOMMENDATION,
        RESTORING,
    }

    private data class SmartRun(
        val originalSite: VpnSite,
        val originalMode: ConnectionMode,
        val deadlineAtMs: Long,
        var phase: SmartPhase = SmartPhase.PROBING,
        var currentMetrics: SmartSelectionPolicy.Metrics? = null,
        var candidates: List<VpnSite> = emptyList(),
        var candidateIndex: Int = -1,
        var activeCandidate: VpnSite? = null,
        var recommendedMetrics: SmartSelectionPolicy.Metrics? = null,
        var probeStarted: Boolean = false,
        var restoreMessage: String = "",
    )

    companion object {
        private const val REQUEST_VPN = 100
        private const val REQUEST_NOTIFICATIONS = 101
        private const val STATUS_FRESH_MS = 8_000L
    }
}
