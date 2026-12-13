package com.msitools.anyconnectmobile

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.Instrumentation
import android.content.Intent
import android.graphics.Rect
import android.os.Bundle
import android.os.SystemClock
import android.view.InputDevice
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.accessibility.AccessibilityNodeInfo
import android.view.accessibility.AccessibilityWindowInfo
import android.widget.Button
import android.widget.EditText
import android.widget.TextView
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.msitools.anyconnectmobile.core.BuiltInWhitelist
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.core.VpnSite
import com.msitools.anyconnectmobile.ui.GuardianUi
import com.msitools.anyconnectmobile.ui.TrafficChartView
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import java.util.Locale

/** Run on a fresh, isolated emulator: MainActivity still performs its normal startup lifecycle. */
@RunWith(AndroidJUnit4::class)
class GuardianUiInstrumentedTest {
    private val instrumentation: Instrumentation = InstrumentationRegistry.getInstrumentation()
    private val sites = listOf(
        VpnSite("测试线路 A", "https://ui-a.invalid"),
        VpnSite("测试线路 B", "https://ui-b.invalid"),
    )
    private lateinit var activity: MainActivity
    private lateinit var ui: GuardianUi
    private lateinit var root: View
    private lateinit var actions: FakeActions

    @Before
    fun attachNativePresentationWithIsolatedCallbacks() {
        instrumentation.uiAutomation.apply {
            serviceInfo = serviceInfo.apply {
                flags = flags or AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS or
                    AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS
            }
        }
        val intent = Intent(instrumentation.targetContext, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK)
        activity = instrumentation.startActivitySync(intent) as MainActivity
        instrumentation.runOnMainSync {
            actions = FakeActions()
            ui = GuardianUi(activity, sites, actions)
            root = ui.createView()
            activity.setContentView(root)
            ui.render(sites.first(), ConnectionMode.DOMESTIC_DIRECT, false, false)
        }
        instrumentation.waitForIdleSync()
    }

    @After
    fun closeActivity() {
        if (::activity.isInitialized) {
            instrumentation.runOnMainSync { activity.finish() }
            instrumentation.waitForIdleSync()
        }
    }

    @Test
    fun navigatesAllThreePagesAndReturnsToConnection() {
        onMain { assertTrue(hasText("未连接")) }
        clickButton("分流规则")
        onMain { assertTrue(hasText("内置规则")); assertFalse(hasText("未连接")) }
        clickButton("设置")
        onMain {
            assertTrue(hasText("连接与维护"))
            assertTrue(ui.backToConnection())
            assertTrue(hasText("未连接"))
            assertFalse(ui.backToConnection())
        }
        clickButton("分流规则")
        clickButton("连接")
        onMain { assertTrue(hasText("未连接")) }
    }

    @Test
    fun validatesLoginWithoutCallingTheVpnController() {
        onMain { ui.showLogin() }
        clickDialogText("连接")
        assertNotNull(waitForNode {
            it.hintText?.toString() == "用户名" && !it.error.isNullOrEmpty()
        }.error)
        onMain {
            assertEquals(0, actions.connectCalls)
            assertEquals("", ui.username)
        }
        setDialogInput("isolated-ui-user", "用户名")
        clickDialogText("连接")
        assertNotNull(waitForNode {
            it.hintText?.toString() == "密码" && !it.error.isNullOrEmpty()
        }.error)
        onMain {
            assertEquals(0, actions.connectCalls)
            assertEquals("", ui.username)
            assertEquals("", ui.password)
        }
        setDialogInput("isolated-ui-password", "密码")
        clickDialogText("连接")
        onMain {
            assertEquals(1, actions.connectCalls)
            assertEquals("isolated-ui-user", ui.username)
            assertEquals("isolated-ui-password", ui.password)
        }
    }

    @Test
    fun cancellingLoginLeavesTheBackingAccountUnchanged() {
        onMain {
            ui.username = "existing-ui-user"
            ui.password = "existing-ui-password"
            ui.showLogin()
        }
        setDialogInput("uncommitted-ui-user", "用户名")
        setDialogInput("uncommitted-ui-password", "密码")
        clickDialogText("取消")
        onMain {
            assertEquals("existing-ui-user", ui.username)
            assertEquals("existing-ui-password", ui.password)
            assertEquals(0, actions.connectCalls)
        }
    }

    @Test
    fun repeatedConnectedStatusPreservesAccountEditingAndTraffic() {
        onMain {
            ui.render(sites.first(), ConnectionMode.DOMESTIC_DIRECT, true, false)
            ui.updateSpeed(2_048L, 1_024L)
            ui.showLogin()
        }
        waitForNode { it.text?.toString() == "账户登录" }
        setDialogInput("draft-during-stats", "用户名")
        onMain { ui.render(sites.first(), ConnectionMode.DOMESTIC_DIRECT, true, false) }
        settleAccessibility()
        assertNotNull(waitForNode { it.text?.toString() == "账户登录" })
        assertEquals("draft-during-stats", waitForNode { it.hintText?.toString() == "用户名" }.text.toString())
        onMain {
            assertTrue(hasText("↓ 下载\n${String.format(Locale.getDefault(), "%.1f KB/s", 2.0)}"))
            val chart = visibleViews().filterIsInstance<TrafficChartView>().single()
            assertTrue(chart.contentDescription.toString().contains("1 个采样点"))
        }
        clickDialogText("取消")
    }

    @Test
    fun keepsBuiltInRulesReadOnlyAndValidatesAddingAndDeletingCustomRules() {
        clickButton("分流规则")
        onMain {
            assertTrue(visibleViews().filterIsInstance<Button>().none { it.text.toString() == "删除" })
            searchInput().setText("no-match-ui-fixture.invalid")
            assertTrue(hasText("没有匹配的规则"))
            searchInput().setText("")
        }
        clickButton("＋ 添加规则")
        setDialogInput("256.1.1.1/99")
        clickDialogText("解析并保存")
        onMain { assertEquals(0, actions.saveCalls) }
        assertNotNull(waitForNode {
            it.className?.toString() == EditText::class.java.name && !it.error.isNullOrEmpty()
        }.error)
        setDialogInput("guardian-ui-fixture.invalid")
        clickDialogText("解析并保存")
        onMain {
            assertEquals(1, actions.saveCalls)
            assertEquals("guardian-ui-fixture.invalid", actions.rules(ConnectionMode.DOMESTIC_DIRECT))
            assertTrue(hasText("guardian-ui-fixture.invalid"))
        }
        clickButton("删除")
        onMain { assertEquals(1, actions.saveCalls) }
        clickDialogText("取消")
        onMain { assertEquals(1, actions.saveCalls) }
        clickButton("删除")
        clickDialogText("删除")
        onMain {
            assertEquals(2, actions.saveCalls)
            assertEquals("", actions.rules(ConnectionMode.DOMESTIC_DIRECT))
            assertTrue(hasText("暂无自定义规则，添加你的第一个例外。"))
        }
    }

    /** 规则有上百条，屏幕上只允许存在看得见的那几行；打字时输入框不能丢焦点。 */
    @Test
    fun longRuleListsReuseRowsAndKeepSearchFocus() {
        clickButton("分流规则")
        clickButton(ConnectionMode.FOREIGN_DIRECT.label)
        onMain {
            assertTrue(hasText("内置 ${BuiltInWhitelist.domesticDirectDomains.size} 条"))
            assertTrue("too many live views: ${viewTree(root).size}", viewTree(root).size < 120)
        }
        lateinit var search: EditText
        onMain {
            search = searchInput()
            assertTrue(search.requestFocus())
        }
        instrumentation.sendStringSync("alibaba")
        instrumentation.waitForIdleSync()
        onMain {
            assertEquals("alibaba", search.text.toString())
            assertTrue("search lost focus while filtering", search.isFocused)
            assertTrue(hasText("内置 ${BuiltInWhitelist.domesticDirectDomains.size} 条 · 匹配 3 条"))
            assertTrue(hasText("alibaba.com"))
            assertFalse(hasText("baidu.com"))
        }
    }

    @Test
    fun buildsPagesOnlyWhenTheyAreOpened() {
        onMain { assertFalse(viewTree(root).filterIsInstance<TextView>().any { it.text.toString() == "连接与维护" }) }
        onMain { ui.renderSmart(running = true, canRestore = true) }
        clickButton("设置")
        onMain {
            assertTrue(hasText("取消智能选线"))
            assertFalse(hasText("恢复常用线路"))
            ui.renderSmart(running = false, canRestore = true)
            assertTrue(hasText("ChatGPT / Codex 智能选线"))
            assertTrue(hasText("恢复常用线路"))
        }
    }

    @Test
    fun changesSiteAndModeOnlyAfterConfirmation() {
        onMain { ui.chooseSite() }
        clickDialogText(sites[1].name)
        onMain { assertNull(actions.changedSite) }
        clickDialogText("取消")
        onMain { assertNull(actions.changedSite) }
        onMain { ui.chooseSite() }
        clickDialogText(sites[1].name)
        clickDialogText("确认")
        onMain { assertEquals(sites[1], actions.changedSite) }

        clickButton(ConnectionMode.FOREIGN_DIRECT.label)
        onMain { assertNull(actions.changedMode) }
        clickDialogText("取消")
        onMain { assertNull(actions.changedMode) }
        clickButton(ConnectionMode.FOREIGN_DIRECT.label)
        clickDialogText("切换")
        onMain { assertEquals(ConnectionMode.FOREIGN_DIRECT, actions.changedMode) }
    }

    @Test
    fun preventsSiteAndLoginChangesDuringSmartSelection() {
        onMain {
            actions.smartBusy = true
            ui.chooseSite()
            ui.showLogin()
            assertNull(actions.changedSite)
            assertEquals(0, actions.connectCalls)
        }
        instrumentation.waitForIdleSync()
        val nodes = applicationAccessibilityViews()
        assertFalse(nodes.any { it.text?.toString() in listOf("选择线路", "账户登录") })
    }

    @Test
    fun rendersMeasuredTrafficAndClearsItOnDisconnect() {
        onMain {
            ui.render(sites[1], ConnectionMode.FOREIGN_DIRECT, true, false)
            assertTrue(hasText("已连接"))
            assertTrue(hasText(sites[1].name))
            assertTrue(hasText("默认走 VPN，白名单直连"))
            ui.updateSpeed(1_536L, 2_048L)
            assertTrue(hasText("↓ 下载\n${String.format(Locale.getDefault(), "%.1f KB/s", 1.5)}"))
            assertTrue(hasText("↑ 上传\n${String.format(Locale.getDefault(), "%.1f KB/s", 2.0)}"))
            val chart = visibleViews().filterIsInstance<TrafficChartView>().single()
            assertTrue(chart.contentDescription.toString().contains("1 个采样点"))
            ui.render(sites[1], ConnectionMode.FOREIGN_DIRECT, false, false)
            assertTrue(hasText("未连接"))
            assertTrue(hasText("↓ 下载\n0 B/s"))
            assertTrue(hasText("↑ 上传\n0 B/s"))
            assertTrue(chart.contentDescription.toString().contains("暂无数据"))
            ui.render(sites[1], ConnectionMode.FOREIGN_DIRECT, true, false)
        }
        clickButton("断开连接")
        onMain { assertEquals(1, actions.disconnectCalls) }
        onMain { ui.render(sites[1], ConnectionMode.FOREIGN_DIRECT, false, true) }
        clickButton("取消连接")
        onMain { assertEquals(2, actions.disconnectCalls) }
    }

    private fun onMain(action: () -> Unit) {
        instrumentation.runOnMainSync { action() }
        instrumentation.waitForIdleSync()
    }

    private fun clickButton(text: String) = onMain {
        val button = visibleViews().filterIsInstance<Button>().single { it.text.toString() == text }
        assertTrue("Cannot click $text", button.performClick())
    }

    private fun searchInput(): EditText = visibleViews().filterIsInstance<EditText>()
        .single { it.hint?.toString() == "搜索域名、网址或 IP" }

    private fun hasText(text: String): Boolean = visibleViews().filterIsInstance<TextView>().any { it.text.toString() == text }

    private fun visibleViews(): List<View> = viewTree(root).filter { it.isShown }

    private fun viewTree(view: View): List<View> = listOf(view) + if (view is ViewGroup) {
        (0 until view.childCount).flatMap { viewTree(view.getChildAt(it)) }
    } else emptyList()

    private fun clickDialogText(text: String) {
        val node = waitForNode(::topApplicationWindowViews) {
            it.text?.toString() == text && it.isVisibleToUser
        }
        assertEquals(activity.packageName, node.packageName?.toString())
        val bounds = Rect().also(node::getBoundsInScreen)
        assertFalse("Dialog item $text has no visible bounds", bounds.isEmpty)
        val downAt = SystemClock.uptimeMillis()
        val down = MotionEvent.obtain(downAt, downAt, MotionEvent.ACTION_DOWN,
            bounds.exactCenterX(), bounds.exactCenterY(), 0).apply { source = InputDevice.SOURCE_TOUCHSCREEN }
        try {
            assertTrue("Cannot press dialog item $text", instrumentation.uiAutomation.injectInputEvent(down, true))
        } finally {
            down.recycle()
        }
        val up = MotionEvent.obtain(downAt, SystemClock.uptimeMillis(), MotionEvent.ACTION_UP,
            bounds.exactCenterX(), bounds.exactCenterY(), 0).apply { source = InputDevice.SOURCE_TOUCHSCREEN }
        try {
            assertTrue("Cannot release dialog item $text", instrumentation.uiAutomation.injectInputEvent(up, true))
        } finally {
            up.recycle()
        }
        settleAccessibility()
    }

    private fun setDialogInput(text: String, hint: String? = null) {
        val node = waitForNode {
            it.className?.toString() == EditText::class.java.name && (hint == null || it.hintText?.toString() == hint)
        }
        val arguments = Bundle().apply {
            putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text)
        }
        assertTrue(node.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, arguments))
        settleAccessibility()
    }

    private fun settleAccessibility() {
        instrumentation.waitForIdleSync()
        instrumentation.uiAutomation.waitForIdle(100L, 5_000L)
    }

    private fun waitForNode(
        views: () -> List<AccessibilityNodeInfo> = ::applicationAccessibilityViews,
        predicate: (AccessibilityNodeInfo) -> Boolean,
    ): AccessibilityNodeInfo {
        val deadline = SystemClock.elapsedRealtime() + 5_000L
        while (SystemClock.elapsedRealtime() < deadline) {
            views().firstOrNull(predicate)?.let { return it }
            SystemClock.sleep(40L)
        }
        val summary = views().filter {
            !it.text.isNullOrEmpty() || !it.hintText.isNullOrEmpty()
        }.take(60).joinToString("\n") {
            "${it.className}: text=${if (it.isPassword) "<password>" else it.text}; hint=${it.hintText}; clickable=${it.isClickable}"
        }
        throw AssertionError("Native dialog accessibility node was not found. Application windows:\n$summary")
    }

    private fun applicationAccessibilityViews(): List<AccessibilityNodeInfo> = instrumentation.uiAutomation.windows
        .sortedByDescending { it.layer }
        .mapNotNull { it.root?.takeIf { root -> root.refresh() } }
        .flatMap(::accessibilityViews)
        .filter { it.packageName?.toString() == activity.packageName }

    private fun topApplicationWindowViews(): List<AccessibilityNodeInfo> = instrumentation.uiAutomation.windows
        .filter { it.type == AccessibilityWindowInfo.TYPE_APPLICATION }
        .sortedByDescending { it.layer }
        .mapNotNull { it.root?.takeIf { root -> root.refresh() } }
        .map(::accessibilityViews)
        .firstOrNull { nodes ->
            nodes.any { it.packageName?.toString() == activity.packageName } &&
                nodes.any { it.viewIdResourceName == "android:id/alertTitle" }
        }
        ?.filter { it.packageName?.toString() == activity.packageName }.orEmpty()

    private fun accessibilityViews(rootNode: AccessibilityNodeInfo?): List<AccessibilityNodeInfo> =
        if (rootNode == null) emptyList() else listOf(rootNode) +
            (0 until rootNode.childCount).flatMap { accessibilityViews(rootNode.getChild(it)) }

    private class FakeActions : GuardianUi.Actions {
        var connectCalls = 0
        var disconnectCalls = 0
        var saveCalls = 0
        var changedSite: VpnSite? = null
        var changedMode: ConnectionMode? = null
        var smartBusy = false
        private val savedRules = mutableMapOf<ConnectionMode, String>()

        override fun connect() { connectCalls += 1 }
        override fun disconnect() { disconnectCalls += 1 }
        override fun changeSite(site: VpnSite) { changedSite = site }
        override fun changeMode(mode: ConnectionMode) { changedMode = mode }
        override fun smartSelection() = Unit
        override fun restoreNormal() = Unit
        override fun isSmartRunning() = smartBusy
        override fun rules(mode: ConnectionMode) = savedRules[mode].orEmpty()
        override fun saveRules(mode: ConnectionMode, text: String) { saveCalls += 1; savedRules[mode] = text }
        override fun exit() = Unit
    }
}
