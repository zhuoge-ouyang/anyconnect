package com.msitools.anyconnectmobile.ui

import android.app.Activity
import android.app.AlertDialog
import android.app.Dialog
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.content.res.ColorStateList
import android.graphics.Typeface
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.StateListDrawable
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.text.Editable
import android.text.InputType
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.TextWatcher
import android.text.method.PasswordTransformationMethod
import android.text.style.AbsoluteSizeSpan
import android.text.style.ForegroundColorSpan
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.Window
import android.view.WindowInsets
import android.widget.BaseAdapter
import android.widget.Button
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ListView
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import com.msitools.anyconnectmobile.R
import com.msitools.anyconnectmobile.core.BuiltInWhitelist
import com.msitools.anyconnectmobile.core.ClientPreferences
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.RuleInputValidator
import com.msitools.anyconnectmobile.core.SmartSelectionController
import com.msitools.anyconnectmobile.core.SmartSelectionPolicy
import com.msitools.anyconnectmobile.core.VpnSite
import com.msitools.anyconnectmobile.core.WhitelistRuleExpander
import com.msitools.anyconnectmobile.core.WebsiteRuleGroups
import com.msitools.anyconnectmobile.service.OpenConnectInfo
import com.msitools.anyconnectmobile.service.VpnState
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
        fun exit()
    }

    /** 已确认的账户；登录框里的草稿要等点了“连接”才写到这里。 */
    var username = ""
    var password = ""

    // 连接页
    private lateinit var titleView: TextView
    private lateinit var hintView: TextView
    private lateinit var nodeView: TextView
    private lateinit var modeHint: TextView
    private lateinit var connectButton: Button
    private lateinit var progressBar: ProgressBar
    private lateinit var progressLabel: TextView
    private lateinit var trafficChart: TrafficChartView
    private lateinit var downloadView: TextView
    private lateinit var uploadView: TextView
    private lateinit var modeButtons: List<Button>
    private lateinit var statusView: TextView

    // 规则页
    private lateinit var ruleModeButtons: List<Button>
    private lateinit var ruleTitle: TextView
    private lateinit var ruleHint: TextView
    private lateinit var ruleTabs: List<Button>
    private lateinit var ruleSearch: EditText
    private lateinit var ruleCount: TextView
    private lateinit var ruleEmpty: TextView
    private val ruleAdapter = RuleAdapter()
    private var ruleMode = ConnectionMode.DOMESTIC_DIRECT
    private var customSelected = false

    // 设置页
    private lateinit var smartSelectButton: Button
    private lateinit var restoreNormalButton: Button
    private var smartRunning = false
    private var canRestoreNormal = false

    private lateinit var pageHost: FrameLayout
    private lateinit var navigation: LinearLayout
    private val pages = arrayOfNulls<View>(3)
    private var activePage = PAGE_CONNECTION
    private var selectedSite = sites.first()
    private var currentMode = ConnectionMode.DOMESTIC_DIRECT
    private var connected = false
    private var connecting = false
    private var loginDialog: Dialog? = null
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
        pageHost = FrameLayout(activity)
        root.addView(pageHost, LinearLayout.LayoutParams(-1, 0, 1f))
        navigation = LinearLayout(activity).apply {
            setPadding(dp(14), dp(8), dp(14), dp(8))
            background = rounded(BACKGROUND, 0, LINE)
            listOf("连接", "分流规则", "设置").forEachIndexed { index, value ->
                addView(tab(value) { showPage(index) }, LinearLayout.LayoutParams(0, dp(52), 1f))
            }
        }
        root.addView(navigation, width())
        showPage(PAGE_CONNECTION)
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
                username.isBlank() || password.isEmpty() -> showLogin()
                else -> actions.connect()
            }
        }
        content.addView(connectButton, LinearLayout.LayoutParams(-1, dp(54)))
        progressBar = ProgressBar(activity, null, android.R.attr.progressBarStyleHorizontal).apply {
            max = 100; visibility = View.GONE
            progressTintList = ColorStateList.valueOf(PRIMARY)
            progressBackgroundTintList = ColorStateList.valueOf(MINT)
        }
        content.addView(progressBar, LinearLayout.LayoutParams(-1, dp(4)).apply { topMargin = dp(8) })
        progressLabel = text("", 12f).apply { visibility = View.GONE; setTextColor(MUTED) }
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
        modeButtons = ConnectionMode.entries.map { mode ->
            tab(mode.label) { confirmMode(mode) }.also { modes.addView(it, LinearLayout.LayoutParams(0, dp(48), 1f)) }
        }
        content.addView(modes, top(10))
        statusView = text("选择线路，连接 VPN。", 12f).apply { setTextColor(MUTED); setTextIsSelectable(true) }
        content.addView(statusView, top(14))
    }

    /** 规则最多上百条，用列表复用行；页头页脚随列表一起滚动，外观和普通页面一致。 */
    private fun rulesPage(): View {
        val header = column().apply { setPadding(dp(24), dp(20), dp(24), dp(0)) }
        header.addView(text("分流规则", 28f, true))
        header.addView(text("把例外留在这里，连接页保持简单。").apply { setTextColor(MUTED) }, top(8))
        val modes = LinearLayout(activity)
        ruleModeButtons = ConnectionMode.entries.map { mode ->
            tab(mode.label) { ruleMode = mode; refreshRules() }.also { modes.addView(it, LinearLayout.LayoutParams(0, dp(48), 1f)) }
        }
        header.addView(modes, top(20))
        ruleTitle = text("", 17f, true); ruleHint = text("", 13f).apply { setTextColor(MUTED) }
        header.addView(ruleTitle, top(20)); header.addView(ruleHint, top(6))
        ruleSearch = EditText(activity).apply {
            hint = "搜索域名、网址或 IP"; setSingleLine(true); fieldStyle(); inputType = InputType.TYPE_CLASS_TEXT
            addTextChangedListener(object : TextWatcher {
                override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
                override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) { refreshRules() }
                override fun afterTextChanged(s: Editable?) = Unit
            })
        }
        header.addView(ruleSearch, field())
        val tabs = LinearLayout(activity)
        ruleTabs = listOf("内置规则", "自定义").mapIndexed { index, value ->
            tab(value) { customSelected = index == 1; refreshRules() }.also { tabs.addView(it, LinearLayout.LayoutParams(0, dp(48), 1f)) }
        }
        header.addView(tabs, top(14))
        header.addView(button("＋ 添加规则", true) { addRules() }, field())
        header.addView(button("网站规则组 · 查看关联域名") { showWebsiteGroups() }, field())
        ruleCount = text("", 12f).apply { setTextColor(MUTED) }
        header.addView(ruleCount, top(12))
        ruleEmpty = text("")
        header.addView(ruleEmpty, top(20))
        val footer = text("内置规则只读。修改自定义规则后，重新连接生效。", 12f).apply {
            setTextColor(MUTED); setPadding(dp(24), dp(14), dp(24), dp(24))
        }
        return ListView(activity).apply {
            divider = null
            itemsCanFocus = true
            // 页头里有输入框，焦点要先让给它。
            descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
            addHeaderView(header, null, false)
            addFooterView(footer, null, false)
            adapter = ruleAdapter
        }
    }

    private fun settingsPage(): View = page { content ->
        content.addView(text("设置", 28f, true))
        content.addView(text("常用功能，轻松找到。").apply { setTextColor(MUTED) }, top(8))
        content.addView(text("线路与账户", 13f, true), top(24))
        smartSelectButton = button("") { actions.smartSelection() }
        restoreNormalButton = button("恢复常用线路") { actions.restoreNormal() }
        content.addView(smartSelectButton, field()); content.addView(restoreNormalButton, field())
        content.addView(row("账户", "修改登录账号") { showLogin() }, top(5))
        content.addView(text("连接与维护", 13f, true), top(24))
        content.addView(row("连接诊断", "当前接口、地址、DNS 和路由") { showDiagnostics() }, width())
        content.addView(row("运行日志", "本次界面收到的状态事件") { showLogs() }, width())
        content.addView(row("后台运行", "通知、电池与始终开启 VPN") { showBackgroundHelp() }, width())
        content.addView(text("帮助", 13f, true), top(24))
        content.addView(row("充值说明", "注册与购买说明") { showRecharge() }, width())
        content.addView(row("联系作者", "微信 ${activity.getString(R.string.contact_value)}") { showContact() }, width())
        content.addView(text("分流守卫 · ${activity.packageManager.getPackageInfo(activity.packageName, 0).versionName}", 12f).apply { setTextColor(MUTED) }, top(24))
        content.addView(button("断开并退出") {
            if (!allowChange()) return@button
            AlertDialog.Builder(activity).setTitle("断开并退出？").setMessage("VPN 将断开，应用将退出。")
                .setNegativeButton("取消", null).setPositiveButton("退出") { _, _ -> actions.exit() }.show()
        }, field())
    }

    /** 页面第一次打开时才创建，启动时只建连接页。 */
    fun showPage(index: Int) {
        activePage = index
        val shown = pages[index] ?: when (index) {
            PAGE_CONNECTION -> connectionPage()
            PAGE_RULES -> rulesPage()
            else -> settingsPage()
        }.also { pages[index] = it; pageHost.addView(it) }
        pages.forEach { it?.visibility = if (it === shown) View.VISIBLE else View.GONE }
        for (i in 0 until navigation.childCount) select(navigation.getChildAt(i) as Button, i == index)
        if (index == PAGE_RULES) refreshRules()
        if (index == PAGE_SETTINGS) renderSmart(smartRunning, canRestoreNormal)
    }

    fun backToConnection(): Boolean {
        if (activePage == PAGE_CONNECTION) return false
        showPage(PAGE_CONNECTION); return true
    }

    fun render(site: VpnSite, mode: ConnectionMode, isConnected: Boolean, isConnecting: Boolean) {
        val justConnected = isConnected && !isConnecting && (!connected || connecting)
        selectedSite = site; currentMode = mode; connected = isConnected; connecting = isConnecting
        titleView.show(when { connecting -> "连接中…"; connected -> "已连接"; else -> "未连接" })
        hintView.show(when { connecting -> "正在建立安全连接"; connected -> "网络连接，安心守护"; else -> "连接后，安心访问" })
        nodeView.show(site.name)
        connectButton.show(when { connecting -> "取消连接"; connected -> "断开连接"; else -> "连接 VPN" })
        modeHint.show(mode.flowHint)
        modeButtons.forEachIndexed { i, b -> select(b, ConnectionMode.entries[i] == mode) }
        if (justConnected) loginDialog?.dismiss()
        if (!connected && !connecting) { trafficChart.reset(); showSpeed(0, 0) }
    }

    fun showStatus(message: String) = statusView.show(message)

    /** 到 100 只留文字，用来说明失败原因。 */
    fun showProgress(value: Int, label: String) {
        progressBar.visibility = if (value >= 100) View.GONE else View.VISIBLE
        progressBar.progress = value
        progressLabel.visibility = View.VISIBLE
        progressLabel.show(label)
    }

    fun hideProgress() {
        progressBar.visibility = View.GONE
        progressLabel.visibility = View.GONE
    }

    fun updateSpeed(rxBps: Long, txBps: Long) {
        if (!connected) return
        showSpeed(rxBps, txBps)
        trafficChart.record(rxBps, txBps)
    }

    private fun showSpeed(rxBps: Long, txBps: Long) {
        downloadView.show("↓ 下载\n${formatSpeed(rxBps)}")
        uploadView.show("↑ 上传\n${formatSpeed(txBps)}")
    }

    fun renderSmart(running: Boolean, canRestore: Boolean) {
        smartRunning = running; canRestoreNormal = canRestore
        if (pages[PAGE_SETTINGS] == null) return
        smartSelectButton.show(if (running) "取消智能选线" else "ChatGPT / Codex 智能选线")
        restoreNormalButton.visibility = if (canRestore && !running) View.VISIBLE else View.GONE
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
        AlertDialog.Builder(activity).setTitle("切换为${mode.label}？")
            .setMessage(mode.flowHint + if (connected || connecting) "。\n当前连接将短暂中断并重新建立。" else "。\n下次连接生效。")
            .setNegativeButton("取消", null).setPositiveButton("切换") { _, _ -> actions.changeMode(mode) }.show()
    }

    fun showLogin() {
        if (!allowChange()) return
        val usernameField = accountField("用户名", username)
        val passwordField = accountField("密码", password).apply {
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            transformationMethod = PasswordTransformationMethod.getInstance()
        }
        val card = column().apply { setPadding(dp(20), dp(8), dp(20), dp(8)) }
        card.addView(text("使用 VPN 服务账号登录"))
        card.addView(usernameField, field()); card.addView(passwordField, field())
        card.addView(text("沿用现有客户端的账户保存方式。", 12f).apply { setTextColor(MUTED) }, top(10))
        loginDialog = AlertDialog.Builder(activity).setTitle("账户登录").setView(card)
            .setNegativeButton("取消", null).setPositiveButton("连接", null).create().also { dialog ->
                dialog.setOnShowListener {
                    dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
                        if (usernameField.text.isNullOrBlank()) { usernameField.error = "请先输入用户名"; return@setOnClickListener }
                        if (passwordField.text.isNullOrEmpty()) { passwordField.error = "请先输入密码"; return@setOnClickListener }
                        username = usernameField.text.toString(); password = passwordField.text.toString()
                        showPage(PAGE_CONNECTION); actions.connect(); dialog.dismiss()
                    }
                }
                dialog.show()
            }
    }

    private fun accountField(label: String, value: String) = EditText(activity).apply {
        hint = label; setSingleLine(true); inputType = InputType.TYPE_CLASS_TEXT; fieldStyle(); setText(value)
    }

    fun refreshRules() {
        if (pages[PAGE_RULES] == null) return
        ruleTitle.show(ruleMode.ruleTitle)
        ruleHint.show(ruleMode.ruleHint)
        ruleModeButtons.forEachIndexed { i, b -> select(b, ConnectionMode.entries[i] == ruleMode) }
        ruleTabs.forEachIndexed { i, b -> select(b, (i == 1) == customSelected) }
        val all = if (customSelected) customRules() else BuiltInWhitelist.domainsFor(ruleMode)
        val query = ruleSearch.text.toString().trim()
        val filtered = if (query.isEmpty()) all else all.filter { it.contains(query, ignoreCase = true) }
        ruleCount.show("${if (customSelected) "自定义" else "内置"} ${all.size} 条${if (query.isEmpty()) "" else " · 匹配 ${filtered.size} 条"}")
        ruleEmpty.visibility = if (filtered.isEmpty()) View.VISIBLE else View.GONE
        ruleEmpty.show(if (query.isNotEmpty()) "没有匹配的规则" else "暂无自定义规则，添加你的第一个例外。")
        ruleAdapter.show(filtered, customSelected)
    }

    private inner class RuleAdapter : BaseAdapter() {
        private var rules = emptyList<String>()
        private var deletable = false

        fun show(rules: List<String>, deletable: Boolean) {
            this.rules = rules; this.deletable = deletable
            notifyDataSetChanged()
        }

        override fun getCount() = rules.size
        override fun getItem(position: Int) = rules[position]
        override fun getItemId(position: Int) = position.toLong()
        override fun getViewTypeCount() = 2
        override fun getItemViewType(position: Int) = if (deletable) 1 else 0
        override fun areAllItemsEnabled() = false
        override fun isEnabled(position: Int) = false

        override fun getView(position: Int, convertView: View?, parent: ViewGroup): View {
            val line = convertView as LinearLayout? ?: createLine()
            (line.getChildAt(0) as TextView).text = rules[position]
            return line
        }

        private fun createLine() = LinearLayout(activity).apply {
            gravity = Gravity.CENTER_VERTICAL; setPadding(dp(24), dp(8), dp(24), dp(8))
            val label = text("").apply {
                setOnLongClickListener { copy("rule", this.text.toString()); true }
            }
            addView(label, LinearLayout.LayoutParams(0, -2, 1f))
            if (deletable) {
                addView(button("删除") { confirmDelete(label.text.toString()) }, LinearLayout.LayoutParams(dp(64), dp(48)))
            } else {
                addView(text("内置", 11f).apply { setTextColor(MUTED) })
            }
        }
    }

    private fun confirmDelete(rule: String) {
        val targetMode = ruleMode
        AlertDialog.Builder(activity).setTitle("删除这条规则？").setMessage(rule).setNegativeButton("取消", null)
            .setPositiveButton("删除") { _, _ ->
                actions.saveRules(targetMode, customRules().filterNot { it == rule }.joinToString("\n"))
                refreshRules(); toast("已删除，重新连接后生效")
            }.show()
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
                if (!addNewRules(targetMode, WhitelistRuleExpander.expand(RuleInputValidator.normalize(raw)))) {
                    input.error = "这些规则已存在"; return@setOnClickListener
                }
                dialog.dismiss()
            }
        }
        dialog.show()
    }

    private fun showWebsiteGroups() {
        val groups = WebsiteRuleGroups.all
        AlertDialog.Builder(activity).setTitle("网站规则组")
            .setItems(groups.map { it.name }.toTypedArray()) { _, index ->
                val group = groups[index]
                val targetMode = ruleMode
                val existing = existingRules(targetMode)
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
                        val chosen = group.domains.filterIndexed { i, _ -> selected[i] }.map { it.domain }
                        if (!addNewRules(targetMode, chosen)) toast("没有新增规则，所选条目已存在或未勾选")
                    }.show()
            }.setNegativeButton("关闭", null).show()
    }

    private fun existingRules(mode: ConnectionMode): Set<String> =
        BuiltInWhitelist.effectiveRules(mode, actions.rules(mode)).toSet()

    /** @return 没有任何新规则时返回 false，不改动已有规则。 */
    private fun addNewRules(mode: ConnectionMode, rules: List<String>): Boolean {
        val existing = existingRules(mode)
        val additions = rules.filterNot { it in existing }
        if (additions.isEmpty()) return false
        val result = WhitelistRuleExpander.mergeAndExpand(actions.rules(mode), additions.joinToString("\n"))
        actions.saveRules(mode, result.rulesText)
        customSelected = true; refreshRules(); toast("已新增 ${result.addedCount} 条，重新连接后生效")
        return true
    }

    @Suppress("DEPRECATION")
    private fun showDiagnostics() {
        val manager = activity.getSystemService(ConnectivityManager::class.java)
        val snapshot = buildString {
            appendLine("应用状态：${titleView.text}"); appendLine("线路：${selectedSite.name}"); appendLine("模式：${currentMode.label}")
            appendLine("引擎：${OpenConnectInfo.versionSummary}"); appendLine("Android：${Build.VERSION.RELEASE} / API ${Build.VERSION.SDK_INT}")
            appendLine("统计：VPN 隧道流量，不含直连流量"); appendLine("分流："+currentMode.flowHint)
            val vpn = manager.allNetworks.filter { manager.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true }
            if (vpn.isEmpty()) appendLine("Android VPN：无活动接口")
            vpn.forEach { network ->
                val properties = manager.getLinkProperties(network)
                appendLine("Android VPN 接口：${properties?.interfaceName ?: "未知"}")
                appendLine("地址：${properties?.linkAddresses?.joinToString() ?: "未知"}")
                appendLine("DNS：${properties?.dnsServers?.joinToString { it.hostAddress.orEmpty() } ?: "未知"}")
                appendLine("路由数量：${properties?.routes?.size ?: 0}")
            }
            appendLine("最近状态：${ClientPreferences(activity).load().lastMessage.ifBlank { "暂无" }}")
            append("此处只显示 Android 环境中的 VPN。使用兼容容器时，请在系统设置中另行核对原生应用的 VPN 连接。")
        }
        showTextDialog("连接诊断", snapshot, "复制摘要") { copy("diagnostics", snapshot) }
    }

    fun recordEvent(update: VpnStatusUpdate) {
        if (update.state == VpnState.STATS) return
        val key = "${update.state}:${update.nodeName}:${update.message}"
        if (key == lastEvent) return
        lastEvent = key
        val time = SimpleDateFormat("HH:mm:ss", Locale.getDefault()).format(Date())
        events.addLast("$time  ${update.nodeName}\n${update.message}" to (update.state == VpnState.FAILED))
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
        showTextDialog("后台运行", "连接通过 Android 前台 VPN 服务维持。请允许通知，便于查看状态。\n\n如系统限制后台运行，可在应用信息中检查电池设置。\n\n始终开启 VPN 可在Android VPN 设置中配置，使用已保存的账号和线路。当前应用没有独立的开机自启开关。", "应用信息") {
            activity.startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:${activity.packageName}")))
        }
    }

    private fun showContact() {
        val contact = activity.getString(R.string.contact_value)
        val qrSize = minOf(activity.resources.displayMetrics.widthPixels - dp(96), dp(320))
        val dialog = cardDialog(0.88f) { card, owner ->
            card.gravity = Gravity.CENTER_HORIZONTAL
            card.addView(text(activity.getString(R.string.contact_title), 24f).apply {
                typeface = Typeface.create(Typeface.SERIF, Typeface.BOLD); gravity = Gravity.CENTER
            }, width())
            card.addView(text(activity.getString(R.string.contact_scan_hint)).apply {
                gravity = Gravity.CENTER; setTextColor(0xFF6B7F55.toInt()); setPadding(0, dp(6), 0, dp(14))
            }, width())
            card.addView(ImageView(activity).apply {
                setImageResource(R.drawable.wechat_contact_qr)
                scaleType = ImageView.ScaleType.CENTER_INSIDE; adjustViewBounds = true
                background = rounded(WHITE, 18, 0xFFDDE8C3.toInt()); setPadding(dp(8), dp(8), dp(8), dp(8))
            }, LinearLayout.LayoutParams(qrSize, qrSize))
            card.addView(text(contact, 18f).apply {
                gravity = Gravity.CENTER; typeface = Typeface.MONOSPACE
                setTextColor(0xFF5C7A3D.toInt()); setPadding(0, dp(12), 0, dp(14))
            }, width())
            card.addView(buttonPair(
                button(activity.getString(R.string.copy_contact), true) {
                    copy("wechat", contact, activity.getString(R.string.contact_copied))
                },
                button(activity.getString(R.string.close)) { owner.dismiss() },
            ), width())
        }
        dialog.window?.setDimAmount(0.28f)
        dialog.show()
    }

    fun askDeepScan(
        metrics: SmartSelectionPolicy.Metrics,
        keep: () -> Unit,
        scan: () -> Unit,
    ): SmartSelectionController.Prompt = AlertDialog.Builder(activity)
        .setTitle("当前线路健康")
        .setMessage(
            "ChatGPT/OpenAI：${metrics.successes}/${metrics.attempts}\n" +
                "中位耗时：${metrics.medianMs} ms，最慢：${metrics.slowestMs} ms\n\n" +
                "是否继续深度检测其他线路？",
        )
        .setCancelable(false)
        .setNegativeButton("保持当前线路") { _, _ -> keep() }
        .setPositiveButton("继续深度检测") { _, _ -> scan() }
        .show().asPrompt()

    fun recommend(
        site: VpnSite,
        metrics: SmartSelectionPolicy.Metrics,
        accept: () -> Unit,
        restore: () -> Unit,
    ): SmartSelectionController.Prompt {
        val countdown = text("", 14f, true).apply { setTextColor(0xFFB88430.toInt()) }
        val dialog = cardDialog(0.9f) { card, _ ->
            card.addView(text("推荐：${site.name}", 22f, true), width())
            card.addView(text(
                "ChatGPT/OpenAI：${metrics.successes}/${metrics.attempts}\n" +
                    "中位：${metrics.medianMs} ms　最慢：${metrics.slowestMs} ms\n" +
                    "出口：${metrics.exitIp} / ${metrics.exitRegion}",
                15f,
            ).apply { setTextColor(MUTED); setPadding(0, dp(12), 0, dp(12)) }, width())
            card.addView(countdown, width())
            card.addView(buttonPair(button("立即采用", true, accept), button("恢复原线路", click = restore)), top(14))
        }
        dialog.setCancelable(false)
        dialog.show()
        return dialog.asPrompt(countdown)
    }

    private fun Dialog.asPrompt(countdown: TextView? = null) = object : SmartSelectionController.Prompt {
        override fun countdown(text: String) { countdown?.show(text) }
        override fun dismiss() = this@asPrompt.dismiss()
    }

    private fun cardDialog(widthFraction: Float, build: (LinearLayout, Dialog) -> Unit) = Dialog(activity).apply {
        requestWindowFeature(Window.FEATURE_NO_TITLE)
        val card = column().apply {
            setPadding(dp(22), dp(22), dp(22), dp(18)); background = rounded(BACKGROUND, 28, WHITE)
        }
        build(card, this)
        setContentView(card)
        window?.setBackgroundDrawable(ColorDrawable(0))
        window?.setLayout((activity.resources.displayMetrics.widthPixels * widthFraction).toInt(), ViewGroup.LayoutParams.WRAP_CONTENT)
    }

    private fun buttonPair(left: Button, right: Button) = LinearLayout(activity).apply {
        addView(left, LinearLayout.LayoutParams(0, dp(50), 1f))
        addView(right, LinearLayout.LayoutParams(0, dp(50), 1f).apply { marginStart = dp(10) })
    }

    private fun showTextDialog(title: String, content: String, action: String? = null, onAction: (() -> Unit)? = null) {
        val body = text(content).apply { setPadding(dp(20), dp(12), dp(20), dp(12)); setTextIsSelectable(true) }
        val builder = AlertDialog.Builder(activity).setTitle(title).setView(ScrollView(activity).apply { addView(body) }).setPositiveButton("关闭", null)
        if (action != null) builder.setNeutralButton(action) { _, _ -> onAction?.invoke() }
        builder.show()
    }

    private fun allowChange(): Boolean {
        if (!actions.isSmartRunning()) return true
        toast("智能选线进行中，请先取消并等待恢复完成"); return false
    }

    private fun copy(label: String, value: String, notice: String = "已复制") {
        activity.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText(label, value)); toast(notice)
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
    /** 内容没变就不重设，避免每秒触发整页重新排版。 */
    private fun TextView.show(value: String) { if (!text.contentEquals(value)) text = value }
    private fun button(value: String, primary: Boolean = false, click: () -> Unit) = Button(activity).apply {
        text = value; textSize = 14f; isAllCaps = false; minHeight = dp(48); minimumHeight = dp(48)
        stateListAnimator = null; elevation = 0f
        setPadding(dp(10), dp(6), dp(10), dp(6)); setTextColor(if (primary) WHITE else INK)
        background = rounded(if (primary) PRIMARY else BACKGROUND, 14, if (primary) 0 else LINE)
        setOnClickListener { click() }
    }
    /** 选中与未选中的样子一次备好，切换时只改状态，不再新建背景。 */
    private fun tab(value: String, click: () -> Unit) = button(value, click = click).apply {
        setTextColor(ColorStateList(arrayOf(intArrayOf(android.R.attr.state_selected), intArrayOf()), intArrayOf(PRIMARY, MUTED)))
        background = StateListDrawable().apply {
            addState(intArrayOf(android.R.attr.state_selected), rounded(MINT, 12))
            addState(intArrayOf(), rounded(BACKGROUND, 12))
        }
        typeface = Typeface.DEFAULT
    }
    private fun select(button: Button, selected: Boolean) {
        if (button.isSelected == selected) return
        button.isSelected = selected
        button.typeface = if (selected) Typeface.DEFAULT_BOLD else Typeface.DEFAULT
    }
    private fun row(title: String, hint: String, click: () -> Unit) = text("").apply {
        setPadding(0, dp(15), 0, dp(15)); minimumHeight = dp(64); isClickable = true; isFocusable = true
        contentDescription = "$title，$hint"; setOnClickListener { click() }
        val label = SpannableStringBuilder()
        label.append("$title  ›", AbsoluteSizeSpan(16, true), Spanned.SPAN_EXCLUSIVE_EXCLUSIVE).append('\n')
        val start = label.length
        label.append(hint)
        label.setSpan(AbsoluteSizeSpan(12, true), start, label.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        label.setSpan(ForegroundColorSpan(MUTED), start, label.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        setLineSpacing(dp(4).toFloat(), 1f)
        text = label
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
        private const val PAGE_CONNECTION = 0
        private const val PAGE_RULES = 1
        private const val PAGE_SETTINGS = 2
        private val BACKGROUND = 0xFFFFFEF8.toInt()
        private val INK = 0xFF0D4238.toInt()
        private val PRIMARY = 0xFF0D87A1.toInt()
        private val MUTED = 0xFF6D7D85.toInt()
        private val MINT = 0xFFF0F9F5.toInt()
        private val LINE = 0xFFDCE5DF.toInt()
        private val WHITE = 0xFFFFFFFF.toInt()
    }
}
