package com.msitools.anyconnectmobile.ui

import android.app.Activity
import android.app.AlertDialog
import android.app.Dialog
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.content.res.ColorStateList
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.text.Editable
import android.text.InputType
import android.text.TextWatcher
import android.text.method.PasswordTransformationMethod
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.WindowInsets
import android.widget.Button
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import com.msitools.anyconnectmobile.R
import com.msitools.anyconnectmobile.core.BuiltInWhitelist
import com.msitools.anyconnectmobile.core.ClientPreferences
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.RuleInputValidator
import com.msitools.anyconnectmobile.core.VpnSite
import com.msitools.anyconnectmobile.core.WhitelistRuleExpander
import com.msitools.anyconnectmobile.core.WebsiteRuleGroups
import com.msitools.anyconnectmobile.service.AnyConnectVpnService
import com.msitools.anyconnectmobile.service.OpenConnectInfo
import com.msitools.anyconnectmobile.service.VpnStatusUpdate
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/** Native presentation; VPN and credential operations remain owned by MainActivity. */
class GuardianUi(
    private val activity: Activity,
    private val sites: List<VpnSite>,
    private val actions: Actions,
) {
    interface Actions {
        fun connect()
        fun disconnect()
        fun changeSite(site: VpnSite)
        fun changeMode(mode: ConnectionMode)
        fun smartSelection()
        fun restoreNormal()
        fun isSmartRunning(): Boolean
        fun rules(mode: ConnectionMode): String
        fun saveRules(mode: ConnectionMode, text: String)
        fun contact()
        fun updateIpDatabase()
        fun exit()
    }

    val usernameInput = EditText(activity).apply {
        hint = "用户名"; setSingleLine(true); inputType = InputType.TYPE_CLASS_TEXT; fieldStyle()
    }
    val passwordInput = EditText(activity).apply {
        hint = "密码"; setSingleLine(true)
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
        transformationMethod = PasswordTransformationMethod.getInstance(); fieldStyle()
    }
    val statusView = text("选择线路，连接 VPN。", 12f).apply { setTextColor(MUTED); setTextIsSelectable(true) }
    val loginProgress = ProgressBar(activity, null, android.R.attr.progressBarStyleHorizontal).apply {
        max = 100; visibility = View.GONE
        progressTintList = ColorStateList.valueOf(PRIMARY)
        progressBackgroundTintList = ColorStateList.valueOf(MINT)
    }
    val progressLabel = text("", 12f).apply { visibility = View.GONE; setTextColor(MUTED) }
    val smartSelectButton = button("ChatGPT / Codex 智能选线") { actions.smartSelection() }
    val restoreNormalButton = button("恢复常用线路") { actions.restoreNormal() }.apply { visibility = View.GONE }
    private lateinit var navigation: LinearLayout
    private lateinit var pageViews: List<View>
    private lateinit var titleView: TextView
    private lateinit var hintView: TextView
    private lateinit var nodeView: TextView
    private lateinit var modeHint: TextView
    private lateinit var connectButton: Button
    private lateinit var trafficChart: TrafficChartView
    private lateinit var downloadView: TextView
    private lateinit var uploadView: TextView
    private lateinit var modeButtons: List<Button>
    private lateinit var ruleModeButtons: List<Button>
    private lateinit var ruleTitle: TextView
    private lateinit var ruleHint: TextView
    private lateinit var ruleTabs: List<Button>
    private lateinit var ruleSearch: EditText
    private lateinit var ruleList: LinearLayout
    private var ruleMode = ConnectionMode.DOMESTIC_DIRECT
    private var customSelected = false
    private var activePage = 0
    private var selectedSite = sites.first()
    private var currentMode = ConnectionMode.DOMESTIC_DIRECT
    private var connected = false
    private var connecting = false
    private var loginDialog: Dialog? = null
    private var lastChartAt = 0L
    private val events = ArrayDeque<Pair<String, Boolean>>()
    private var lastEvent = ""

    fun createView(): View {
        @Suppress("DEPRECATION")
        activity.window.apply {
            statusBarColor = BACKGROUND; navigationBarColor = BACKGROUND
            decorView.systemUiVisibility = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR or View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR
        }
        val root = column().apply {
            setBackgroundColor(BACKGROUND)
            setOnApplyWindowInsetsListener { view, insets ->
                if (Build.VERSION.SDK_INT >= 30) {
                    val bars = insets.getInsets(WindowInsets.Type.systemBars())
                    val ime = insets.getInsets(WindowInsets.Type.ime())
                    view.setPadding(bars.left, bars.top, bars.right, maxOf(bars.bottom, ime.bottom))
                    navigation.visibility = if (insets.isVisible(WindowInsets.Type.ime())) View.GONE else View.VISIBLE
                } else {
                    @Suppress("DEPRECATION")
                    view.setPadding(insets.systemWindowInsetLeft, insets.systemWindowInsetTop,
                        insets.systemWindowInsetRight, insets.systemWindowInsetBottom)
                }
                insets
            }
        }
        val pages = FrameLayout(activity)
        pageViews = listOf(connectionPage(), rulesPage(), settingsPage())
        pageViews.forEach { pages.addView(it) }
        root.addView(pages, LinearLayout.LayoutParams(-1, 0, 1f))
        navigation = LinearLayout(activity).apply {
            setPadding(dp(14), dp(8), dp(14), dp(8))
            background = rounded(BACKGROUND, 0, LINE)
            listOf("连接", "分流规则", "设置").forEachIndexed { index, value ->
                addView(button(value) { showPage(index) }, LinearLayout.LayoutParams(0, dp(52), 1f))
            }
        }
        root.addView(navigation, width())
        showPage(0)
        return root
    }

    private fun connectionPage(): View = page { content ->
        val brand = LinearLayout(activity).apply { gravity = Gravity.CENTER_VERTICAL }
        brand.addView(ImageView(activity).apply {
            setImageResource(R.drawable.brand_forest_guardian_icon)
            scaleType = ImageView.ScaleType.FIT_CENTER; contentDescription = "分流守卫标志"
        }, LinearLayout.LayoutParams(dp(34), dp(34)))
        brand.addView(text("分流守卫", 21f, true).apply { setPadding(dp(10), 0, 0, 0) })
        content.addView(brand, width())
        val hero = LinearLayout(activity).apply { gravity = Gravity.CENTER_VERTICAL }
        val copy = column()
        titleView = text("未连接", 34f, true)
        hintView = text("连接后，安心访问").apply { setTextColor(MUTED); setPadding(0, dp(8), 0, 0) }
        copy.addView(titleView); copy.addView(hintView)
        hero.addView(copy, LinearLayout.LayoutParams(0, -2, 1f))
        hero.addView(ImageView(activity).apply {
            setImageResource(R.drawable.bridge_vignette); scaleType = ImageView.ScaleType.FIT_CENTER
            importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
        }, LinearLayout.LayoutParams(dp(124), dp(146)))
        content.addView(hero, top(18))
        nodeView = text(selectedSite.name, 17f, true)
        val route = column().apply {
            setPadding(0, dp(8), 0, dp(12)); isClickable = true; isFocusable = true
            contentDescription = "选择线路"; setOnClickListener { chooseSite() }
        }
        val routeLabel = LinearLayout(activity)
        routeLabel.addView(text("当前线路", 12f).apply { setTextColor(MUTED) }, LinearLayout.LayoutParams(0, -2, 1f))
        routeLabel.addView(text("更换 ›", 12f).apply { setTextColor(PRIMARY) })
        route.addView(routeLabel); route.addView(nodeView, top(5))
        content.addView(route, width())
        connectButton = button("连接 VPN", true) {
            when {
                connected || connecting -> actions.disconnect()
                usernameInput.text.isNullOrBlank() || passwordInput.text.isNullOrEmpty() -> showLogin()
                else -> actions.connect()
            }
        }
        content.addView(connectButton, LinearLayout.LayoutParams(-1, dp(54)))
        content.addView(loginProgress, LinearLayout.LayoutParams(-1, dp(4)).apply { topMargin = dp(8) })
        content.addView(progressLabel, top(5))
        val traffic = column().apply {
            setPadding(dp(16), dp(16), dp(16), dp(12)); background = rounded(MINT, 20)
        }
        val speeds = LinearLayout(activity)
        downloadView = text("↓ 下载\n0 B/s", 17f, true)
        uploadView = text("↑ 上传\n0 B/s", 17f, true)
        speeds.addView(downloadView, LinearLayout.LayoutParams(0, -2, 1f))
        speeds.addView(uploadView, LinearLayout.LayoutParams(0, -2, 1f))
        traffic.addView(speeds)
        trafficChart = TrafficChartView(activity)
        traffic.addView(trafficChart, LinearLayout.LayoutParams(-1, dp(74)))
        traffic.addView(text("VPN 实时流量 · 最近 60 秒", 11f).apply { setTextColor(MUTED) })
        content.addView(traffic, top(20))
        content.addView(text("连接模式", 16f, true), top(22))
        modeHint = text("", 12f).apply { setTextColor(MUTED) }
        content.addView(modeHint, top(5))
        val modes = LinearLayout(activity)
        modeButtons = ConnectionMode.entriesForUi.map { mode ->
            button(mode.label) { confirmMode(mode) }.also { modes.addView(it, LinearLayout.LayoutParams(0, dp(48), 1f)) }
        }
        content.addView(modes, top(10)); content.addView(statusView, top(14))
    }

    private fun rulesPage(): View = page { content ->
        content.addView(text("分流规则", 28f, true))
        content.addView(text("把例外留在这里，连接页保持简单。").apply { setTextColor(MUTED) }, top(8))
        val modes = LinearLayout(activity)
        ruleModeButtons = ConnectionMode.entriesForUi.map { mode ->
            button(mode.label) { ruleMode = mode; refreshRules() }.also { modes.addView(it, LinearLayout.LayoutParams(0, dp(48), 1f)) }
        }
        content.addView(modes, top(20))
        ruleTitle = text("", 17f, true); ruleHint = text("", 13f).apply { setTextColor(MUTED) }
        content.addView(ruleTitle, top(20)); content.addView(ruleHint, top(6))
        ruleSearch = EditText(activity).apply {
            hint = "搜索域名、网址或 IP"; setSingleLine(true); fieldStyle(); inputType = InputType.TYPE_CLASS_TEXT
            addTextChangedListener(object : TextWatcher {
                override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
                override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) { refreshRules() }
                override fun afterTextChanged(s: Editable?) = Unit
            })
        }
        content.addView(ruleSearch, field())
        val tabs = LinearLayout(activity)
        ruleTabs = listOf("内置规则", "自定义").mapIndexed { index, value ->
            button(value) { customSelected = index == 1; refreshRules() }.also { tabs.addView(it, LinearLayout.LayoutParams(0, dp(48), 1f)) }
        }
        content.addView(tabs, top(14))
        content.addView(button("＋ 添加规则", true) { addRules() }, field())
        content.addView(button("网站规则组 · 查看关联域名") { showWebsiteGroups() }, field())
        ruleList = column(); content.addView(ruleList, top(12))
        content.addView(text("内置规则只读。修改自定义规则后，重新连接生效。", 12f).apply { setTextColor(MUTED) }, top(14))
    }

    private fun settingsPage(): View = page { content ->
        content.addView(text("设置", 28f, true))
        content.addView(text("常用功能，轻松找到。").apply { setTextColor(MUTED) }, top(8))
        content.addView(text("线路与账户", 13f, true), top(24))
        content.addView(smartSelectButton, field()); content.addView(restoreNormalButton, field())
        content.addView(row("账户", "修改登录账号") { showLogin() }, top(5))
        content.addView(text("连接与维护", 13f, true), top(24))
        content.addView(row("连接诊断", "当前接口、地址、DNS 和路由") { showDiagnostics() }, width())
        content.addView(row("运行日志", "本次界面收到的状态事件") { showLogs() }, width())
        content.addView(row("IP 数据库", "APNIC 数据缓存与更新") { actions.updateIpDatabase() }, width())
        content.addView(row("后台运行", "通知、电池与始终开启 VPN") { showBackgroundHelp() }, width())
        content.addView(text("帮助", 13f, true), top(24))
        content.addView(row("充值说明", "注册与购买说明") { showRecharge() }, width())
        content.addView(row("联系作者", "微信 ai_creater99") { actions.contact() }, width())
        content.addView(text("分流守卫 · ${activity.packageManager.getPackageInfo(activity.packageName, 0).versionName}", 12f).apply { setTextColor(MUTED) }, top(24))
        content.addView(button("断开并退出") {
            if (!allowChange()) return@button
            AlertDialog.Builder(activity).setTitle("断开并退出？").setMessage("VPN 将断开，应用将退出。")
                .setNegativeButton("取消", null).setPositiveButton("退出") { _, _ -> actions.exit() }.show()
        }, field())
    }

    fun showPage(index: Int) {
        activePage = index
        pageViews.forEachIndexed { i, view -> view.visibility = if (i == index) View.VISIBLE else View.GONE }
        for (i in 0 until navigation.childCount) select(navigation.getChildAt(i) as Button, i == index)
        if (index == 1) refreshRules()
    }

    fun backToConnection(): Boolean {
        if (activePage == 0) return false
        showPage(0); return true
    }

    fun render(site: VpnSite, mode: ConnectionMode, isConnected: Boolean, isConnecting: Boolean) {
        val justConnected = isConnected && (!connected || connecting)
        selectedSite = site; currentMode = mode; connected = isConnected; connecting = isConnecting
        titleView.text = when { connecting -> "连接中…"; connected -> "已连接"; else -> "未连接" }
        hintView.text = when { connecting -> "正在建立安全连接"; connected -> "网络连接，安心守护"; else -> "连接后，安心访问" }
        nodeView.text = site.name
        connectButton.text = when { connecting -> "取消连接"; connected -> "断开连接"; else -> "连接 VPN" }
        modeHint.text = if (mode == ConnectionMode.DOMESTIC_DIRECT) "默认直连，白名单走 VPN" else "默认走 VPN，白名单直连"
        modeButtons.forEachIndexed { i, b -> select(b, ConnectionMode.entriesForUi[i] == mode) }
        if (justConnected) loginDialog?.dismiss()
        else if (!connected && !connecting) { trafficChart.reset(); updateSpeed(0, 0, 0) }
    }

    fun updateSpeed(rxBps: Long, txBps: Long, sampledAt: Long) {
        downloadView.text = "↓ 下载\n${formatSpeed(rxBps)}"
        uploadView.text = "↑ 上传\n${formatSpeed(txBps)}"
        if (connected && sampledAt > lastChartAt) {
            trafficChart.record(rxBps, txBps); lastChartAt = sampledAt
        }
    }

    fun chooseSite() {
        if (!allowChange()) return
        AlertDialog.Builder(activity).setTitle("选择线路")
            .setSingleChoiceItems(sites.map { it.name }.toTypedArray(), sites.indexOfFirst { it.name == selectedSite.name }) { dialog, which ->
                val next = sites[which]; dialog.dismiss()
                if (next.name == selectedSite.name) return@setSingleChoiceItems
                AlertDialog.Builder(activity).setTitle("使用 ${next.name}？")
                    .setMessage(if (connected || connecting) "当前连接将短暂中断，确认后重新连接。" else "下一次连接将使用这条线路。")
                    .setNegativeButton("取消", null).setPositiveButton("确认") { _, _ -> actions.changeSite(next) }.show()
            }.setNegativeButton("取消", null).show()
    }

    private fun confirmMode(mode: ConnectionMode) {
        if (mode == currentMode || !allowChange()) return
        val flow = if (mode == ConnectionMode.DOMESTIC_DIRECT) "默认直连，白名单走 VPN。" else "默认走 VPN，白名单直连。"
        AlertDialog.Builder(activity).setTitle("切换为${mode.label}？")
            .setMessage(flow + if (connected || connecting) "\n当前连接将短暂中断并重新建立。" else "\n下次连接生效。")
            .setNegativeButton("取消", null).setPositiveButton("切换") { _, _ -> actions.changeMode(mode) }.show()
    }

    fun showLogin() {
        if (!allowChange()) return
        val username = EditText(activity).apply {
            hint = "用户名"; setSingleLine(true); inputType = InputType.TYPE_CLASS_TEXT
            fieldStyle(); setText(usernameInput.text)
        }
        val password = EditText(activity).apply {
            hint = "密码"; setSingleLine(true)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            transformationMethod = PasswordTransformationMethod.getInstance()
            fieldStyle(); setText(passwordInput.text)
        }
        val card = column().apply { setPadding(dp(20), dp(8), dp(20), dp(8)) }
        card.addView(text("使用 VPN 服务账号登录"))
        card.addView(username, field()); card.addView(password, field())
        card.addView(text("沿用现有客户端的账户保存方式。", 12f).apply { setTextColor(MUTED) }, top(10))
        loginDialog = AlertDialog.Builder(activity).setTitle("账户登录").setView(card)
            .setNegativeButton("取消", null).setPositiveButton("连接", null).create().also { dialog ->
                dialog.setOnShowListener {
                    dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
                        if (username.text.isNullOrBlank()) { username.error = "请先输入用户名"; return@setOnClickListener }
                        if (password.text.isNullOrEmpty()) { password.error = "请先输入密码"; return@setOnClickListener }
                        usernameInput.setText(username.text); passwordInput.setText(password.text)
                        showPage(0); actions.connect(); dialog.dismiss()
                    }
                }
                dialog.show()
            }
    }

    fun refreshRules() {
        if (!::ruleList.isInitialized) return
        ruleTitle.text = ruleMode.ruleTitle
        ruleHint.text = if (ruleMode == ConnectionMode.DOMESTIC_DIRECT) "这些目标通过 VPN 访问" else "这些目标通过本地网络访问"
        ruleModeButtons.forEachIndexed { i, b -> select(b, ConnectionMode.entriesForUi[i] == ruleMode) }
        ruleTabs.forEachIndexed { i, b -> select(b, (i == 1) == customSelected) }
        val all = if (customSelected) customRules() else BuiltInWhitelist.domainsFor(ruleMode)
        val query = ruleSearch.text.toString().trim()
        val filtered = all.filter { it.contains(query, ignoreCase = true) }
        ruleList.removeAllViews()
        ruleList.addView(text("${if (customSelected) "自定义" else "内置"} ${all.size} 条${if (query.isEmpty()) "" else " · 匹配 ${filtered.size} 条"}", 12f).apply { setTextColor(MUTED) })
        if (filtered.isEmpty()) ruleList.addView(text(if (query.isNotEmpty()) "没有匹配的规则" else "暂无自定义规则，添加你的第一个例外。"), top(20))
        filtered.forEach { rule ->
            val line = LinearLayout(activity).apply { gravity = Gravity.CENTER_VERTICAL; setPadding(0, dp(8), 0, dp(8)) }
            line.addView(text(rule).apply { setTextIsSelectable(true) }, LinearLayout.LayoutParams(0, -2, 1f))
            if (customSelected) line.addView(button("删除") {
                AlertDialog.Builder(activity).setTitle("删除这条规则？").setMessage(rule).setNegativeButton("取消", null)
                    .setPositiveButton("删除") { _, _ ->
                        actions.saveRules(ruleMode, customRules().filterNot { it == rule }.joinToString("\n"))
                        refreshRules(); toast("已删除，重新连接后生效")
                    }.show()
            }, LinearLayout.LayoutParams(dp(64), dp(48)))
            else line.addView(text("内置", 11f).apply { setTextColor(MUTED) })
            ruleList.addView(line, width())
        }
    }

    private fun customRules(): List<String> = actions.rules(ruleMode).lineSequence()
        .map { it.trim() }.filter { it.isNotEmpty() }.distinct().toList()

    private fun addRules() {
        val input = EditText(activity).apply {
            hint = "域名、网址、IP/CIDR 或 google\n每行一条，可批量添加"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE
            minLines = 3; maxLines = 6; gravity = Gravity.TOP
            fieldStyle(); setPadding(dp(14), dp(12), dp(14), dp(12))
        }
        val targetMode = ruleMode
        val dialog = AlertDialog.Builder(activity).setTitle("添加${if (targetMode == ConnectionMode.DOMESTIC_DIRECT) " VPN " else "直连"}规则")
            .setView(input).setNegativeButton("取消", null).setPositiveButton("解析并保存", null).create()
        dialog.setOnShowListener {
            dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
                val raw = input.text.toString()
                val error = RuleInputValidator.validate(raw)
                if (error != null) { input.error = error; return@setOnClickListener }
                val normalized = RuleInputValidator.normalize(raw)
                val existing = (BuiltInWhitelist.domainsFor(targetMode) + WhitelistRuleExpander.expand(actions.rules(targetMode))).toSet()
                val additions = WhitelistRuleExpander.expand(normalized).filterNot { it in existing }
                if (additions.isEmpty()) { input.error = "这些规则已存在"; return@setOnClickListener }
                val result = WhitelistRuleExpander.mergeAndExpand(actions.rules(targetMode), additions.joinToString("\n"))
                actions.saveRules(targetMode, result.rulesText)
                customSelected = true; refreshRules(); toast("已新增 ${result.addedCount} 条，重新连接后生效"); dialog.dismiss()
            }
        }
        dialog.show()
    }

    private fun showWebsiteGroups() {
        val groups = WebsiteRuleGroups.all()
        AlertDialog.Builder(activity).setTitle("网站规则组")
            .setItems(groups.map { it.name }.toTypedArray()) { _, index ->
                val group = groups[index]
                val targetMode = ruleMode
                val existing = (BuiltInWhitelist.domainsFor(targetMode) + WhitelistRuleExpander.expand(actions.rules(targetMode))).toSet()
                val selected = BooleanArray(group.domains.size) { true }
                val labels = group.domains.map {
                    "${it.domain}\n${it.purpose}${if (it.domain in existing) " · 已存在" else ""}"
                }.toTypedArray()
                val header = column().apply {
                    setPadding(dp(20), dp(16), dp(20), dp(12))
                    addView(text(group.name, 20f, true))
                    addView(text("人工维护的关联域名。安卓按具体域名解析 IP，不保证所有子域或 CDN 资源覆盖；重连后生效。", 12f).apply { setTextColor(MUTED) }, top(8))
                }
                AlertDialog.Builder(activity).setCustomTitle(header)
                    .setMultiChoiceItems(labels, selected) { _, item, checked -> selected[item] = checked }
                    .setNegativeButton("取消", null).setPositiveButton("保存所选") { _, _ ->
                        val additions = group.domains.filterIndexed { i, item -> selected[i] && item.domain !in existing }
                            .joinToString("\n") { it.domain }
                        if (additions.isEmpty()) { toast("没有新增规则，所选条目已存在或未勾选"); return@setPositiveButton }
                        val result = WhitelistRuleExpander.mergeAndExpand(actions.rules(targetMode), additions)
                        actions.saveRules(targetMode, result.rulesText)
                        customSelected = true; refreshRules(); toast("已新增 ${result.addedCount} 条，重新连接后生效")
                    }.show()
            }.setNegativeButton("关闭", null).show()
    }

    private fun showDiagnostics() {
        val manager = activity.getSystemService(ConnectivityManager::class.java)
        val snapshot = buildString {
            appendLine("应用状态：${titleView.text}"); appendLine("线路：${selectedSite.name}"); appendLine("模式：${currentMode.label}")
            appendLine("引擎：${OpenConnectInfo.versionSummary()}"); appendLine("Android：${Build.VERSION.RELEASE} / API ${Build.VERSION.SDK_INT}")
            appendLine("统计：VPN 隧道流量，不含直连流量"); appendLine("分流：内置及自定义白名单，国家 IP 库未参与路由")
            val vpn = manager.allNetworks.filter { manager.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true }
            if (vpn.isEmpty()) appendLine("系统 VPN：无活动接口")
            vpn.forEach { network ->
                val properties = manager.getLinkProperties(network)
                appendLine("系统 VPN 接口：${properties?.interfaceName ?: "未知"}")
                appendLine("地址：${properties?.linkAddresses?.joinToString() ?: "未知"}")
                appendLine("DNS：${properties?.dnsServers?.joinToString { it.hostAddress.orEmpty() } ?: "未知"}")
                appendLine("路由数量：${properties?.routes?.size ?: 0}")
            }
            appendLine("最近状态：${ClientPreferences(activity).load().lastMessage.ifBlank { "暂无" }}")
            append("以上为本机当前系统快照。")
        }
        showTextDialog("连接诊断", snapshot, "复制摘要") { copy("diagnostics", snapshot) }
    }

    fun recordEvent(update: VpnStatusUpdate) {
        if (update.state == AnyConnectVpnService.STATE_STATS) return
        val key = "${update.state}:${update.nodeName}:${update.message}"
        if (key == lastEvent) return
        lastEvent = key
        val time = SimpleDateFormat("HH:mm:ss", Locale.getDefault()).format(Date())
        events.addLast("$time  ${update.nodeName}\n${update.message}" to (update.state == AnyConnectVpnService.STATE_FAILED))
        while (events.size > 100) events.removeFirst()
    }

    private fun showLogs() {
        val entries = events.toList()
        val card = column().apply { setPadding(dp(20), 0, dp(20), dp(14)) }
        card.addView(text("仅记录本次界面收到的连接状态；不包含认证原始日志。", 12f).apply { setTextColor(MUTED) })
        val output = text("", 13f).apply { setTextIsSelectable(true) }
        fun render(errorsOnly: Boolean) {
            output.text = entries.filter { !errorsOnly || it.second }.joinToString("\n\n") { it.first }
                .ifBlank { if (errorsOnly) "暂无错误记录" else "暂无状态事件" }
        }
        val tabs = LinearLayout(activity)
        tabs.addView(button("全部") { render(false) }, LinearLayout.LayoutParams(0, dp(48), 1f))
        tabs.addView(button("错误") { render(true) }, LinearLayout.LayoutParams(0, dp(48), 1f))
        card.addView(tabs); card.addView(output, top(12)); render(false)
        AlertDialog.Builder(activity).setTitle("运行日志").setView(ScrollView(activity).apply { addView(card) }).setPositiveButton("关闭", null).show()
    }

    private fun showRecharge() {
        val content = activity.assets.open("recharge.txt").bufferedReader().use { it.readText() }
        showTextDialog("充值说明", content + "\n\n套餐信息沿用电脑端说明，购买前请以服务网站实际信息为准。", "复制注册链接") {
            copy("signup", "https://vip90123.com/signup")
        }
    }

    private fun showBackgroundHelp() {
        showTextDialog("后台运行", "连接通过 Android 前台 VPN 服务维持。请允许通知，便于查看状态和断开连接。\n\n如系统限制后台运行，可在应用信息中检查电池设置。\n\n始终开启 VPN 可在系统 VPN 设置中配置。当前应用没有独立的开机自启开关。", "应用信息") {
            activity.startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:${activity.packageName}")))
        }
    }

    fun showTextDialog(title: String, content: String, action: String? = null, onAction: (() -> Unit)? = null) {
        val body = text(content).apply { setPadding(dp(20), dp(12), dp(20), dp(12)); setTextIsSelectable(true) }
        val builder = AlertDialog.Builder(activity).setTitle(title).setView(ScrollView(activity).apply { addView(body) }).setPositiveButton("关闭", null)
        if (action != null) builder.setNeutralButton(action) { _, _ -> onAction?.invoke() }
        builder.show()
    }

    private fun allowChange(): Boolean {
        if (!actions.isSmartRunning()) return true
        toast("智能选线进行中，请先取消并等待恢复完成"); return false
    }

    private fun copy(label: String, value: String) {
        activity.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText(label, value)); toast("已复制")
    }

    private fun page(build: (LinearLayout) -> Unit): View = ScrollView(activity).apply {
        isFillViewport = true
        val content = column().apply { setPadding(dp(24), dp(20), dp(24), dp(24)) }
        build(content); addView(content, ViewGroup.LayoutParams(-1, -2))
    }
    private fun column() = LinearLayout(activity).apply { orientation = LinearLayout.VERTICAL }
    private fun text(value: String, size: Float = 14f, bold: Boolean = false) = TextView(activity).apply {
        text = value; textSize = size; setTextColor(INK); if (bold) typeface = Typeface.DEFAULT_BOLD
    }
    private fun button(value: String, primary: Boolean = false, click: () -> Unit) = Button(activity).apply {
        text = value; textSize = 14f; isAllCaps = false; minHeight = dp(48); minimumHeight = dp(48)
        stateListAnimator = null; elevation = 0f
        setPadding(dp(10), dp(6), dp(10), dp(6)); setTextColor(if (primary) 0xFFFFFFFF.toInt() else INK)
        background = rounded(if (primary) PRIMARY else BACKGROUND, 14, if (primary) 0 else LINE)
        setOnClickListener { click() }
    }
    private fun select(button: Button, selected: Boolean) {
        button.isSelected = selected; button.setTextColor(if (selected) PRIMARY else MUTED)
        button.background = rounded(if (selected) MINT else BACKGROUND, 12)
        button.typeface = if (selected) Typeface.DEFAULT_BOLD else Typeface.DEFAULT
    }
    private fun row(title: String, hint: String, click: () -> Unit) = column().apply {
        setPadding(0, dp(15), 0, dp(15)); minimumHeight = dp(64); isClickable = true; isFocusable = true
        contentDescription = "$title，$hint"; setOnClickListener { click() }
        addView(text("$title  ›", 16f)); addView(text(hint, 12f).apply { setTextColor(MUTED); setPadding(0, dp(5), 0, 0) })
    }
    private fun EditText.fieldStyle() {
        textSize = 16f; setTextColor(INK); setHintTextColor(MUTED)
        background = rounded(BACKGROUND, 14, LINE); setPadding(dp(14), 0, dp(14), 0)
    }
    private fun rounded(color: Int, radius: Int, stroke: Int = 0) = GradientDrawable().apply {
        setColor(color); cornerRadius = dp(radius).toFloat(); if (stroke != 0) setStroke(dp(1), stroke)
    }
    private fun width() = LinearLayout.LayoutParams(-1, -2)
    private fun top(value: Int) = width().apply { topMargin = dp(value) }
    private fun field() = LinearLayout.LayoutParams(-1, dp(52)).apply { topMargin = dp(10) }
    private fun dp(value: Int) = (activity.resources.displayMetrics.density * value).toInt()
    private fun toast(value: String) = Toast.makeText(activity, value, Toast.LENGTH_SHORT).show()
    private fun formatSpeed(bytes: Long): String {
        val value = bytes.coerceAtLeast(0L).toDouble()
        return when {
            value >= 1024 * 1024 -> String.format(Locale.getDefault(), "%.2f MB/s", value / 1024 / 1024)
            value >= 1024 -> String.format(Locale.getDefault(), "%.1f KB/s", value / 1024)
            else -> "${value.toLong()} B/s"
        }
    }

    companion object {
        private val BACKGROUND = 0xFFFFFEF8.toInt()
        private val INK = 0xFF0D4238.toInt()
        private val PRIMARY = 0xFF0D87A1.toInt()
        private val MUTED = 0xFF6D7D85.toInt()
        private val MINT = 0xFFF0F9F5.toInt()
        private val LINE = 0xFFDCE5DF.toInt()
    }
}
