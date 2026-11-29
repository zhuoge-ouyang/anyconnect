package com.msitools.anyconnectmobile

import android.accessibilityservice.AccessibilityServiceInfo
import android.content.Intent
import android.os.SystemClock
import android.view.View
import android.view.ViewGroup
import android.view.accessibility.AccessibilityNodeInfo
import android.widget.Button
import android.widget.TextView
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.msitools.anyconnectmobile.core.ClientPreferences
import com.msitools.anyconnectmobile.core.ConnectionMode
import com.msitools.anyconnectmobile.service.AnyConnectVpnService
import com.msitools.anyconnectmobile.service.VpnStatusHub
import com.msitools.anyconnectmobile.service.VpnStatusUpdate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/** Exercises the real Activity bindings with synthetic status events, never a VPN connection. */
@RunWith(AndroidJUnit4::class)
class MainUiStateInstrumentedTest {
    @Test
    fun staleStatsAndFailurePreserveTheConfirmedModeForRetry() {
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        assertEquals("Explicitly authorize the isolated test device", "true",
            InstrumentationRegistry.getArguments().getString("isolatedUiDevice"))
        instrumentation.uiAutomation.apply {
            serviceInfo = serviceInfo.apply {
                flags = flags or AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS
            }
        }
        val prefs = ClientPreferences(instrumentation.targetContext)
        val original = prefs.load()
        assertTrue("Do not run with saved accounts", original.username.isEmpty() && original.password.isEmpty())
        assertFalse("Do not run with active smart selection", original.smartModeActive)
        assertTrue("Do not run with an unfinished smart transaction", prefs.loadSmartTransaction() == null)
        assertTrue("Do not run with an active connection", original.lastState !in setOf(
            AnyConnectVpnService.STATE_CONNECTED, AnyConnectVpnService.STATE_STATS, AnyConnectVpnService.STATE_CONNECTING,
        ))

        var activity: MainActivity? = null
        try {
            activity = instrumentation.startActivitySync(
                Intent(instrumentation.targetContext, MainActivity::class.java)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK),
            ) as MainActivity
            val startedActivity = activity
            instrumentation.waitForIdleSync()

            fun visibleViews(): List<View> = viewTree(startedActivity.window.decorView).filter { it.isShown }
            fun modeButton(mode: ConnectionMode): Button = visibleViews().filterIsInstance<Button>()
                .single { it.text.toString() == mode.label }
            fun hasText(text: String) = visibleViews().filterIsInstance<TextView>().any { it.text.toString() == text }
            fun chooseMode(mode: ConnectionMode) {
                instrumentation.runOnMainSync { assertTrue(modeButton(mode).performClick()) }
                instrumentation.waitForIdleSync()
                val deadline = SystemClock.elapsedRealtime() + 5_000L
                var confirmed = false
                while (!confirmed && SystemClock.elapsedRealtime() < deadline) {
                    val button = instrumentation.uiAutomation.windows.sortedByDescending { it.layer }
                        .mapNotNull { it.root?.takeIf { root -> root.refresh() } }
                        .flatMap(::accessibilityTree)
                        .firstOrNull {
                            it.packageName?.toString() == startedActivity.packageName &&
                                it.text?.toString() == "切换" && clickableAncestor(it) != null
                        }
                    if (button != null) {
                        assertTrue(requireNotNull(clickableAncestor(button)).performAction(AccessibilityNodeInfo.ACTION_CLICK))
                        confirmed = true
                    } else {
                        SystemClock.sleep(40L)
                    }
                }
                assertTrue("Mode confirmation dialog was not found", confirmed)
                instrumentation.waitForIdleSync()
                instrumentation.uiAutomation.waitForIdle(100L, 5_000L)
            }

            instrumentation.runOnMainSync { assertTrue(hasText("未连接")) }
            if (original.mode != ConnectionMode.DOMESTIC_DIRECT) chooseMode(ConnectionMode.DOMESTIC_DIRECT)
            chooseMode(ConnectionMode.FOREIGN_DIRECT)
            assertEquals(ConnectionMode.FOREIGN_DIRECT, prefs.load().mode)

            // Both updates are queued in one main-thread batch so a poll cannot reorder them.
            instrumentation.runOnMainSync {
                VpnStatusHub.publish(VpnStatusUpdate(
                    state = AnyConnectVpnService.STATE_STATS,
                    message = "UI test: queued stats from the old mode",
                    nodeName = original.siteName,
                    modeName = ConnectionMode.DOMESTIC_DIRECT.name,
                    rxBps = 0L,
                    txBps = 0L,
                ))
                VpnStatusHub.publish(VpnStatusUpdate(
                    state = AnyConnectVpnService.STATE_FAILED,
                    message = "UI test: connection failed after the mode change",
                    nodeName = original.siteName,
                    modeName = ConnectionMode.FOREIGN_DIRECT.name,
                    rxBps = 0L,
                    txBps = 0L,
                ))
            }
            instrumentation.waitForIdleSync()
            instrumentation.runOnMainSync {
                assertTrue(hasText("未连接"))
                assertTrue(modeButton(ConnectionMode.FOREIGN_DIRECT).isSelected)
                assertFalse(modeButton(ConnectionMode.DOMESTIC_DIRECT).isSelected)
                assertTrue(hasText("默认走 VPN，白名单直连"))
                val saved = prefs.load()
                assertEquals(ConnectionMode.FOREIGN_DIRECT, saved.mode)
                assertEquals(original.username, saved.username)
                assertEquals(original.password, saved.password)
            }
        } finally {
            // Keep all other current values; restore only the original configured mode.
            val current = prefs.load()
            prefs.saveRules(current.domesticDirectRules, current.foreignDirectRules, original.mode)
            activity?.let { started -> instrumentation.runOnMainSync { started.finish() } }
            instrumentation.waitForIdleSync()
        }
    }

    private fun viewTree(view: View): List<View> = listOf(view) + if (view is ViewGroup) {
        (0 until view.childCount).flatMap { viewTree(view.getChildAt(it)) }
    } else emptyList()

    private fun accessibilityTree(root: AccessibilityNodeInfo?): List<AccessibilityNodeInfo> =
        if (root == null) emptyList() else listOf(root) +
            (0 until root.childCount).flatMap { accessibilityTree(root.getChild(it)) }

    private fun clickableAncestor(node: AccessibilityNodeInfo): AccessibilityNodeInfo? {
        var current: AccessibilityNodeInfo? = node
        repeat(20) {
            val candidate = current ?: return null
            if (candidate.isClickable || candidate.actionList.any { action -> action.id == AccessibilityNodeInfo.ACTION_CLICK }) {
                return candidate
            }
            current = candidate.parent
        }
        return null
    }
}
