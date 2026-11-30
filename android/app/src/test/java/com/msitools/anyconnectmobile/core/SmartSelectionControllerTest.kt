package com.msitools.anyconnectmobile.core

import com.msitools.anyconnectmobile.core.SmartSelectionController.LineState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SmartSelectionControllerTest {
    private val original = requireNotNull(VpnSiteCatalog.findPreferred("01.国内专线-上海节点"))
    private val mode = ConnectionMode.DOMESTIC_DIRECT
    private val store = FakeStore()
    private val host = FakeHost()
    private val scheduler = FakeScheduler()
    private var currentIp = "198.51.100.1"
    private var roundMs = 900L
    private var healthy = true
    private val controller = SmartSelectionController(
        store = store,
        host = host,
        scheduler = scheduler,
        probeRound = {
            SmartSelectionPolicy.Round(healthy, healthy, roundMs, false, currentIp, "SIN", true)
        },
        rankUnknown = { sites, _ -> sites },
    )

    @Test
    fun keepingAHealthyLineNeverReconnects() {
        start()
        host.keep()
        assertFinished("当前线路健康，已保持")
        assertTrue(host.connects.isEmpty())
    }

    /** 还在原线路上就取消，不该平白断一次网。 */
    @Test
    fun cancellingBeforeLeavingTheOriginalLineDoesNotReconnect() {
        start()
        controller.cancel()
        assertFinished("已取消智能选线，保持当前线路")
        assertTrue(host.connects.isEmpty())
    }

    @Test
    fun cancellingOnACandidateRestoresTheOriginalLine() {
        val candidate = startAndReachCandidate()
        controller.cancel()
        assertEquals(original, host.connects.last())
        assertTrue(controller.running)
        controller.onLineState(LineState.CONNECTED, candidate.name)
        assertTrue("candidate events must not end the restore", controller.running)
        controller.onLineState(LineState.CONNECTED, original.name)
        assertFinished("已取消智能选线，已恢复原线路")
    }

    /** 以前这里会永远停在“智能选线进行中”，连断开都点不动。 */
    @Test
    fun restoringAlwaysEndsEvenIfTheLineNeverAnswers() {
        startAndReachCandidate()
        controller.cancel()
        scheduler.advance(SmartSelectionPolicy.RESTORE_TIMEOUT_MS)
        assertFinished("恢复原线路超时，请重新连接")
    }

    @Test
    fun restoreFailureReturnsControlToTheUser() {
        startAndReachCandidate()
        controller.cancel()
        controller.onLineState(LineState.FAILED, original.name)
        assertFinished("恢复原线路失败，请重新连接")
    }

    @Test
    fun disconnectInAnyPhaseEndsTheRun() {
        start()
        controller.onLineState(LineState.DISCONNECTED, "")
        assertFinished("VPN 已断开，智能选线已停止")

        startAndReachCandidate()
        controller.onLineState(LineState.DISCONNECTED, "")
        assertFinished("VPN 已断开，智能选线已停止")
    }

    @Test
    fun abortStopsImmediatelyWithoutReconnecting() {
        startAndReachCandidate()
        val connects = host.connects.size
        controller.abort()
        assertFalse(controller.running)
        assertNull(store.transaction)
        scheduler.advance(120_000L)
        assertEquals(connects, host.connects.size)
    }

    @Test
    fun failedCandidateMovesOnAndExhaustionRestores() {
        val first = startAndReachCandidate()
        controller.onLineState(LineState.FAILED, first.name)
        val second = host.connects.last()
        assertTrue(second != first && second != original)
        controller.onLineState(LineState.FAILED, second.name)
        assertEquals(original, host.connects.last())
        assertEquals(listOf(first.name to false, second.name to false), store.results)
        controller.onLineState(LineState.CONNECTED, original.name)
        assertFinished("没有可信推荐，已恢复原线路")
    }

    @Test
    fun lineDroppingDuringTheCandidateCheckMovesOn() {
        val first = startAndReachCandidate()
        healthy = true
        currentIp = "203.0.113.9"
        scheduler.holdBackground = true
        controller.onLineState(LineState.CONNECTED, first.name)
        controller.onLineState(LineState.FAILED, first.name)
        val second = host.connects.last()
        assertTrue(second != first)
        // 第一条线路晚到的探测结果不能算到第二条头上。
        scheduler.holdBackground = false
        scheduler.runHeldBackground()
        assertEquals(listOf(first.name to false), store.results)
        assertNull(host.recommended)
    }

    /** 第一条断开、第二条已经连上时，第一条没跑完的探测测到的其实是第二条，不能记到第一条头上。 */
    @Test
    fun staleProbeNeverCountsForTheNextCandidate() {
        val first = startAndReachCandidate()
        healthy = true
        currentIp = "203.0.113.9"
        scheduler.holdBackground = true
        controller.onLineState(LineState.CONNECTED, first.name)
        controller.onLineState(LineState.FAILED, first.name)
        val second = host.connects.last()
        controller.onLineState(LineState.CONNECTED, second.name)
        scheduler.holdBackground = false
        scheduler.runHeldBackground()
        assertEquals(listOf(first.name to false, second.name to true), store.results)
        assertEquals(second, host.recommended)
    }

    @Test
    fun candidateFailingWhileRecommendedIsNotAdopted() {
        val first = startAndReachCandidate()
        healthy = true
        currentIp = "203.0.113.9"
        controller.onLineState(LineState.CONNECTED, first.name)
        assertEquals(first, host.recommended)
        controller.onLineState(LineState.FAILED, first.name)
        assertTrue(host.promptDismissed)
        assertTrue(host.connects.last() != first)
        scheduler.advance(SmartSelectionPolicy.DECISION_COUNTDOWN_MS)
        assertNull(host.adopted)
    }

    @Test
    fun betterCandidateIsRecommendedAndAdoptedOnTimeout() {
        val candidate = startAndReachCandidate()
        healthy = true
        currentIp = "203.0.113.9"
        controller.onLineState(LineState.CONNECTED, candidate.name)
        assertEquals(candidate, host.recommended)
        scheduler.advance(SmartSelectionPolicy.DECISION_COUNTDOWN_MS)
        assertEquals(candidate, host.adopted)
        assertEquals(original to candidate, store.accepted)
        assertFinished("已采用推荐线路：${candidate.name}")
    }

    @Test
    fun rejectingTheRecommendationRestores() {
        val candidate = startAndReachCandidate()
        healthy = true
        currentIp = "203.0.113.9"
        controller.onLineState(LineState.CONNECTED, candidate.name)
        host.restore()
        assertEquals(original, host.connects.last())
        controller.onLineState(LineState.CONNECTED, original.name)
        assertFinished("已恢复原线路")
        assertNull(host.adopted)
    }

    @Test
    fun deadlineKeepsAHealthyLineWhileAsking() {
        start()
        scheduler.advance(SmartSelectionPolicy.DEADLINE_MS)
        assertFinished("已到 60 秒，当前线路健康并保持不变")
    }

    @Test
    fun deadlineOnACandidateRestores() {
        startAndReachCandidate()
        scheduler.advance(SmartSelectionPolicy.DEADLINE_MS)
        assertEquals(original, host.connects.last())
    }

    /** 重新打开应用时，只有 VPN 真的还停在别的线路上才恢复，否则会无故自动连 VPN。 */
    @Test
    fun recoversOnlyWhenTheVpnIsStillOnAnotherLine() {
        for (activeNode in listOf(null, original.name)) {
            store.transaction = SmartSelectionTransaction(original, mode)
            controller.recover(activeNode)
            assertFalse(controller.running)
            assertNull(store.transaction)
            assertTrue(host.connects.isEmpty())
        }
        store.transaction = SmartSelectionTransaction(original, mode)
        controller.recover("22.日本")
        assertEquals(listOf(original), host.connects)
        controller.onLineState(LineState.CONNECTED, original.name)
        assertFinished("已恢复检测前的线路")
    }

    @Test
    fun disposingKeepsTheRecoveryPoint() {
        startAndReachCandidate()
        controller.dispose()
        assertFalse(controller.running)
        assertEquals(original, store.transaction?.originalSite)
    }

    private fun start() = controller.start(original, mode)

    /** 当前线路不健康 → 直接开始试候选。 */
    private fun startAndReachCandidate(): VpnSite {
        healthy = false
        start()
        return host.connects.last()
    }

    private fun assertFinished(message: String) {
        assertFalse(controller.running)
        assertEquals(message, host.finished)
        assertNull(store.transaction)
        assertEquals(false, host.runningShown)
    }

    private class FakeStore : SmartSelectionStore {
        var transaction: SmartSelectionTransaction? = null
        var accepted: Pair<VpnSite, VpnSite>? = null
        val results = mutableListOf<Pair<String, Boolean>>()

        override fun saveSmartTransaction(transaction: SmartSelectionTransaction) { this.transaction = transaction }
        override fun loadSmartTransaction() = transaction
        override fun clearSmartTransaction() { transaction = null }
        override fun acceptSmartSelection(original: VpnSite, recommended: VpnSite) { accepted = original to recommended }
        override fun loadSmartHistory() = emptyMap<String, SmartHealthRecord>()
        override fun recordSmartResult(site: String, metrics: SmartSelectionPolicy.Metrics, success: Boolean) {
            results += site to success
        }
    }

    private class FakeHost : SmartSelectionController.Host {
        val connects = mutableListOf<VpnSite>()
        var finished: String? = null
        var runningShown: Boolean? = null
        var adopted: VpnSite? = null
        var recommended: VpnSite? = null
        var promptDismissed = false
        var keep: () -> Unit = {}
        var restore: () -> Unit = {}

        override fun connect(site: VpnSite, mode: ConnectionMode, progress: String) { connects += site }
        override fun showStatus(message: String) = Unit
        override fun onRunningChanged(running: Boolean) { runningShown = running }
        override fun onFinished(message: String) { finished = message }
        override fun onAdopted(site: VpnSite) { adopted = site }

        override fun askDeepScan(metrics: SmartSelectionPolicy.Metrics, keep: () -> Unit, scan: () -> Unit): SmartSelectionController.Prompt {
            this.keep = keep
            return FakePrompt()
        }

        override fun recommend(
            site: VpnSite,
            metrics: SmartSelectionPolicy.Metrics,
            accept: () -> Unit,
            restore: () -> Unit,
        ): SmartSelectionController.Prompt {
            recommended = site
            this.restore = restore
            return FakePrompt()
        }

        private inner class FakePrompt : SmartSelectionController.Prompt {
            override fun dismiss() { promptDismissed = true }
        }
    }

    /** 主线程任务按时间顺序立刻执行；后台任务默认当场跑完，也可以先扣住。 */
    private class FakeScheduler : SmartSelectionController.Scheduler {
        private class Task(val atMs: Long, val order: Int, val action: () -> Unit)

        private var clockMs = 1_000_000L
        private var order = 0
        private val tasks = mutableListOf<Task>()
        private val held = mutableListOf<() -> Unit>()
        var holdBackground = false

        override fun now() = clockMs

        override fun main(delayMs: Long, action: () -> Unit) {
            if (delayMs <= 0L) action() else tasks += Task(clockMs + delayMs, order++, action)
        }

        override fun background(name: String, action: () -> Unit) {
            if (holdBackground) held += action else action()
        }

        fun runHeldBackground() = held.toList().also { held.clear() }.forEach { it() }

        fun advance(deltaMs: Long) {
            val until = clockMs + deltaMs
            while (true) {
                val next = tasks.filter { it.atMs <= until }.minWithOrNull(compareBy(Task::atMs, Task::order)) ?: break
                tasks -= next
                clockMs = next.atMs
                next.action()
            }
            clockMs = until
        }
    }
}
