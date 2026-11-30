package com.msitools.anyconnectmobile.core

/**
 * 智能选线的状态机：复测当前线路 → 必要时逐个试候选 → 推荐或恢复原线路。
 *
 * 除探测在后台线程外，所有方法都在主线程调用。每条路径都必须走到 [finish]，
 * 否则界面会一直停在“智能选线进行中”，连断开都做不到。
 */
class SmartSelectionController(
    private val store: SmartSelectionStore,
    private val host: Host,
    private val scheduler: Scheduler,
    private val probeRound: (deadlineAtMs: Long) -> SmartSelectionPolicy.Round,
    private val rankUnknown: (candidates: List<VpnSite>, deadlineAtMs: Long) -> List<VpnSite>,
) {
    enum class LineState { CONNECTED, FAILED, DISCONNECTED }

    interface Host {
        fun connect(site: VpnSite, mode: ConnectionMode, progress: String)
        fun showStatus(message: String)
        fun onRunningChanged(running: Boolean)
        fun onFinished(message: String)
        fun onAdopted(site: VpnSite)
        fun askDeepScan(metrics: SmartSelectionPolicy.Metrics, keep: () -> Unit, scan: () -> Unit): Prompt
        fun recommend(
            site: VpnSite,
            metrics: SmartSelectionPolicy.Metrics,
            accept: () -> Unit,
            restore: () -> Unit,
        ): Prompt
    }

    /** 一个正在显示的弹窗。 */
    interface Prompt {
        fun countdown(text: String) = Unit
        fun dismiss()
    }

    interface Scheduler {
        fun now(): Long
        fun main(delayMs: Long = 0L, action: () -> Unit)
        fun background(name: String, action: () -> Unit)
    }

    private enum class Phase { CHECKING_CURRENT, ASKING, RANKING, CONNECTING, CHECKING_CANDIDATE, RECOMMENDING, RESTORING }

    private class Run(val original: VpnSite, val mode: ConnectionMode, val deadlineAtMs: Long) {
        // 这两项探测线程也要看：一换就说明它手上的探测作废了。
        @Volatile
        var phase = Phase.CHECKING_CURRENT

        @Volatile
        var candidate: VpnSite? = null

        var currentMetrics: SmartSelectionPolicy.Metrics? = null
        var waiting = ArrayDeque<VpnSite>()
        var total = 0
        var restoreMessage = ""

        /** 还没离开原线路时取消或超时，不需要重连，避免平白断一次网。 */
        var leftOriginal = false
    }

    @Volatile
    private var run: Run? = null
    private var prompt: Prompt? = null

    val running: Boolean get() = run != null

    fun start(original: VpnSite, mode: ConnectionMode) {
        if (running) return
        val started = Run(original, mode, scheduler.now() + SmartSelectionPolicy.DEADLINE_MS)
        store.saveSmartTransaction(SmartSelectionTransaction(original, mode))
        begin(started)
        scheduler.main(SmartSelectionPolicy.DEADLINE_MS) { onDeadline(started) }
        probe(started, original, SmartSelectionPolicy.CURRENT_ROUNDS) { metrics ->
            started.currentMetrics = metrics
            if (SmartSelectionPolicy.currentHealthy(metrics)) ask(started, metrics) else rank(started)
        }
    }

    /**
     * 界面在检测途中被销毁时，VPN 可能还停在候选线路上；重新打开就换回原线路。
     * VPN 没开着或已经在原线路上，就没有什么要恢复的。
     */
    fun recover(activeNode: String?) {
        val transaction = store.loadSmartTransaction() ?: return
        if (activeNode == null || activeNode == transaction.originalSite.name) {
            store.clearSmartTransaction()
            return
        }
        val recovered = Run(transaction.originalSite, transaction.originalMode, Long.MAX_VALUE)
        begin(recovered)
        restore(recovered, "已恢复检测前的线路")
    }

    fun cancel() {
        val active = run ?: return
        if (active.phase != Phase.RESTORING) giveUp(active, "已取消智能选线")
    }

    /** 用户直接断开 VPN 或退出：立即让路，不再自动连回任何线路。 */
    fun abort() {
        if (running) end()
    }

    /** 界面销毁：停掉本轮，但保留恢复点，下次打开由 [recover] 处理。 */
    fun dispose() {
        run = null
        dismissPrompt()
    }

    fun onLineState(state: LineState, nodeName: String) {
        val active = run ?: return
        val aboutCandidate = active.leftOriginal && nodeName == active.candidate?.name
        when {
            state == LineState.DISCONNECTED -> finish(active, "VPN 已断开，智能选线已停止")
            active.phase == Phase.RESTORING && nodeName == active.original.name ->
                finish(
                    active,
                    if (state == LineState.CONNECTED) active.restoreMessage else "恢复原线路失败，请重新连接",
                )
            active.phase == Phase.CONNECTING && aboutCandidate && state == LineState.CONNECTED ->
                checkCandidate(active, requireNotNull(active.candidate))
            active.phase in CANDIDATE_PHASES && aboutCandidate && state == LineState.FAILED -> {
                store.recordSmartResult(nodeName, SmartSelectionPolicy.evaluate(emptyList()), success = false)
                dismissPrompt()
                tryNext(active)
            }
        }
    }

    private fun begin(started: Run) {
        run = started
        host.onRunningChanged(true)
    }

    private fun onDeadline(target: Run) {
        if (run !== target) return
        when (target.phase) {
            Phase.RECOMMENDING, Phase.RESTORING -> Unit
            Phase.ASKING -> finish(target, "已到 60 秒，当前线路健康并保持不变")
            else -> giveUp(target, "检测已到 60 秒")
        }
    }

    private fun probe(active: Run, site: VpnSite, rounds: Int, done: (SmartSelectionPolicy.Metrics) -> Unit) {
        val phase = active.phase
        val candidate = active.candidate
        // 线路已经换掉的话，之后测到的是别的线路，不能记到这条头上。
        fun stillValid() = run === active && active.phase == phase && active.candidate === candidate
        host.showStatus("智能选线：${site.name} 0/$rounds")
        scheduler.background("smart-probe-${site.name}") {
            val results = mutableListOf<SmartSelectionPolicy.Round>()
            while (results.size < rounds && stillValid() && scheduler.now() < active.deadlineAtMs) {
                results += probeRound(active.deadlineAtMs)
                val finished = results.size
                scheduler.main { if (stillValid()) host.showStatus("智能选线：${site.name} $finished/$rounds") }
            }
            // 没测满说明已取消或到时限，由那一边收尾；半截成绩不能算线路失败。
            if (results.size == rounds) {
                val metrics = SmartSelectionPolicy.evaluate(results)
                scheduler.main { if (stillValid()) done(metrics) }
            }
        }
    }

    private fun ask(active: Run, metrics: SmartSelectionPolicy.Metrics) {
        active.phase = Phase.ASKING
        prompt = host.askDeepScan(
            metrics,
            keep = { if (run === active) finish(active, "当前线路健康，已保持") },
            scan = { if (run === active) rank(active) },
        )
    }

    private fun rank(active: Run) {
        dismissPrompt()
        active.phase = Phase.RANKING
        val configured = VpnSiteCatalog.smartCandidates()
        val history = store.loadSmartHistory()
        if (history.isNotEmpty()) {
            beginCandidates(active, configured, history)
            return
        }
        host.showStatus("智能选线：正在预筛选候选节点")
        scheduler.background("smart-candidate-prefilter") {
            val ordered = rankUnknown(configured, active.deadlineAtMs)
            scheduler.main {
                if (run === active && active.phase == Phase.RANKING) beginCandidates(active, ordered, history)
            }
        }
    }

    private fun beginCandidates(active: Run, sites: List<VpnSite>, history: Map<String, SmartHealthRecord>) {
        active.waiting = ArrayDeque(SmartCandidatePlanner.rank(sites, active.original, history, scheduler.now()))
        active.total = active.waiting.size
        tryNext(active)
    }

    private fun tryNext(active: Run) {
        val candidate = active.waiting.removeFirstOrNull()
        if (candidate == null || scheduler.now() >= active.deadlineAtMs) {
            giveUp(active, "没有可信推荐")
            return
        }
        active.candidate = candidate
        active.leftOriginal = true
        active.phase = Phase.CONNECTING
        val position = active.total - active.waiting.size
        host.connect(candidate, active.mode, "智能选线：连接候选 $position/${active.total}：${candidate.name}")
    }

    private fun checkCandidate(active: Run, candidate: VpnSite) {
        active.phase = Phase.CHECKING_CANDIDATE
        probe(active, candidate, SmartSelectionPolicy.CANDIDATE_ROUNDS) { metrics ->
            val current = active.currentMetrics
            val changedExit = current == null || current.exitIp.isBlank() || metrics.exitIp != current.exitIp
            val qualified = changedExit && SmartSelectionPolicy.candidateQualified(metrics)
            store.recordSmartResult(candidate.name, metrics, qualified)
            when {
                !qualified -> tryNext(active)
                current != null && SmartSelectionPolicy.currentHealthy(current) &&
                    !SmartSelectionPolicy.materiallyBetter(current, metrics) -> giveUp(active, "候选线路提升不足")
                else -> recommend(active, candidate, metrics)
            }
        }
    }

    private fun recommend(active: Run, candidate: VpnSite, metrics: SmartSelectionPolicy.Metrics) {
        active.phase = Phase.RECOMMENDING
        prompt = host.recommend(
            candidate,
            metrics,
            accept = { accept(active, candidate) },
            restore = { if (run === active) restore(active, "已恢复原线路") },
        )
        countDown(active, candidate, scheduler.now() + SmartSelectionPolicy.DECISION_COUNTDOWN_MS)
    }

    private fun countDown(active: Run, candidate: VpnSite, endsAtMs: Long) {
        if (run !== active || active.phase != Phase.RECOMMENDING) return
        val remaining = endsAtMs - scheduler.now()
        if (remaining <= 0L) {
            accept(active, candidate)
            return
        }
        prompt?.countdown("${(remaining + 999L) / 1000L} 秒后自动采用推荐线路")
        scheduler.main(minOf(remaining, 1_000L)) { countDown(active, candidate, endsAtMs) }
    }

    private fun accept(active: Run, candidate: VpnSite) {
        if (run !== active) return
        store.acceptSmartSelection(active.original, candidate)
        host.onAdopted(candidate)
        finish(active, "已采用推荐线路：${candidate.name}")
    }

    private fun giveUp(active: Run, reason: String) {
        if (active.leftOriginal) restore(active, "$reason，已恢复原线路") else finish(active, "$reason，保持当前线路")
    }

    private fun restore(active: Run, message: String) {
        dismissPrompt()
        active.phase = Phase.RESTORING
        active.restoreMessage = message
        host.connect(active.original, active.mode, "正在恢复原线路：${active.original.name}")
        scheduler.main(SmartSelectionPolicy.RESTORE_TIMEOUT_MS) {
            if (run === active && active.phase == Phase.RESTORING) finish(active, "恢复原线路超时，请重新连接")
        }
    }

    private fun finish(active: Run, message: String) {
        if (run !== active) return
        end()
        host.onFinished(message)
    }

    private fun end() {
        run = null
        dismissPrompt()
        store.clearSmartTransaction()
        host.onRunningChanged(false)
    }

    private fun dismissPrompt() {
        prompt?.dismiss()
        prompt = null
    }

    private companion object {
        val CANDIDATE_PHASES = setOf(Phase.CONNECTING, Phase.CHECKING_CANDIDATE, Phase.RECOMMENDING)
    }
}
